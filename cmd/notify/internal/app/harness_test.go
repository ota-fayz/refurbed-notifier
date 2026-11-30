package app

// Shared test infrastructure: the scripted fake Notifier and common assertions. No tests.

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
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
