package app

import (
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// EXE-E2 (D17): EOF doesn't end the run early or skip ticks. Twenty lines
// and EOF arrive at once; the library admits two per tick. Every line is
// submitted, in order, two per tick at 1I … 10I, and Close starts only after
// the tick that submits the last one.
func TestLoop_EOFDoesNotSkipTicks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		qf := notifier.ErrQueueFull
		in := lines("m", 20)
		r := startLoop(t, I, perTick(2))
		r.write(in...)
		r.eof()
		time.Sleep(10 * I)
		synctest.Wait()

		var want []call
		for k := 1; k <= 10; k++ {
			at := time.Duration(k) * I
			want = append(want, call{at, in[2*k-2], nil}, call{at, in[2*k-1], nil})
			if k < 10 {
				want = append(want, call{at, in[2*k], qf})
			}
		}
		assertCalls(t, r.fake.Calls(), want)
		r.assertClosedOnceAt(10 * I)
		if res := r.finish(); res.ExitCode != 0 || res.Snapshot.Admitted != 20 {
			t.Errorf("exit code %d, admitted %d; want 0 and 20", res.ExitCode, res.Snapshot.Admitted)
		}
	})
}

// EXE-A2 (D16): no busy retry. A tick stops at the first queue-full refusal,
// so it sees at most one, and it is the tick's last Notify call; the
// refused line waits for the next tick.
func TestLoop_AtMostOneQueueFullPerTick(t *testing.T) {
	qf := notifier.ErrQueueFull
	t.Run("refused first", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := startLoop(t, I, func(_ string, _ int, at time.Duration) step {
				if at < 3*I {
					return step{err: qf} // full until 3I
				}
				return step{}
			})
			r.write(lines("l", 5)...)
			time.Sleep(4 * I)
			synctest.Wait()
			assertCalls(t, r.fake.Calls(), []call{
				{I, "l00", qf},
				{2 * I, "l00", qf},
				{3 * I, "l00", nil}, {3 * I, "l01", nil}, {3 * I, "l02", nil}, {3 * I, "l03", nil}, {3 * I, "l04", nil},
			})
		})
	})
	t.Run("refused after admitting some", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := startLoop(t, I, perTick(2))
			r.write(lines("l", 5)...)
			time.Sleep(4 * I)
			synctest.Wait()
			assertCalls(t, r.fake.Calls(), []call{
				{I, "l00", nil}, {I, "l01", nil}, {I, "l02", qf},
				{2 * I, "l02", nil}, {2 * I, "l03", nil}, {2 * I, "l04", qf},
				{3 * I, "l04", nil},
			})
		})
	})
}

// EXE-A3 (D16): retained lines resume on later ticks, starting with the
// refused line, in input order, ahead of lines that arrived since.
func TestLoop_RetainedOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		qf := notifier.ErrQueueFull
		r := startLoop(t, I, perMessage(map[string][]step{
			"l02": {{err: qf}},
			"l04": {{err: qf}},
		}))
		r.write(lines("l", 5)...)
		r.sleepUntil(fracI(1.5))
		r.write("n00")
		r.sleepUntil(4 * I)
		synctest.Wait()
		assertCalls(t, r.fake.Calls(), []call{
			{I, "l00", nil}, {I, "l01", nil}, {I, "l02", qf},
			{2 * I, "l02", nil}, {2 * I, "l03", nil}, {2 * I, "l04", qf},
			{3 * I, "l04", nil}, {3 * I, "n00", nil},
		})
	})
}
