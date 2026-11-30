package app

import (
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

// loopRun is app.Run running on a pipe in the current bubble.
type loopRun struct {
	t     *testing.T
	start time.Time // the loop's start: ticks are at start + k·I
	fake  *fakeNotifier
	pw    *io.PipeWriter
	ended chan struct{} // closed when Run has returned
	res   Result
	// finish ends the input and returns Run's result. It runs once; a
	// cleanup calls it too, so the bubble ends cleanly after a Fatalf.
	finish func() Result
}

func startLoop(t *testing.T, interval time.Duration, s script) *loopRun {
	t.Helper()
	pr, pw := io.Pipe()
	r := &loopRun{t: t, start: time.Now(), fake: newFakeNotifier(s), pw: pw, ended: make(chan struct{})}
	go func() {
		r.res = Run(Deps{Notifier: r.fake, Diagnostics: noDiagnostics{}, Input: pr, Interval: interval, MaxLine: 1024})
		close(r.ended)
	}()
	r.finish = sync.OnceValue(func() Result {
		r.eof()
		<-r.ended
		return r.res
	})
	t.Cleanup(func() { r.finish() })
	return r
}

// write sends lines to the input in one write.
func (r *loopRun) write(lines ...string) {
	if _, err := io.WriteString(r.pw, strings.Join(lines, "\n")+"\n"); err != nil {
		r.t.Errorf("write: %v", err)
	}
}

// eof ends the input.
func (r *loopRun) eof() { r.pw.Close() }

// sleepUntil sleeps until fake time at since the loop started.
func (r *loopRun) sleepUntil(at time.Duration) { time.Sleep(at - time.Since(r.start)) }

// assertClosedOnceAt fails unless Run has returned and Close was called
// exactly once, at fake time at.
func (r *loopRun) assertClosedOnceAt(at time.Duration) {
	r.t.Helper()
	if !r.returned() {
		r.t.Errorf("Run had not returned at %v", time.Since(r.start))
	}
	if n, last := r.fake.Closes(); n != 1 || last != at {
		r.t.Errorf("Close called %d times, last at %v; want once at %v", n, last, at)
	}
}

// returned reports whether Run has returned.
func (r *loopRun) returned() bool {
	select {
	case <-r.ended:
		return true
	default:
		return false
	}
}

const I = time.Second // the tick interval in the loop tests

// fracI is f·I.
func fracI(f float64) time.Duration { return time.Duration(f * float64(I)) }

// EXE-T1 (D22): with lines available at once, no Notify happens before
// start + I; the first tick submits them at start + I, and later ticks run
// at start + k·I.
func TestLoop_FirstTickAtStartPlusI(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := startLoop(t, I, nil)
		for i := range 3 {
			r.write(fmt.Sprintf("early-%d", i))
		}
		time.Sleep(I - time.Millisecond)
		synctest.Wait()
		if c := r.fake.Calls(); len(c) != 0 {
			t.Fatalf("Notify called before start + I: %v", c)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		want := []call{{I, "early-0", nil}, {I, "early-1", nil}, {I, "early-2", nil}}
		if c := r.fake.Calls(); !slices.Equal(c, want) {
			t.Fatalf("calls %v, want %v", c, want)
		}
		time.Sleep(I / 2)
		r.write("later")
		time.Sleep(I / 2)
		synctest.Wait()
		if c := r.fake.Calls(); len(c) != 4 || c[3] != (call{2 * I, "later", nil}) {
			t.Errorf("calls %v, want the later line at start + 2I", c)
		}
		if res := r.finish(); res.ExitCode != 0 {
			t.Errorf("exit code %d, want 0", res.ExitCode)
		}
		if n, _ := r.fake.Closes(); n != 1 {
			t.Errorf("Close called %d times, want exactly once after EOF", n)
		}
	})
}

// EXE-F4 (D15, D22): lines written between ticks reach the library only at
// the next tick boundary, one Notify call per line, in input order.
func TestLoop_SubmitsOnlyAtTicks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := startLoop(t, I, nil)
		writes := []struct {
			at   time.Duration
			line string
			tick time.Duration // the boundary at which it must be submitted
		}{
			{200 * time.Millisecond, "a", I},
			{700 * time.Millisecond, "b", I},
			{1300 * time.Millisecond, "c", 2 * I},
			{2999 * time.Millisecond, "d", 3 * I},
			{3000 * time.Millisecond, "e", 4 * I}, // written exactly as tick 3 runs: no later than tick 4
			{5500 * time.Millisecond, "f", 6 * I},
		}
		elapsed := time.Duration(0)
		for _, w := range writes {
			time.Sleep(w.at - elapsed)
			elapsed = w.at
			synctest.Wait() // a tick due now runs first
			r.write(w.line)
		}
		time.Sleep(7*I - elapsed)
		synctest.Wait()
		calls := r.fake.Calls()
		if len(calls) != len(writes) {
			t.Fatalf("%d Notify calls %v, want one per line (%d)", len(calls), calls, len(writes))
		}
		for i, c := range calls {
			if c.at%I != 0 {
				t.Errorf("%q submitted at %v, not at a tick boundary", c.msg, c.at)
			}
			if c.msg != writes[i].line || c.at != writes[i].tick {
				t.Errorf("call %d = %q at %v, want %q at %v", i, c.msg, c.at, writes[i].line, writes[i].tick)
			}
		}
		if res := r.finish(); res.ExitCode != 0 {
			t.Errorf("exit code %d, want 0", res.ExitCode)
		}
		if n, _ := r.fake.Closes(); n != 1 {
			t.Errorf("Close called %d times, want exactly once after EOF", n)
		}
	})
}

// D20, D24: without a signal, no failure is exit 0 and any failure exit 1;
// the first shutdown signal decides the status whatever failed: SIGINT 130,
// SIGTERM 143.
func TestExitCode(t *testing.T) {
	for _, c := range []struct {
		first    os.Signal
		failures uint64
		want     int
	}{
		{nil, 0, 0}, {nil, 1, 1}, {nil, 3, 1},
		{syscall.SIGINT, 0, 130}, {syscall.SIGINT, 5, 130},
		{syscall.SIGTERM, 0, 143}, {syscall.SIGTERM, 5, 143},
	} {
		if got := ExitCode(c.first, c.failures); got != c.want {
			t.Errorf("ExitCode(%v, %d) = %d, want %d", c.first, c.failures, got, c.want)
		}
	}
}
