package app

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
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
