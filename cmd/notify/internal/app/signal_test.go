package app

import (
	"bytes"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
	"github.com/ota-fayz/refurbed-notifier/cmd/notify/internal/report"
)

// shutdownSignal is a signal that shuts down gracefully (D24), with its exit
// status and its name in the summary.
type shutdownSignal struct {
	name string
	sig  os.Signal
	exit int
}

// shutdownSignals are both; the signal tests run once with each (EXE-G1).
var shutdownSignals = []shutdownSignal{{"SIGINT", syscall.SIGINT, 130}, {"SIGTERM", syscall.SIGTERM, 143}}

// eachSignal runs body under synctest once per shutdown signal.
func eachSignal(t *testing.T, body func(t *testing.T, s shutdownSignal)) {
	for _, s := range shutdownSignals {
		t.Run(s.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { body(t, s) })
		})
	}
}

// assertExit fails unless the run's exit status is want.
func assertExit(t *testing.T, res Result, want int) {
	t.Helper()
	if res.ExitCode != want {
		t.Errorf("exit code %d, want %d", res.ExitCode, want)
	}
}

// sigLoop is app.Run on a pipe in the current bubble, with an injected
// signal channel and the real Reporter writing to a buffer.
type sigLoop struct {
	t         *testing.T
	start     time.Time
	fake      *fakeNotifier
	pw        *io.PipeWriter
	sig       chan os.Signal
	committed atomic.Int64
	rep       *report.Reporter
	out       bytes.Buffer // the Reporter's stderr; read only after finish
	ended     chan struct{}
	res       Result
	finish    func() (Result, []string)
}

// loopOptions configures startSigLoop.
type loopOptions struct {
	grace  time.Duration
	script script
	drain  time.Duration // how long Close drains when not interrupted
	// windDown is how long Close takes to return once interrupted.
	windDown time.Duration
}

// startSigLoop starts Run on a pipe with the fake Notifier, the real
// Reporter, an injected signal channel and interval I. finish waits for Run,
// finalises the Reporter and returns the stderr lines; a cleanup calls it too.
func startSigLoop(t *testing.T, o loopOptions) *sigLoop {
	t.Helper()
	pr, pw := io.Pipe()
	r := &sigLoop{t: t, start: time.Now(), fake: newFakeNotifier(o.script), pw: pw, sig: make(chan os.Signal, 2), ended: make(chan struct{})}
	r.fake.drain, r.fake.windDown = o.drain, o.windDown
	r.rep = report.New(&r.out)
	r.rep.Start()
	go func() {
		r.res = Run(Deps{
			Notifier: r.fake, Diagnostics: r.rep, Input: pr, Signals: r.sig, Interval: I, Grace: o.grace, MaxLine: 1024,
			OnCommit: func(total int) { r.committed.Store(int64(total)) },
		})
		close(r.ended)
	}()
	r.finish = sync.OnceValues(func() (Result, []string) {
		select {
		case <-r.ended:
		case <-time.After(time.Hour):
			r.pw.Close() // EOF: lets a run that ignored the signal end, so the bubble does
			<-r.ended
			t.Errorf("Run had not returned an hour after the test's last step")
		}
		r.rep.Finalize(r.res.Snapshot)
		r.pw.Close() // the reader may still be blocked in Read: it then exits
		return r.res, strings.Split(strings.TrimSuffix(r.out.String(), "\n"), "\n")
	})
	t.Cleanup(func() {
		r.pw.Close()
		r.finish()
	})
	return r
}

// write sends lines to the input in one write, which returns once the reader
// has taken them.
func (r *sigLoop) write(lines ...string) {
	if _, err := io.WriteString(r.pw, strings.Join(lines, "\n")+"\n"); err != nil {
		r.t.Errorf("write: %v", err)
	}
}

// at sleeps until fake time at since the loop started.
func (r *sigLoop) at(at time.Duration) { time.Sleep(at - time.Since(r.start)) }

