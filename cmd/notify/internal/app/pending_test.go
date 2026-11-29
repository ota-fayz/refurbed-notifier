package app

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// pipeRun is app.Run on an io.Pipe in the current bubble, counting the
// committed lines through OnCommit.
type pipeRun struct {
	pw        *io.PipeWriter
	fake      *fakeNotifier
	committed atomic.Int64
	result    chan Result
}

func startPipeRun(t *testing.T, interval time.Duration, maxLine int, s script) *pipeRun {
	t.Helper()
	pr, pw := io.Pipe()
	r := &pipeRun{pw: pw, fake: newFakeNotifier(s), result: make(chan Result, 1)}
	go func() {
		r.result <- Run(Deps{
			Notifier: r.fake, Diagnostics: noDiagnostics{}, Input: pr, Interval: interval, MaxLine: maxLine,
			OnCommit: func(total int) { r.committed.Store(int64(total)) },
		})
	}()
	return r
}

// EXE-B1 (D15): stdin is read independently of ticks. Under an interval of
// an hour, a pipe writer's 1000 separate writes all return, and every line
// is committed, before any tick and without fake time passing.
func TestLoop_ContinuousReading(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		r := startPipeRun(t, time.Hour, 1024, nil)
		const n = 1000
		for i := range n {
			if _, err := fmt.Fprintf(r.pw, "line-%d\n", i); err != nil { // returns once the reader took it
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if waited := time.Since(start); waited != 0 {
			t.Errorf("the writes took %v of fake time, want 0", waited)
		}
		if got := r.committed.Load(); got != n {
			t.Errorf("%d lines committed before the first tick, want %d", got, n)
		}
		if c := r.fake.Calls(); len(c) != 0 {
			t.Errorf("%d Notify calls before the first tick", len(c))
		}
		r.pw.Close()
		if res := <-r.result; res.Snapshot.Admitted != n {
			t.Errorf("admitted %d, want %d", res.Snapshot.Admitted, n)
		}
	})
}

// EXE-B2 (D15, AD7): with an endless fast writer and a library that refuses
// every line, pending input stays within its budget P = max(1 MiB, S + 64),
// each line costing its length + 64; reading stops only when one more line
// of S bytes would not fit, and the writer is then durably blocked, ahead of
// the committed lines by at most the reader's 64 KiB read-ahead and the one
// event it holds. Once the library accepts again, every line is admitted:
// the budget is released as lines leave.
func TestLoop_BoundedPendingInput(t *testing.T) {
	for _, c := range []struct {
		name      string
		s, length int
	}{
		{"empty lines", 1024, 0},
		{"100-byte lines", 1024, 100},
		{"lines of S bytes", 1024, 1024},
		{"lines of S bytes, S above 1 MiB", 2 << 20, 2 << 20},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := max(1<<20, c.s+64)
				cost := c.length + 64
				limit := 2*p/cost + 2*(64<<10)/(c.length+1) + 10 // well past what the budget and read-ahead hold

				var stalled atomic.Bool
				stalled.Store(true)
				r := startPipeRun(t, I, c.s, func(string, int, time.Duration) step {
					if stalled.Load() {
						return step{err: notifier.ErrQueueFull}
					}
					return step{}
				})
				var written atomic.Int64
				writerDone := make(chan struct{})
				go func() {
					defer close(writerDone)
					line := strings.Repeat("x", c.length) + "\n"
					for range limit {
						if _, err := io.WriteString(r.pw, line); err != nil {
							return
						}
						written.Add(1)
					}
				}()
				finish := sync.OnceValue(func() Result { // let the run end, even after a Fatalf
					stalled.Store(false)
					select {
					case <-writerDone:
					case <-time.After(time.Hour):
						t.Fatalf("the writer was still blocked an hour after the library accepted again (%d lines committed)", r.committed.Load())
					}
					r.pw.Close()
					return <-r.result
				})
				defer finish()
				time.Sleep(3 * I)
				synctest.Wait()

				committed, w := int(r.committed.Load()), int(written.Load())
				select {
				case <-writerDone:
					t.Fatalf("the writer wrote all %d lines: reading did not stop (%d committed)", w, committed)
				default:
				}
				if committed*cost > p {
					t.Errorf("%d lines committed cost %d bytes, over P = %d", committed, committed*cost, p)
				}
				if room := p - committed*cost; room >= c.s+64 {
					t.Errorf("reading stopped with %d bytes of P free, room for another line of S = %d", room, c.s)
				}
				if ahead, most := w-committed, (64<<10)/(c.length+1)+2; ahead > most {
					t.Errorf("the writer is %d lines ahead of the committed ones, want at most %d", ahead, most)
				}
				if res := finish(); res.Snapshot.Admitted != uint64(limit) {
					t.Errorf("admitted %d once the library accepted again, want all %d", res.Snapshot.Admitted, limit)
				}
			})
		})
	}
}
