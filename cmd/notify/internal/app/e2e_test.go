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
	rep    *report.Reporter
	out    bytes.Buffer
	result chan Result
}

// startE2E starts Run on in with a real client made from cfg (its
// ErrorHandler set to the real Reporter), interval 10 ms, signals from sig
// and grace period grace.
func startE2E(t *testing.T, cfg notifier.Config, in io.Reader, sig <-chan os.Signal, grace time.Duration) *e2eRun {
	t.Helper()
	r := &e2eRun{result: make(chan Result, 1)}
	r.rep = report.New(&r.out)
	cfg.ErrorHandler = r.rep.Handle
	client, err := notifier.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.rep.Start()
	go func() {
		r.result <- Run(Deps{
			Notifier: client, Diagnostics: r.rep, Input: in, Signals: sig,
			Interval: 10 * time.Millisecond, Grace: grace, MaxLine: notifier.DefaultMaxMessageSize,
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