// assertOneClose fails unless Close was called exactly once, starting at
// began and returning at returned.
func (r *sigLoop) assertOneClose(began, returned time.Duration) {
	r.t.Helper()
	if n, at := r.fake.Closes(); n != 1 || at != began {
		r.t.Errorf("Close called %d times, last at %v; want once, at %v", n, at, began)
	}
	if end := r.fake.CloseEnd(); end != returned {
		r.t.Errorf("Close returned at %v, want %v", end, returned)
	}
}

// EXE-F6, EXE-G1 (D18, D24, D28): after the first SIGINT or SIGTERM no
// further line is committed to pending and no further Notify is made. The
// pending lines are counted as not submitted, once, and Close starts at the
// signal. The reader is never waited for: one case has it blocked in Read,
// the other blocked handing over a line.
func TestLoop_FirstSignalStopsInput(t *testing.T) {
	t.Run("reader blocked in Read", func(t *testing.T) {
		eachSignal(t, func(t *testing.T, s shutdownSignal) {
			r := startSigLoop(t, loopOptions{grace: I, script: perTick(2)})
			r.write("a", "b", "c", "d", "e")
			r.at(fracI(1.5)) // a and b admitted at I; c, d, e pending; the reader waits in Read
			r.sig <- s.sig
			synctest.Wait()
			r.write("late-1", "late-2") // the reader takes them, then sees stop
			r.at(3 * I)
			res, stderr := r.finish()

			assertCalls(t, r.fake.Calls(), []call{{I, "a", nil}, {I, "b", nil}, {I, "c", notifier.ErrQueueFull}})
			r.assertOneClose(fracI(1.5), fracI(1.5))
			if got := r.committed.Load(); got != 5 {
				t.Errorf("%d lines committed, want 5: none after the signal", got)
			}
			assertStderrLines(t, stderr, []string{"notify: shutdown signal: 3 pending line(s) not submitted"},
				"delivered=2", "not_submitted=3", "shutdown="+s.name, "drain=completed")
			assertExit(t, res, s.exit)
		})
	})
	t.Run("reader blocked handing over a line", func(t *testing.T) {
		eachSignal(t, func(t *testing.T, s shutdownSignal) {
			slow := perMessage(map[string][]step{"a": {{sleep: I / 2}}})
			r := startSigLoop(t, loopOptions{grace: I, script: slow})
			r.write("a", "b")
			r.at(fracI(1.2)) // the tick's Notify(a) runs until 1.5I
			r.write("c")     // read, but the loop is busy: the reader holds it
			r.at(fracI(1.3))
			r.sig <- s.sig
			r.at(3 * I)
			res, stderr := r.finish()

			assertCalls(t, r.fake.Calls(), []call{{I, "a", nil}}) // the tick stops before b
			r.assertOneClose(fracI(1.5), fracI(1.5))
			if got := r.committed.Load(); got != 2 {
				t.Errorf("%d lines committed, want 2: c was never handed over", got)
			}
			assertStderrLines(t, stderr, []string{"notify: shutdown signal: 1 pending line(s) not submitted"},
				"delivered=1", "not_submitted=1", "shutdown="+s.name, "drain=completed")
			assertExit(t, res, s.exit)
		})
	})
}

// EXE-F6 (D18, D28): however the reader's choice between handing over a
// line and stopping falls, a line read after the signal, while the drain
// still runs, is never committed: it would be counted neither as admitted
// nor as not submitted. The choice is a select, so the scenario runs 32
// times per signal.
func TestLoop_NoLineCommittedAfterSignal(t *testing.T) {
	eachSignal(t, func(t *testing.T, s shutdownSignal) {
		for range 32 {
			r := startSigLoop(t, loopOptions{grace: I, drain: 10 * I}) // the drain runs until the grace ends it at 2.5I
			r.write("a")
			r.at(fracI(1.5)) // a admitted at I; the reader waits in Read
			r.sig <- s.sig
			synctest.Wait()
			r.write("late")
			r.at(3 * I)
			_, stderr := r.finish()
			if got := r.committed.Load(); got != 1 {
				t.Fatalf("%d lines committed, want 1: none after the signal", got)
			}
			assertStderrLines(t, stderr, nil, "delivered=1", "not_submitted=0")
		}
	})
}

