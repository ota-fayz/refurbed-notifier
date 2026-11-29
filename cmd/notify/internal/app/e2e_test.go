package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/iotest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
	"github.com/ota-fayz/refurbed-notifier/cmd/notify/internal/report"
)

// queueFullCounter passes calls through to the real client and counts the
// queue-full refusals, so a test can show the queue was actually full.
type queueFullCounter struct {
	Notifier
	refused atomic.Int64
}

func (q *queueFullCounter) Notify(m []byte) error {
	err := q.Notifier.Notify(m)
	if errors.Is(err, notifier.ErrQueueFull) {
		q.refused.Add(1)
	}
	return err
}

// runTimeout bounds a real-time run; a healthy one takes about 2 s.
// Each request has the spec's short E2E timeout (§5.4, 100–300 ms).
const runTimeout = 30 * time.Second

// EXE-A1 (D16), and the end-to-end half of EXE-E2 (D17): with the real
// client (Q = 2, C = 1) and 500 lines read at once, far more than the queue
// holds, the multiset of bodies the receiver gets equals the input: no line
// is lost, none is sent twice. Each content occurs twice in the input, so
// a duplicate can't hide behind a missing line. Real time.
func TestE2E_NoLossNoDuplicates(t *testing.T) {
	const M = 500
	var (
		mu       sync.Mutex
		received = map[string]int{}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("receiver: %v", err)
		}
		mu.Lock()
		received[string(body)]++
		mu.Unlock()
	}))
	defer srv.Close()

	want := map[string]int{}
	var in strings.Builder
	for i := range M {
		line := fmt.Sprintf("line-%03d", i%(M/2))
		want[line]++
		in.WriteString(line + "\n")
	}

	var out bytes.Buffer
	rep := report.New(&out)
	client, err := notifier.New(notifier.Config{
		URL: srv.URL + "/notify", ErrorHandler: rep.Handle,
		QueueCapacity: 2, MaxConcurrency: 1, RequestTimeout: 300 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	counted := &queueFullCounter{Notifier: client}
	rep.Start()
	done := make(chan Result, 1)
	go func() {
		done <- Run(Deps{
			Notifier: counted, Diagnostics: rep, Input: strings.NewReader(in.String()),
			Interval: 10 * time.Millisecond, MaxLine: notifier.DefaultMaxMessageSize,
		})
	}()
	var res Result
	select {
	case res = <-done:
	case <-time.After(runTimeout):
		t.Fatalf("Run did not return within %v", runTimeout) // the loop goroutine is left behind
	}
	rep.Finalize(res.Snapshot)

	// Run returns after Close, so every request has been answered.
	mu.Lock()
	defer mu.Unlock()
	if !maps.Equal(received, want) {
		for line, n := range want {
			if received[line] != n {
				t.Errorf("%q received %d times, want %d", line, received[line], n)
			}
		}
		for line := range received {
			if want[line] == 0 {
				t.Errorf("%q received but never written", line)
			}
		}
	}
	if counted.refused.Load() == 0 {
		t.Error("the library never refused with queue full; the test didn't exercise retention")
	}
	if res.ExitCode != 0 || res.Snapshot.Admitted != M {
		t.Errorf("exit code %d, admitted %d; want 0 and %d", res.ExitCode, res.Snapshot.Admitted, M)
	}
	if dc := rep.DeliveryCounts(); dc != (report.DeliveryCounts{}) {
		t.Errorf("delivery failures %+v, want none; diagnostics:\n%s", dc, out.String())
	}
}

// e2eRun is Run with the real client and Reporter, in real time.
type e2eRun struct {
	rep       *report.Reporter
	out       bytes.Buffer
	result    chan Result
	committed atomic.Int64 // lines committed to pending so far
}

// startE2E starts Run on in with a real client made from cfg (its
// ErrorHandler set to the real Reporter), interval 10 ms, signals from sig
// and grace period grace.
func startE2E(t *testing.T, cfg notifier.Config, in io.Reader, sig <-chan os.Signal, grace time.Duration) *e2eRun {
	t.Helper()
	return startWrappedE2E(t, cfg, nil, in, sig, grace)
}

// startWrappedE2E is startE2E with the client passed through wrap, if not
// nil, so a test can watch its calls.
func startWrappedE2E(t *testing.T, cfg notifier.Config, wrap func(Notifier) Notifier, in io.Reader, sig <-chan os.Signal, grace time.Duration) *e2eRun {
	t.Helper()
	r := &e2eRun{result: make(chan Result, 1)}
	r.rep = report.New(&r.out)
	cfg.ErrorHandler = r.rep.Handle
	client, err := notifier.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var n Notifier = client
	if wrap != nil {
		n = wrap(client)
	}
	r.rep.Start()
	go func() {
		r.result <- Run(Deps{
			Notifier: n, Diagnostics: r.rep, Input: in, Signals: sig,
			Interval: 10 * time.Millisecond, Grace: grace, MaxLine: notifier.DefaultMaxMessageSize,
			OnCommit: func(total int) { r.committed.Store(int64(total)) },
		})
	}()
	return r
}

// wait waits for Run, finalises the Reporter and returns the result.
func (r *e2eRun) wait(t *testing.T) Result {
	t.Helper()
	select {
	case res := <-r.result:
		r.rep.Finalize(res.Snapshot)
		return res
	case <-time.After(runTimeout):
		t.Fatalf("Run did not return within %v", runTimeout) // the loop goroutine is left behind
		return Result{}
	}
}

// EXE-S3 (D18): with a healthy but slow receiver and enough grace, one
// SIGINT lets every admitted message be delivered: the drain completes, the
// lines still pending are not submitted, and the exit status is 130.
func TestE2E_SignalHealthyReceiver(t *testing.T) {
	var received atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		time.Sleep(200 * time.Millisecond) // no slot frees for 200 ms: the signal comes long before
		received.Add(1)
	}))
	defer srv.Close()

	pr, pw := io.Pipe()
	defer pw.Close()
	sig := make(chan os.Signal, 2)
	r := startE2E(t, notifier.Config{URL: srv.URL, QueueCapacity: 4, MaxConcurrency: 2, RequestTimeout: 300 * time.Millisecond}, pr, sig, 5*time.Second)
	const M = 20
	io.WriteString(pw, strings.Repeat("line\n", M))
	for deadline := time.Now().Add(runTimeout); received.Load() == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("no request arrived")
		}
	}
	sig <- syscall.SIGINT // the queue holds at most Q + C = 6; the rest is pending
	res := r.wait(t)

	s := res.Snapshot
	if res.ExitCode != 130 || s.Interrupted || s.Signal != syscall.SIGINT {
		t.Errorf("exit %d, interrupted %v, signal %v; want 130, a completed drain, SIGINT", res.ExitCode, s.Interrupted, s.Signal)
	}
	if got := received.Load(); got != int64(s.Admitted) {
		t.Errorf("receiver got %d messages, want every one of the %d admitted", got, s.Admitted)
	}
	if s.NotSubmitted == 0 || s.Admitted+s.NotSubmitted != M {
		t.Errorf("admitted %d, not submitted %d; want some of each, %d in all", s.Admitted, s.NotSubmitted, M)
	}
	if dc := r.rep.DeliveryCounts(); dc != (report.DeliveryCounts{}) {
		t.Errorf("delivery failures %+v, want none:\n%s", dc, r.out.String())
	}
}

