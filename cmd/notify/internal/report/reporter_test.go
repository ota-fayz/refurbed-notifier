package report

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

// scriptedStderr is a stderr whose writes follow step (by write number,
// from 0); a nil step accepts every write at once. It records the bytes each
// write accepted.
type scriptedStderr struct {
	step func(i int, p []byte) (int, error)

	mu      sync.Mutex
	n       int
	written []string
}

func (w *scriptedStderr) Write(p []byte) (int, error) {
	w.mu.Lock()
	i := w.n
	w.n++
	w.mu.Unlock()
	n, err := len(p), error(nil)
	if w.step != nil {
		n, err = w.step(i, p)
	}
	w.mu.Lock()
	w.written = append(w.written, string(p[:n]))
	w.mu.Unlock()
	return n, err
}

// Written returns what each write accepted, in order.
func (w *scriptedStderr) Written() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.written)
}

// started returns a running Reporter writing to w.
func started(w io.Writer) *Reporter {
	r := New(w)
	r.Start()
	return r
}

// offerN offers n NotAttempted records with messages prefix0, prefix1, ….
func offerN(r *Reporter, prefix string, n int) {
	for i := range n {
		r.Offer(NewRecord(NotAttempted, fmt.Appendf(nil, "%s%d", prefix, i), "notifier: not attempted"))
	}
}

// assertSummary fails unless the last write is the summary and it reports
// suppressed details.
func assertSummary(t *testing.T, written []string, suppressed uint64) {
	t.Helper()
	if len(written) == 0 {
		t.Fatal("nothing written; want at least the summary")
	}
	last := written[len(written)-1]
	if !strings.HasPrefix(last, "notify: summary: ") || !strings.Contains(last, fmt.Sprintf(" details_suppressed=%d ", suppressed)) {
		t.Errorf("last write %q, want the summary with details_suppressed=%d", last, suppressed)
	}
}

var errWrite = errors.New("write failed")

// EXE-R3 (D19): every record offered is counted exactly once, as emitted or
// as suppressed by a full queue, a write error or short write, or the final
// flush window; the summary reports the suppressed total.
func TestReporter_DetailAccounting(t *testing.T) {
	t.Run("queue overflow drops the newest", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			release := make(chan struct{})
			w := &scriptedStderr{step: func(i int, p []byte) (int, error) {
				if i == 0 {
					<-release // the writer holds one record, the queue the next 2048
				}
				return len(p), nil
			}}
			r := started(w)
			offerN(r, "a", 1)
			synctest.Wait()
			offerN(r, "b", 2048+500)
			close(release)
			got := r.Finalize(Snapshot{FinalizeStart: time.Now()})
			want := Stats{Offered: 2549, Emitted: 2049, EnqueueSuppressed: 500}
			if got != want {
				t.Errorf("stats %+v, want %+v", got, want)
			}
			written := w.Written()
			if !strings.Contains(written[2048], `"b2047"`) {
				t.Errorf("last detail %q, want b2047: the newest records are the ones dropped", written[2048])
			}
			assertSummary(t, written, 500)
		})
	})

	fs := realFailures(t)
	t.Run("write errors", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &scriptedStderr{step: func(i int, p []byte) (int, error) {
				switch i % 4 {
				case 1:
					return 0, errWrite
				case 3:
					return len(p), errWrite // an error counts even when n == len(p)
				}
				return len(p), nil
			}}
			r := started(w)
			for range 3 {
				r.Handle(fs.status)
				r.Handle(fs.transport)
				r.Handle(fs.notAttempted)
			}
			offerN(r, "m", 1)
			got := r.Finalize(Snapshot{Admitted: 9, FinalizeStart: time.Now()})
			if want := (Stats{Offered: 10, Emitted: 5, WriteSuppressed: 5}); got != want {
				t.Errorf("stats %+v, want %+v", got, want)
			}
			if dc := r.DeliveryCounts(); dc != (DeliveryCounts{Cat1: 3, Cat2: 3, NotAttempted: 3}) {
				t.Errorf("delivery counts %+v, want 3 of each", dc)
			}
			assertSummary(t, w.Written(), 5)
		})
	})

	t.Run("short writes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &scriptedStderr{step: func(i int, p []byte) (int, error) {
				if i < 3 {
					return len(p) - 1, nil // short, without an error
				}
				return len(p), nil
			}}
			r := started(w)
			offerN(r, "m", 5)
			got := r.Finalize(Snapshot{FinalizeStart: time.Now()})
			if want := (Stats{Offered: 5, Emitted: 2, WriteSuppressed: 3}); got != want {
				t.Errorf("stats %+v, want %+v", got, want)
			}
			assertSummary(t, w.Written(), 3)
		})
	})

	// Each write takes 250 ms. The first record is already being written
	// when finalisation begins; F = 1 s after FinalizeStart no further
	// detail write begins, and the summary is still written.
	for _, c := range []struct {
		name                     string
		startedAgo               time.Duration // FinalizeStart, before the Finalize call
		emitted, flushSuppressed uint64
	}{
		{"flush window from now", 0, 4, 6}, // writes begin at 0, .25, .5, .75; the one due at exactly 1 s does not
		{"flush window from an earlier FinalizeStart", 500 * time.Millisecond, 2, 8},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := &scriptedStderr{step: func(i int, p []byte) (int, error) {
					time.Sleep(250 * time.Millisecond)
					return len(p), nil
				}}
				r := started(w)
				offerN(r, "m", 10)
				synctest.Wait() // the first write has begun
				start := time.Now()
				got := r.Finalize(Snapshot{FinalizeStart: start.Add(-c.startedAgo)})
				if want := (Stats{Offered: 10, Emitted: c.emitted, FlushSuppressed: c.flushSuppressed}); got != want {
					t.Errorf("stats %+v, want %+v", got, want)
				}
				written := w.Written()
				assertSummary(t, written, c.flushSuppressed)
				if len(written) != int(c.emitted)+1 {
					t.Errorf("%d writes, want %d details and the summary", len(written), c.emitted)
				}
				// The details already begun, then the summary's own write.
				if took, want := time.Since(start), time.Duration(c.emitted+1)*250*time.Millisecond; took != want {
					t.Errorf("Finalize took %v, want %v", took, want)
				}
			})
		})
	}
}