// EXE-S1, EXE-G1 (D18): after one SIGINT or SIGTERM, a drain that would
// take longer is interrupted exactly G later, with the grace cause.
func TestLoop_GraceExpiry(t *testing.T) {
	eachSignal(t, func(t *testing.T, s shutdownSignal) {
		r := startSigLoop(t, loopOptions{grace: 2 * I, drain: 10 * I})
		r.write("a", "b")
		r.at(fracI(1.5)) // both admitted at I
		r.sig <- s.sig
		r.at(5 * I)
		res, stderr := r.finish()

		r.assertOneClose(fracI(1.5), fracI(3.5))
		assertStderrLines(t, stderr, nil, "delivered=2", "not_submitted=0", "shutdown="+s.name, `drain=interrupted cause="grace period expired"`)
		assertExit(t, res, s.exit)
	})
}

// EXE-C3, EXE-G1 (D23 C4): with --grace-period 0 the first signal
// interrupts the drain at once.
func TestLoop_GraceZero(t *testing.T) {
	eachSignal(t, func(t *testing.T, s shutdownSignal) {
		r := startSigLoop(t, loopOptions{grace: 0, drain: 10 * I})
		r.write("a")
		r.at(fracI(1.5))
		r.sig <- s.sig
		r.at(3 * I)
		res, stderr := r.finish()

		r.assertOneClose(fracI(1.5), fracI(1.5))
		assertStderrLines(t, stderr, nil, "delivered=1", "shutdown="+s.name, `drain=interrupted cause="grace period expired"`)
		assertExit(t, res, s.exit)
	})
}

// EXE-S4, EXE-G1 (D18): a signal during the drain after EOF bounds what is
// left of that same drain by G, with no second Close; a second signal then
// interrupts it at once.
func TestLoop_SignalDuringEOFDrain(t *testing.T) {
	t.Run("one signal: grace from the signal", func(t *testing.T) {
		eachSignal(t, func(t *testing.T, s shutdownSignal) {
			r := startSigLoop(t, loopOptions{grace: 2 * I, drain: 10 * I})
			r.write("a", "b")
			r.pw.Close() // EOF: the natural drain starts after the tick at I
			r.at(2 * I)
			r.sig <- s.sig
			r.at(6 * I)
			res, stderr := r.finish()

			r.assertOneClose(I, 4*I)
			assertStderrLines(t, stderr, nil, "delivered=2", "shutdown="+s.name, `drain=interrupted cause="grace period expired"`)
			assertExit(t, res, s.exit)
		})
	})
	t.Run("a second signal interrupts at once", func(t *testing.T) {
		eachSignal(t, func(t *testing.T, s shutdownSignal) {
			r := startSigLoop(t, loopOptions{grace: 5 * I, drain: 10 * I})
			r.write("a")
			r.pw.Close()
			r.at(2 * I)
			r.sig <- s.sig
			r.at(fracI(2.5))
			r.sig <- s.sig
			r.at(4 * I)
			res, stderr := r.finish()

			r.assertOneClose(I, fracI(2.5))
			assertStderrLines(t, stderr, nil, "delivered=1", "shutdown="+s.name, `drain=interrupted cause="second signal"`)
			assertExit(t, res, s.exit)
		})
	})
}

