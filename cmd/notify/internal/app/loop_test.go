package app

import (
	"context"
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

	notifier "github.com/ota-fayz/refurbed-notifier"
	"github.com/ota-fayz/refurbed-notifier/cmd/notify/internal/report"
)

// call is one Notify call seen by fakeNotifier.
type call struct {
	at  time.Duration // fake time since the loop started
	msg string
	err error // what Notify returned
}

func (c call) String() string {
	if c.err != nil {
		return fmt.Sprintf("%v %q→%v", c.at, c.msg, c.err)
	}
	return fmt.Sprintf("%v %q", c.at, c.msg)
}

// step is what fakeNotifier does for one Notify call: sleep for a fake
// duration (a slow call), then return err.
type step struct {
	sleep time.Duration
	err   error
}

// script decides each Notify call's step from the message, how many times
// that message was tried before, and the fake time of the call. A nil script
// admits every call at once.
type script func(msg string, attempt int, at time.Duration) step

// perMessage scripts the attempts of individual messages; attempts beyond
// the list, and other messages, are admitted at once.
func perMessage(steps map[string][]step) script {
	return func(msg string, attempt int, _ time.Duration) step {
		if s := steps[msg]; attempt < len(s) {
			return s[attempt]
		}
		return step{}
	}
}

// maxCalls bounds a scripted run: after this many calls the fake admits
// everything, so a loop that retries without end still drains and the test
// fails on its call list instead of hanging.
const maxCalls = 1000

// fakeNotifier records every Notify call with its fake time and result, and
// how many calls were in progress at once. The fake time identifies the
// tick: a tick's calls share its start time, except after a slow call.
type fakeNotifier struct {
	start  time.Time
	script script
	// drain is how long Close takes to drain when its context is not
	// cancelled first; 0 returns at once.
	drain time.Duration
	// windDown is how long Close still takes to return once its context is
	// cancelled, as the library's does while it closes connections.
	windDown time.Duration

	mu                sync.Mutex
	calls             []call
	attempts          map[string]int
	active, maxActive int
	closes            int
	closedAt          time.Duration // when the last Close began
	closeEnd          time.Duration // when it returned
}

func newFakeNotifier(s script) *fakeNotifier {
	return &fakeNotifier{start: time.Now(), script: s, attempts: map[string]int{}}
}

func (f *fakeNotifier) Notify(m []byte) error {
	msg, at := string(m), time.Since(f.start)
	f.mu.Lock()
	var st step
	if f.script != nil && len(f.calls) < maxCalls {
		st = f.script(msg, f.attempts[msg], at)
	}
	f.attempts[msg]++
	f.calls = append(f.calls, call{at, msg, st.err})
	f.active++
	f.maxActive = max(f.maxActive, f.active)
	f.mu.Unlock()

	time.Sleep(st.sleep)
	f.mu.Lock()
	f.active--
	f.mu.Unlock()
	return st.err
}

// Close drains for f.drain of fake time, or until ctx is done: it then
// takes f.windDown more and returns an error matching
// notifier.ErrInterrupted and ctx's cause, as the library's Close does.
func (f *fakeNotifier) Close(ctx context.Context) error {
	f.mu.Lock()
	f.closes++
	f.closedAt = time.Since(f.start)
	drain, windDown := f.drain, f.windDown
	f.mu.Unlock()

	var err error
	if drain > 0 {
		t := time.NewTimer(drain)
		defer t.Stop()
		select {
		case <-t.C:
		case <-ctx.Done():
			err = fmt.Errorf("%w: %w", notifier.ErrInterrupted, context.Cause(ctx))
			time.Sleep(windDown)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closeEnd = time.Since(f.start)
	return err
}

// CloseEnd returns the fake time at which the last Close returned.
func (f *fakeNotifier) CloseEnd() time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closeEnd
}

// Closes returns how many times Close was called, and the fake time of the
// last call.
func (f *fakeNotifier) Closes() (n int, at time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closes, f.closedAt
}

func (f *fakeNotifier) Calls() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// MaxActive returns the most Notify calls that were ever in progress at once.
func (f *fakeNotifier) MaxActive() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxActive
}

// perTick scripts a library whose queue takes k messages per tick: calls at
// one fake instant are admitted until k were, then refused with queue full.
func perTick(k int) script {
	at, n := time.Duration(-1), 0
	return func(_ string, _ int, now time.Duration) step {
		if now != at {
			at, n = now, 0
		}
		if n == k {
			return step{err: notifier.ErrQueueFull}
		}
		n++
		return step{}
	}
}

// noDiagnostics is a Diagnostics with no delivery failures.
type noDiagnostics struct{}

func (noDiagnostics) Offer(report.Record)                   {}
func (noDiagnostics) DeliveryCounts() report.DeliveryCounts { return report.DeliveryCounts{} }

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

// lines returns n distinct lines with the given prefix.
func lines(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%02d", prefix, i)
	}
	return out
}

// assertCalls fails unless the loop made exactly the wanted Notify calls.
func assertCalls(t *testing.T, got, want []call) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("Notify calls:\n got %v\nwant %v", got, want)
	}
}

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