// EXE-E3 (D17): without a signal, the drain after EOF has no deadline: Run
// waits until every admitted attempt has timed out (200 ms each, one at a
// time) and been reported, and the drain completes.
func TestE2E_EOFDrainNoDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body) // only then does the receiver notice the client giving up
		<-r.Context().Done()
	}))
	defer srv.Close()

	const timeout = 200 * time.Millisecond
	start := time.Now()
	r := startE2E(t, notifier.Config{URL: srv.URL, QueueCapacity: 4, MaxConcurrency: 1, RequestTimeout: timeout},
		strings.NewReader("a\nb\nc\n"), nil, 5*time.Second)
	res := r.wait(t)
	took := time.Since(start)

	if dc := r.rep.DeliveryCounts(); dc != (report.DeliveryCounts{Cat2: 3}) {
		t.Errorf("delivery counts %+v, want the 3 attempts reported as timed out", dc)
	}
	if res.Snapshot.Admitted != 3 || res.Snapshot.Interrupted || res.ExitCode != 1 {
		t.Errorf("admitted %d, interrupted %v, exit %d; want 3, a completed drain, exit 1", res.Snapshot.Admitted, res.Snapshot.Interrupted, res.ExitCode)
	}
	if took < 3*timeout {
		t.Errorf("Run returned after %v, before the 3 attempts could time out one after another (%v)", took, 3*timeout)
	}
	if !strings.Contains(r.out.String(), " drain=completed\n") {
		t.Errorf("summary does not say drain=completed:\n%s", r.out.String())
	}
}

