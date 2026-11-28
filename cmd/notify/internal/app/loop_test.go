package app

import (
	"context"
	"fmt"
	"io"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ota-fayz/refurbed-notifier/cmd/notify/internal/report"
)

// call is one Notify call seen by fakeNotifier.
type call struct {
	at  time.Duration // fake time since the loop started
	msg string
}

// fakeNotifier records every Notify call with its fake time and accepts it.
type fakeNotifier struct {
	start  time.Time
	mu     sync.Mutex
	calls  []call
	closes int
}

func (f *fakeNotifier) Notify(m []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{time.Since(f.start), string(m)})
	return nil
}

func (f *fakeNotifier) Close(ctx context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	return nil
}

// Closes returns how many times Close was called.
func (f *fakeNotifier) Closes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closes
}

func (f *fakeNotifier) Calls() []call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// noDiagnostics is a Diagnostics with no delivery failures.
type noDiagnostics struct{}

func (noDiagnostics) Offer(report.Record)                   {}
func (noDiagnostics) DeliveryCounts() report.DeliveryCounts { return report.DeliveryCounts{} }

// startLoop starts app.Run on a pipe in the current bubble. write sends one
// line; finish closes stdin and returns Run's result (once; a cleanup calls
// it too).
func startLoop(t *testing.T, interval time.Duration) (fake *fakeNotifier, write func(string), finish func() Result) {
	t.Helper()
	fake = &fakeNotifier{start: time.Now()}
	pr, pw := io.Pipe()
	done := make(chan Result, 1)
	go func() {
		done <- Run(Deps{Notifier: fake, Diagnostics: noDiagnostics{}, Input: pr, Interval: interval, MaxLine: 1024})
	}()
	write = func(line string) {
		if _, err := io.WriteString(pw, line+"\n"); err != nil {
			t.Errorf("write: %v", err)
		}
	}
	finish = sync.OnceValue(func() Result {
		pw.Close() // EOF: the loop closes the client and returns
		return <-done
	})
	t.Cleanup(func() { finish() }) // also after a Fatalf, so the bubble ends cleanly
	return fake, write, finish
}

// EXE-T1 (D22): with lines available at once, no Notify happens before
// start + I; the first tick submits them at start + I, and later ticks run
// at start + k·I.
func TestLoop_FirstTickAtStartPlusI(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const I = time.Second
		fake, write, finish := startLoop(t, I)
		for i := range 3 {
			write(fmt.Sprintf("early-%d", i))
		}
		time.Sleep(I - time.Millisecond)
		synctest.Wait()
		if c := fake.Calls(); len(c) != 0 {
			t.Fatalf("Notify called before start + I: %v", c)
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		want := []call{{I, "early-0"}, {I, "early-1"}, {I, "early-2"}}
		if c := fake.Calls(); !slices.Equal(c, want) {
			t.Fatalf("calls %v, want %v", c, want)
		}
		time.Sleep(I / 2)
		write("later")
		time.Sleep(I / 2)
		synctest.Wait()
		if c := fake.Calls(); len(c) != 4 || c[3] != (call{2 * I, "later"}) {
			t.Errorf("calls %v, want the later line at start + 2I", c)
		}
		if r := finish(); r.ExitCode != 0 {
			t.Errorf("exit code %d, want 0", r.ExitCode)
		}
		if n := fake.Closes(); n != 1 {
			t.Errorf("Close called %d times, want exactly once after EOF", n)
		}
	})
}

// EXE-F4 (D15, D22): lines written between ticks reach the library only at
// the next tick boundary, one Notify call per line, in input order.
func TestLoop_SubmitsOnlyAtTicks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const I = time.Second
		fake, write, finish := startLoop(t, I)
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
			write(w.line)
		}
		time.Sleep(7*I - elapsed)
		synctest.Wait()
		calls := fake.Calls()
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
		if r := finish(); r.ExitCode != 0 {
			t.Errorf("exit code %d, want 0", r.ExitCode)
		}
		if n := fake.Closes(); n != 1 {
			t.Errorf("Close called %d times, want exactly once after EOF", n)
		}
	})
}

// D20 (without signals, which later tickets add): no failure is exit 0, any
// failure is exit 1.
func TestExitCode(t *testing.T) {
	for failures, want := range map[uint64]int{0: 0, 1: 1, 3: 1} {
		if got := ExitCode(failures); got != want {
			t.Errorf("ExitCode(%d) = %d, want %d", failures, got, want)
		}
	}
}
