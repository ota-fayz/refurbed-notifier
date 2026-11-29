package app

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// EXE-T3 (D22, spec §4.12): boundaries that fall due while a tick runs
// coalesce into one tick, run as soon as that tick ends; the tick after it
// is back on the anchored grid start + k·I. A line refused with queue full
// stays pending, so each coalesced tick is visible as a retry of it.
func TestLoop_Coalescing(t *testing.T) {
	qf := notifier.ErrQueueFull
	// The spec's worked example:
	//   - tick 1 (1I): a takes until 4.5I, then b is refused;
	//   - one coalesced tick at 4.5I for the missed 2I, 3I and 4I: b, then y
	//     is refused (more coalesced ticks would retry y at once);
	//   - the next tick is at 5I: y, then c, written during tick 1.
	t.Run("worked example", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := startLoop(t, I, perMessage(map[string][]step{
				"a": {{sleep: fracI(3.5)}},
				"b": {{err: qf}},
				"y": {{err: qf}},
			}))
			r.write("a", "b", "y")
			r.sleepUntil(2 * I)
			r.write("c")
			r.sleepUntil(6 * I)
			synctest.Wait()
			assertCalls(t, r.fake.Calls(), []call{
				{I, "a", nil},
				{fracI(4.5), "b", qf},
				{fracI(4.5), "b", nil},
				{fracI(4.5), "y", qf},
				{5 * I, "y", nil},
				{5 * I, "c", nil},
			})
		})
	})
	// The coalesced tick overruns too:
	//   - tick 1 (1I): a takes until 4.5I, then b is refused;
	//   - a coalesced tick at 4.5I: b takes until 5.7I, then y is refused;
	//   - one coalesced tick at 5.7I for the missed 5I: y is refused again;
	//   - the next tick is at 6I (anchored; not 5.7I + I): y, then c.
	t.Run("repeated overrun", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := startLoop(t, I, perMessage(map[string][]step{
				"a": {{sleep: fracI(3.5)}},
				"b": {{err: qf}, {sleep: fracI(1.2)}},
				"y": {{err: qf}, {err: qf}},
			}))
			r.write("a", "b", "y")
			r.sleepUntil(2 * I)
			r.write("c")
			r.sleepUntil(7 * I)
			synctest.Wait()
			assertCalls(t, r.fake.Calls(), []call{
				{I, "a", nil},
				{fracI(4.5), "b", qf},
				{fracI(4.5), "b", nil},
				{fracI(5.7), "y", qf},
				{fracI(5.7), "y", qf},
				{6 * I, "y", nil},
				{6 * I, "c", nil},
			})
		})
	})
}

// EXE-T2 (D22): two ticks are never processed at the same time. Every Notify
// call takes 1.3I, so tick 1 runs from 1I to 6.2I, past four boundaries, and
// its coalesced tick until 10.1I. One call is refused, so the coalesced tick
// has lines to submit. If a tick could start while another runs, two calls would be in
// progress at once, or a call would start before the previous one ended.
func TestLoop_TicksNeverOverlap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const took = 1300 * time.Millisecond
		r := startLoop(t, I, func(msg string, attempt int, _ time.Duration) step {
			if msg == "l3" && attempt == 0 {
				return step{sleep: took, err: notifier.ErrQueueFull}
			}
			return step{sleep: took}
		})
		in := []string{"l0", "l1", "l2", "l3", "l4", "l5"}
		r.write(in...)
		r.sleepUntil(fracI(2.5)) // during tick 1
		r.write("l6")
		r.sleepUntil(13 * I)
		synctest.Wait()

		if n := r.fake.MaxActive(); n != 1 {
			t.Errorf("%d Notify calls were in progress at once, want 1", n)
		}
		calls := r.fake.Calls()
		for i := 1; i < len(calls); i++ {
			if gap := calls[i].at - calls[i-1].at; gap < took {
				t.Errorf("%v started %v after %v, before that call ended", calls[i], gap, calls[i-1])
			}
		}
		var admitted []string
		for _, c := range calls {
			if c.err == nil {
				admitted = append(admitted, c.msg)
			}
		}
		if want := append(in, "l6"); !slices.Equal(admitted, want) {
			t.Errorf("admitted %v, want %v; calls %v", admitted, want, calls)
		}
	})
}

// EXE-T4 (D22): a tick submits only the lines pending when it starts. A line
// that arrives while a tick runs is submitted in a later tick, after any
// lines retained from earlier ticks.
func TestLoop_SnapshotBoundary(t *testing.T) {
	t.Run("arrival during a tick", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := startLoop(t, I, perMessage(map[string][]step{"a": {{sleep: I / 2}}}))
			r.write("a")
			r.sleepUntil(fracI(1.2)) // tick 1 is still submitting a
			r.write("b")
			r.sleepUntil(3 * I)
			synctest.Wait()
			assertCalls(t, r.fake.Calls(), []call{{I, "a", nil}, {2 * I, "b", nil}})
		})
	})
	t.Run("retained lines come first", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			qf := notifier.ErrQueueFull
			r := startLoop(t, I, perMessage(map[string][]step{"old": {{err: qf}}}))
			r.write("old")
			r.sleepUntil(fracI(1.5)) // after tick 1 refused old
			r.write("new")
			r.sleepUntil(3 * I)
			synctest.Wait()
			assertCalls(t, r.fake.Calls(), []call{{I, "old", qf}, {2 * I, "old", nil}, {2 * I, "new", nil}})
		})
	})
}

// EXE-T5 (D22): once the input has ended, nothing is pending and no tick is
// running, Close starts at once; the loop doesn't wait for another tick.
// Lines still pending at EOF are submitted at the next tick, and Close
// follows it.
func TestLoop_NoExtraTickAtEOF(t *testing.T) {
	cases := []struct {
		name      string
		steps     map[string][]step
		run       func(r *loopRun) // writes and EOF, from fake time 0
		wantCalls []call
		closeAt   time.Duration
	}{
		{
			name:    "empty input",
			run:     func(r *loopRun) { r.eof() },
			closeAt: 0,
		},
		{
			name: "EOF between ticks",
			run: func(r *loopRun) {
				r.write("a")
				r.sleepUntil(fracI(1.3))
				r.eof()
			},
			wantCalls: []call{{I, "a", nil}},
			closeAt:   fracI(1.3),
		},
		{
			name:  "EOF during a tick",
			steps: map[string][]step{"a": {{sleep: I / 2}}},
			run: func(r *loopRun) {
				r.write("a")
				r.sleepUntil(fracI(1.2))
				r.eof()
			},
			wantCalls: []call{{I, "a", nil}},
			closeAt:   fracI(1.5), // when the tick ends
		},
		{
			name: "EOF with a line pending",
			run: func(r *loopRun) {
				r.sleepUntil(fracI(0.5))
				r.write("b")
				r.sleepUntil(fracI(0.6))
				r.eof()
			},
			wantCalls: []call{{I, "b", nil}},
			closeAt:   I, // right after the tick that submits it
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := startLoop(t, I, perMessage(c.steps))
				c.run(r)
				r.sleepUntil(c.closeAt)
				synctest.Wait()
				r.assertClosedOnceAt(c.closeAt)
				assertCalls(t, r.fake.Calls(), c.wantCalls)
			})
		})
	}
}