// EXE-R2 (D19): with the real client, the summary's counts match the
// scenario exactly, and delivered + failed_status + failed_transport +
// not_attempted equals the lines admitted. Not submitted is counted apart
// from not attempted. Real time.
func TestE2E_ExactAccounting(t *testing.T) {
	// The receiver answers ok-* with 200 and fail-* with 500; hang-* never
	// gets an answer, until the client gives up on it.
	newRoutingReceiver := func(t *testing.T) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body) // only then does the receiver notice the client giving up
			switch {
			case bytes.HasPrefix(body, []byte("fail-")):
				w.WriteHeader(http.StatusInternalServerError)
			case bytes.HasPrefix(body, []byte("hang-")):
				<-r.Context().Done()
			}
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	summaryOf := func(out string) string {
		lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
		return lines[len(lines)-1]
	}

	t.Run("2xx, non-2xx, timeout, too large, read error", func(t *testing.T) {
		srv := newRoutingReceiver(t)
		tooLarge := strings.Repeat("x", notifier.DefaultMaxMessageSize+1)
		in := io.MultiReader(
			strings.NewReader("ok-1\nok-2\nfail-1\nhang-1\n"+tooLarge+"\nok-3\npartial"),
			iotest.ErrReader(errors.New("disk on fire")),
		)
		r := startE2E(t, notifier.Config{URL: srv.URL, QueueCapacity: 4, MaxConcurrency: 4, RequestTimeout: 200 * time.Millisecond}, in, nil, 5*time.Second)
		res := r.wait(t)

		const want = "notify: summary: delivered=3 failed_status=1 failed_transport=1 not_attempted=0 too_large=1 invalid_encoding=0 " +
			"not_submitted=0 read_errors=1 details_suppressed=0 shutdown=none drain=completed"
		if got := summaryOf(r.out.String()); got != want {
			t.Errorf("summary\n got %s\nwant %s\nstderr:\n%s", got, want, r.out.String())
		}
		if res.Snapshot.Admitted != 5 || res.ExitCode != 1 {
			t.Errorf("admitted %d, exit %d; want 5 and 1", res.Snapshot.Admitted, res.ExitCode)
		}
		if !strings.Contains(r.out.String(), "notify: stdin read error: disk on fire; incomplete final line discarded\n") {
			t.Errorf("no read-error line flagging the discarded partial line:\n%s", r.out.String())
		}
	})

	t.Run("SIGINT with pending lines, grace expired", func(t *testing.T) {
		srv := newRoutingReceiver(t)
		sig := make(chan os.Signal, 2)
		counted := &queueFullCounter{}
		watch := func(client Notifier) Notifier { counted.Notifier = client; return counted }
		r := startWrappedE2E(t, notifier.Config{URL: srv.URL, QueueCapacity: 1, MaxConcurrency: 1, RequestTimeout: time.Minute}, watch,
			strings.NewReader("hang-1\nhang-2\nhang-3\nhang-4\nhang-5\n"), sig, 200*time.Millisecond)
		// Q + C = 2 lines are admitted and never answered: one in flight,
		// one queued. Once the library has refused one and all five are
		// committed, the other three are pending.
		for deadline := time.Now().Add(runTimeout); r.committed.Load() < 5 || counted.refused.Load() == 0; time.Sleep(time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%d lines committed, %d refusals; want 5 and at least 1", r.committed.Load(), counted.refused.Load())
			}
		}
		sig <- syscall.SIGINT
		res := r.wait(t)

		// The grace period interrupts the drain: the line in flight fails
		// (category 2), the queued one is not attempted.
		const want = "notify: summary: delivered=0 failed_status=0 failed_transport=1 not_attempted=1 too_large=0 invalid_encoding=0 " +
			`not_submitted=3 read_errors=0 details_suppressed=0 shutdown=SIGINT drain=interrupted cause="grace period expired"`
		if got := summaryOf(r.out.String()); got != want {
			t.Errorf("summary\n got %s\nwant %s\nstderr:\n%s", got, want, r.out.String())
		}
		if res.Snapshot.Admitted != 2 || res.ExitCode != 130 {
			t.Errorf("admitted %d, exit %d; want 2 and 130", res.Snapshot.Admitted, res.ExitCode)
		}
		if !strings.Contains(r.out.String(), "notify: shutdown signal: 3 pending line(s) not submitted\n") {
			t.Errorf("no not-submitted line for the 3 pending lines:\n%s", r.out.String())
		}
	})
}