// EXE-R1 (D19): with the writer goroutine blocked forever on stderr, M
// Handle calls from many goroutines all return without waiting, and the
// counts are exact: every failure is counted in its category, and every
// record beyond the one being written and the D = 2048 queued is suppressed.
func TestReporter_HandlerNeverWaits(t *testing.T) {
	fs := realFailures(t)
	synctest.Test(t, func(t *testing.T) {
		const workers, rounds = 16, 334 // each worker handles each kind once per round
		release := make(chan struct{})
		w := &scriptedStderr{step: func(i int, p []byte) (int, error) {
			<-release // stderr nobody reads
			return len(p), nil
		}}
		r := started(w)
		r.Handle(fs.status)
		synctest.Wait() // the writer is blocked in its first write

		start := time.Now()
		var returned sync.WaitGroup
		returned.Add(workers)
		for range workers {
			go func() {
				defer returned.Done()
				for range rounds {
					r.Handle(fs.status)
					r.Handle(fs.transport)
					r.Handle(fs.notAttempted)
				}
			}()
		}
		synctest.Wait() // every Handle has returned, or is blocked
		done := make(chan struct{})
		go func() { returned.Wait(); close(done) }()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("Handle calls blocked while the writer was blocked")
		}
		if waited := time.Since(start); waited != 0 {
			t.Errorf("Handle calls took %v of fake time, want 0", waited)
		}
		// 16 × 334 = 5 344 of each kind, and the first status failure.
		if dc, want := r.DeliveryCounts(), (DeliveryCounts{Cat1: 5345, Cat2: 5344, NotAttempted: 5344}); dc != want {
			t.Errorf("delivery counts %+v, want %+v", dc, want)
		}
		const M = 3*workers*rounds + 1 // 16 033 Handle calls

		close(release)
		got := r.Finalize(Snapshot{Admitted: M, FinalizeStart: time.Now()})
		if want := (Stats{Offered: 16033, Emitted: 2049, EnqueueSuppressed: 13984}); got != want {
			t.Errorf("stats %+v, want %+v", got, want)
		}
	})
}

// EXE-R6 (D19): a closed or failing stderr leaves the outcome counts and the
// offered total as they are with a working stderr; only emitted turns into
// write-suppressed. Finalize still returns after attempting the summary.
func TestReporter_OutputFailureNoEffect(t *testing.T) {
	fs := realFailures(t)
	// run uses fake time, so no detail ever falls outside the flush window.
	run := func(t *testing.T, w io.Writer) (dc DeliveryCounts, st Stats) {
		synctest.Test(t, func(t *testing.T) {
			r := started(w)
			for range 4 {
				r.Handle(fs.status)
				r.Handle(fs.transport)
				r.Handle(fs.notAttempted)
			}
			r.Offer(NewRecord(ReadError, nil, "read /dev/stdin: input/output error"))
			dc, st = r.DeliveryCounts(), r.Finalize(Snapshot{Admitted: 12, ReadErrors: 1, FinalizeStart: time.Now()})
		})
		return dc, st
	}
	wantCounts := DeliveryCounts{Cat1: 4, Cat2: 4, NotAttempted: 4}
	var working bytes.Buffer
	if dc, st := run(t, &working); dc != wantCounts || st != (Stats{Offered: 13, Emitted: 13}) {
		t.Fatalf("working stderr: counts %+v, stats %+v", dc, st)
	}
	if !strings.Contains(working.String(), "notify: summary: delivered=0 failed_status=4 failed_transport=4 not_attempted=4 ") {
		t.Errorf("working stderr: summary missing or wrong:\n%s", working.String())
	}

	brokenPipe := func(t *testing.T) io.Writer { // EPIPE: nobody will ever read
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		pr.Close()
		t.Cleanup(func() { pw.Close() })
		return pw
	}
	closedFile := func(t *testing.T) io.Writer {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		pr.Close()
		pw.Close()
		return pw
	}
	failing := func(*testing.T) io.Writer {
		return &scriptedStderr{step: func(int, []byte) (int, error) { return 0, syscall.EIO }}
	}
	for name, mk := range map[string]func(*testing.T) io.Writer{
		"broken pipe": brokenPipe, "closed file": closedFile, "failing writer": failing,
	} {
		t.Run(name, func(t *testing.T) {
			dc, st := run(t, mk(t))
			if dc != wantCounts {
				t.Errorf("delivery counts %+v, want %+v", dc, wantCounts)
			}
			if want := (Stats{Offered: 13, WriteSuppressed: 13}); st != want {
				t.Errorf("stats %+v, want %+v", st, want)
			}
		})
	}
}