// EXE-S5, EXE-G1 (D18 point 5): a client-closed refusal counts the line as
// not submitted; it is never retried, and the tick goes on.
func TestLoop_DefensiveClientClosed(t *testing.T) {
	eachSignal(t, func(t *testing.T, s shutdownSignal) {
		closed := perMessage(map[string][]step{"b": {{err: notifier.ErrClosed}}})
		r := startSigLoop(t, loopOptions{grace: I, script: closed})
		r.write("a", "b", "c")
		r.at(fracI(2.5)) // a second tick at 2I has nothing to retry
		r.sig <- s.sig
		r.at(4 * I)
		res, stderr := r.finish()

		assertCalls(t, r.fake.Calls(), []call{{I, "a", nil}, {I, "b", notifier.ErrClosed}, {I, "c", nil}})
		assertStderrLines(t, stderr, nil, "delivered=2", "not_submitted=1", "shutdown="+s.name, "drain=completed")
		assertExit(t, res, s.exit)
	})
}

// EXE-E5, EXE-G1 (D17, D18): a signal after EOF switches to the grace-bounded
// shutdown: lines still pending are not submitted, and a drain already
// running gets G.
func TestLoop_SignalAfterEOF(t *testing.T) {
	t.Run("lines pending", func(t *testing.T) {
		eachSignal(t, func(t *testing.T, s shutdownSignal) {
			r := startSigLoop(t, loopOptions{grace: I, script: perTick(1), drain: I / 2})
			r.write("a", "b", "c")
			r.pw.Close() // EOF with three lines; one is admitted per tick
			r.at(fracI(1.5))
			r.sig <- s.sig
			r.at(4 * I)
			res, stderr := r.finish()

			assertCalls(t, r.fake.Calls(), []call{{I, "a", nil}, {I, "b", notifier.ErrQueueFull}})
			r.assertOneClose(fracI(1.5), 2*I) // the drain completes within G
			assertStderrLines(t, stderr, []string{"notify: shutdown signal: 2 pending line(s) not submitted"},
				"delivered=1", "not_submitted=2", "shutdown="+s.name, "drain=completed")
			assertExit(t, res, s.exit)
		})
	})
	t.Run("drain running", func(t *testing.T) {
		eachSignal(t, func(t *testing.T, s shutdownSignal) {
			r := startSigLoop(t, loopOptions{grace: I, drain: 10 * I})
			r.write("a")
			r.pw.Close()
			r.at(fracI(1.5)) // the natural drain began at I
			r.sig <- s.sig
			r.at(4 * I)
			res, stderr := r.finish()

			r.assertOneClose(I, fracI(2.5))
			assertStderrLines(t, stderr, nil, "delivered=1", "not_submitted=0", "shutdown="+s.name, `drain=interrupted cause="grace period expired"`)
			assertExit(t, res, s.exit)
		})
	})
}

// EXE-S2, EXE-G2, EXE-G3 (D18, D24): with a long grace period, a second
// signal of either kind interrupts the drain at once, well before G. A third
// of either kind arrives while the interrupted Close is still returning and
// changes nothing: the cause stays "second signal" and the first signal
// still decides the status.
func TestLoop_SecondSignalEscalates(t *testing.T) {
	for _, first := range shutdownSignals {
		for _, second := range shutdownSignals {
			for _, third := range shutdownSignals {
				t.Run(first.name+"-"+second.name+"-"+third.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						r := startSigLoop(t, loopOptions{grace: 10 * I, script: perTick(1), drain: 100 * I, windDown: I})
						r.write("a", "b")
						r.at(fracI(1.5)) // a admitted at I; b pending
						r.sig <- first.sig
						r.at(fracI(2.5))
						r.sig <- second.sig // Close's context is cancelled now; Close returns at 3.5I
						r.at(3 * I)
						r.sig <- third.sig
						r.at(5 * I)
						res, stderr := r.finish()

						r.assertOneClose(fracI(1.5), fracI(3.5)) // well before the grace period's end at 11.5I
						assertStderrLines(t, stderr, []string{"notify: shutdown signal: 1 pending line(s) not submitted"},
							"delivered=1", "not_submitted=1", "shutdown="+first.name, `drain=interrupted cause="second signal"`)
						assertExit(t, res, first.exit)
					})
				})
			}
		}
	}
}
