package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// shutdownSignal is a signal that shuts down gracefully (D24), with its exit
// status and its name in the summary.
type shutdownSignal struct {
	sig  syscall.Signal
	exit int
	name string
}

// shutdownSignals are both.
var shutdownSignals = []shutdownSignal{{syscall.SIGINT, 130, "SIGINT"}, {syscall.SIGTERM, 143, "SIGTERM"}}

// otherSignal returns the shutdown signal that s is not.
func otherSignal(s shutdownSignal) shutdownSignal {
	for _, o := range shutdownSignals {
		if o.sig != s.sig {
			return o
		}
	}
	panic("only one shutdown signal")
}

// startPiped starts notify against url with an open stdin pipe, the test
// interval and extra args, and waits for it to enter the run phase: a
// signal sent after that reaches the handler, not Go's default action.
func startPiped(t *testing.T, url string, extra ...string) *child {
	t.Helper()
	c := startChild(t, append([]string{"--url", url, "-i", testInterval}, extra...), fromPipe())
	c.awaitHook("READY", exitTimeout)
	return c
}

// signal sends sig to the child.
func (c *child) signal(sig os.Signal) {
	c.t.Helper()
	if err := c.cmd.Process.Signal(sig); err != nil {
		c.t.Fatal(err)
	}
}

// EXE-S1, EXE-G1 (D18, D24): after one SIGINT or SIGTERM, a drain that would
// not finish is interrupted at about G, and the exit status is 130 or 143.
func TestSubprocess_GracePeriod(t *testing.T) {
	const grace = 500 * time.Millisecond
	for _, s := range shutdownSignals {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			recv := hangingReceiver(t)
			c := startPiped(t, recv.URL, "--grace-period", grace.String())
			fmt.Fprint(c.stdin, "one\ntwo\n")
			c.awaitHook("COMMITTED 2", exitTimeout)
			awaitReceived(t, recv, 1, exitTimeout) // in flight, never answered
			sent := time.Now()
			c.signal(s.sig)
			code := exitStatus(t, c)
			took := time.Since(sent)
			if code != s.exit {
				t.Errorf("exit %d, want %d\nstderr:\n%s", code, s.exit, c.stderr.String())
			}
			if took < grace || took >= grace+3*time.Second {
				t.Errorf("exited %v after the signal, want about G = %v", took, grace)
			}
			if sum := c.summary(); !strings.HasSuffix(sum, " shutdown="+s.name+` drain=interrupted cause="grace period expired"`) {
				t.Errorf("summary %q, want shutdown=%s and the drain interrupted by the grace period", sum, s.name)
			}
		})
	}
}

// EXE-S3, EXE-G1 (D18): with a healthy receiver and enough grace, one SIGINT
// or SIGTERM lets every admitted message be delivered; the drain completes.
func TestSubprocess_SignalHealthyReceiver(t *testing.T) {
	for _, s := range shutdownSignals {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			recv := newCollector(t)
			c := startPiped(t, recv.URL, "--grace-period", "5s")
			lines := sortedLines("line", 5)
			fmt.Fprint(c.stdin, strings.Join(lines, "\n")+"\n")
			c.awaitHook("COMMITTED 5", exitTimeout)
			awaitReceived(t, recv, 5, exitTimeout) // all admitted at the first tick
			c.signal(s.sig)
			if code := exitStatus(t, c); code != s.exit {
				t.Errorf("exit %d, want %d\nstderr:\n%s", code, s.exit, c.stderr.String())
			}
			if got := recv.Bodies(); !slices.Equal(got, lines) {
				t.Errorf("receiver got %q, want every admitted line once", got)
			}
			sum := c.summary()
			if counter(sum, "delivered") != 5 || !strings.HasSuffix(sum, " shutdown="+s.name+" drain=completed") {
				t.Errorf("summary %q, want delivered=5, shutdown=%s and drain=completed", sum, s.name)
			}
		})
	}
}

// EXE-L4 (D21, D24): an invalid UTF-8 line is counted and reported; with a
// SIGINT afterwards, the signal decides the exit status: 130, not 1.
func TestSubprocess_InvalidEncodingThenSIGINT(t *testing.T) {
	recv := newStatusCollector(t, http.StatusOK)
	c := startPiped(t, recv.URL)
	fmt.Fprint(c.stdin, "ok\nbad\xff\n")
	awaitReceived(t, recv, 1, exitTimeout) // the tick after both lines were read
	c.signal(syscall.SIGINT)
	if code := exitStatus(t, c); code != 130 {
		t.Errorf("exit %d, want 130\nstderr:\n%s", code, c.stderr.String())
	}
	if !strings.Contains(c.stderr.String(), `notify: invalid UTF-8 at byte 3; excerpt "bad\xff"`) {
		t.Errorf("stderr has no invalid-encoding line:\n%s", c.stderr.String())
	}
	if sum := c.summary(); counter(sum, "invalid_encoding") != 1 || counter(sum, "delivered") != 1 || !strings.Contains(sum, " shutdown=SIGINT ") {
		t.Errorf("summary %q, want invalid_encoding=1, delivered=1 and shutdown=SIGINT", sum)
	}
}

// signalIfRunning sends sig to the child unless it has already exited.
func (c *child) signalIfRunning(sig os.Signal) {
	c.t.Helper()
	if err := c.cmd.Process.Signal(sig); err != nil && !errors.Is(err, os.ErrProcessDone) {
		c.t.Fatal(err)
	}
}

// exited reports whether the child has exited.
func (c *child) exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// awaitStderr waits until the child's stderr contains want.
func (c *child) awaitStderr(want string, timeout time.Duration) {
	c.t.Helper()
	for deadline := time.Now().Add(timeout); ; time.Sleep(10 * time.Millisecond) {
		exited := c.exited()
		switch {
		case strings.Contains(c.stderr.String(), want):
			return
		case exited:
			c.t.Fatalf("child exited without writing %q\nstderr:\n%s", want, c.stderr.String())
		case time.Now().After(deadline):
			c.t.Fatalf("child did not write %q within %v\nstderr:\n%s", want, timeout, c.stderr.String())
		}
	}
}

// withEnv adds environment variables to the child's environment.
func withEnv(kv ...string) childOption {
	return func(c *child) { c.cmd.Env = append(c.cmd.Env, kv...) }
}

// startStuckDrain starts notify against a receiver that never answers, with
// one connection, a queue of one (Q + C = 2), a request timeout of a minute
// and grace period grace, and returns with two lines admitted (one in
// flight, one queued) and a third pending. Without a signal the drain would
// take minutes.
//
// The first two lines are written at once, long before the first tick at
// 300 ms, which submits both. The third is written only once the first has
// reached the receiver, so after that tick began; the loop commits no line
// during a tick, so COMMITTED 3 means the tick is over and the third line
// pending.
func startStuckDrain(t *testing.T, grace string) *child {
	t.Helper()
	recv := hangingReceiver(t)
	c := startPiped(t, recv.URL, "-i", "300ms", "--concurrency", "1", "--queue-capacity", "1", "--timeout", "1m", "--grace-period", grace)
	fmt.Fprint(c.stdin, "one\ntwo\n")
	awaitReceived(t, recv, 1, exitTimeout)
	fmt.Fprint(c.stdin, "three\n")
	c.awaitHook("COMMITTED 3", exitTimeout)
	return c
}

// firstSignalHandled sends sig and waits until the child has handled it: the
// pending line is reported as not submitted. A later signal is then a second
// one, whatever order the kernel would deliver two pending signals in.
func (c *child) firstSignalHandled(sig syscall.Signal) {
	c.t.Helper()
	c.signal(sig)
	c.awaitStderr("notify: shutdown signal: 1 pending line(s) not submitted", exitTimeout)
}

// stuckDrainSummary is the summary of a stuck drain that first stopped and
// cause interrupted: the line in flight failed, the queued one was not
// attempted, the pending one not submitted.
func stuckDrainSummary(first shutdownSignal, cause string) string {
	return "notify: summary: delivered=0 failed_status=0 failed_transport=1 not_attempted=1 too_large=0 invalid_encoding=0 " +
		"not_submitted=1 read_errors=0 details_suppressed=0 shutdown=" + first.name + ` drain=interrupted cause="` + cause + `"`
}

// assertSummary fails unless the child's summary is want.
func assertSummary(t *testing.T, c *child, want string) {
	t.Helper()
	if got := c.summary(); got != want {
		t.Errorf("summary\n got %s\nwant %s\nstderr:\n%s", got, want, c.stderr.String())
	}
}

// EXE-S2, EXE-G2 (D18, D24): with a long grace period and a receiver that
// never answers, each of SIGINT→SIGTERM, SIGTERM→SIGINT, SIGINT→SIGINT and
// SIGTERM→SIGTERM interrupts the drain right after the second signal. A
// third signal of either kind, sent right after the second, changes nothing.
func TestSubprocess_MixedEscalation(t *testing.T) {
	const grace = time.Minute
	for _, first := range shutdownSignals {
		for _, second := range shutdownSignals {
			for _, third := range []*shutdownSignal{nil, &shutdownSignals[0], &shutdownSignals[1]} {
				name := first.name + "-" + second.name
				if third != nil {
					name += "-" + third.name
				}
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					c := startStuckDrain(t, grace.String())
					c.firstSignalHandled(first.sig)
					time.Sleep(300 * time.Millisecond)
					if c.exited() {
						t.Fatalf("child exited after the first signal alone, before G = %v\nstderr:\n%s", grace, c.stderr.String())
					}
					sent := time.Now()
					c.signal(second.sig)
					if third != nil {
						c.signalIfRunning(third.sig)
					}
					code := exitStatus(t, c)
					if took := time.Since(sent); took >= 3*time.Second {
						t.Errorf("exited %v after the second signal, want right after it", took)
					}
					if code != first.exit {
						t.Errorf("exit %d, want %d (the first signal's)", code, first.exit)
					}
					assertSummary(t, c, stuckDrainSummary(first, "second signal"))
				})
			}
		}
	}
}

// EXE-G3 (D24): the first signal decides the status: SIGINT then SIGTERM
// exits 130, SIGTERM then SIGINT exits 143, and the summary names the first.
func TestSubprocess_FirstSignalDecidesStatus(t *testing.T) {
	for _, first := range shutdownSignals {
		second := otherSignal(first)
		t.Run(first.name+"-"+second.name, func(t *testing.T) {
			t.Parallel()
			c := startStuckDrain(t, "1m")
			c.firstSignalHandled(first.sig)
			c.signal(second.sig)
			if code := exitStatus(t, c); code != first.exit {
				t.Errorf("exit %d, want %d\nstderr:\n%s", code, first.exit, c.stderr.String())
			}
			if sum := c.summary(); !strings.Contains(sum, " shutdown="+first.name+" ") {
				t.Errorf("summary %q, want shutdown=%s", sum, first.name)
			}
		})
	}
}

// EXE-X4 (D20, D24): one SIGINT gives 130 and one SIGTERM 143 whatever else
// happened: (a) everything admitted delivered during the drain; (b) delivery
// failures during the drain; (c) not-attempted messages after the grace
// period interrupted the drain; (d) after escalation by a second signal.
// The failures still appear in the summary.
func TestSubprocess_SignalExitPrecedence(t *testing.T) {
	// inFlight starts notify against a receiver that answers each
	// notification with status after 300 ms, and returns once two are in
	// flight.
	inFlight := func(t *testing.T, status int) *child {
		recv := newReceiver(t, func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(300 * time.Millisecond)
			w.WriteHeader(status)
		})
		c := startPiped(t, recv.URL, "--concurrency", "2", "--grace-period", "5s")
		fmt.Fprint(c.stdin, "one\ntwo\n")
		c.awaitHook("COMMITTED 2", exitTimeout)
		awaitReceived(t, recv, 2, exitTimeout)
		return c
	}
	// completed is the summary of a drain that completed after one signal,
	// with the given counters.
	completed := func(s shutdownSignal, counters string) string {
		return "notify: summary: " + counters + " too_large=0 invalid_encoding=0 not_submitted=0 read_errors=0 " +
			"details_suppressed=0 shutdown=" + s.name + " drain=completed"
	}
	for _, s := range shutdownSignals {
		for _, sc := range []struct {
			name string
			run  func(t *testing.T) *child // sends the signal(s)
			want string
		}{
			{"a all delivered", func(t *testing.T) *child {
				c := inFlight(t, http.StatusOK)
				c.signal(s.sig)
				return c
			}, completed(s, "delivered=2 failed_status=0 failed_transport=0 not_attempted=0")},
			{"b delivery failures", func(t *testing.T) *child {
				c := inFlight(t, http.StatusInternalServerError)
				c.signal(s.sig)
				return c
			}, completed(s, "delivered=0 failed_status=2 failed_transport=0 not_attempted=0")},
			{"c not attempted after grace expiry", func(t *testing.T) *child {
				c := startStuckDrain(t, "300ms")
				c.signal(s.sig)
				return c
			}, stuckDrainSummary(s, "grace period expired")},
			{"d after escalation", func(t *testing.T) *child {
				c := startStuckDrain(t, "1m")
				c.firstSignalHandled(s.sig)
				c.signal(s.sig)
				return c
			}, stuckDrainSummary(s, "second signal")},
		} {
			t.Run(s.name+"/"+sc.name, func(t *testing.T) {
				t.Parallel()
				c := sc.run(t)
				if code := exitStatus(t, c); code != s.exit {
					t.Errorf("exit %d, want %d\nstderr:\n%s", code, s.exit, c.stderr.String())
				}
				assertSummary(t, c, sc.want)
			})
		}
	}
}

// EXE-S6 (D28): with a stdin pipe whose writer stays open and silent, after
// k complete lines and a partial one without LF, and an interval so long
// that no tick happens, one SIGINT or SIGTERM still ends the process with
// 130 or 143: the reader, blocked in Read, is never waited for. Exactly the
// k lines are not submitted, the partial line is not counted, and no
// notification is sent.
func TestSubprocess_IdlePipeDoesNotBlockShutdown(t *testing.T) {
	const k = 3
	for _, s := range shutdownSignals {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()
			recv := newCollector(t)
			c := startPiped(t, recv.URL, "-i", "1h", "--grace-period", "1m")
			// One write of under PIPE_BUF bytes, so one Read takes it all:
			// the partial line has been read before "one" is committed.
			fmt.Fprint(c.stdin, "one\ntwo\nthree\npartial")
			c.awaitHook(fmt.Sprintf("COMMITTED %d", k), exitTimeout)
			c.signal(s.sig)
			if code := exitStatus(t, c); code != s.exit {
				t.Errorf("exit %d, want %d\nstderr:\n%s", code, s.exit, c.stderr.String())
			}
			want := fmt.Sprintf("notify: summary: delivered=0 failed_status=0 failed_transport=0 not_attempted=0 too_large=0 invalid_encoding=0 "+
				"not_submitted=%d read_errors=0 details_suppressed=0 shutdown=%s drain=completed", k, s.name)
			assertSummary(t, c, want)
			if n := recv.Received(); n != 0 {
				t.Errorf("receiver got %d notifications, want none", n)
			}
		})
	}
}

// EXE-G5 (D24 as amended, AD10 DR7): only SIGINT and SIGTERM shut down.
// SIGQUIT keeps Go's default (a goroutine dump and exit 2), SIGHUP still
// terminates the process, and SIGPIPE, registered only so broken-pipe writes
// return EPIPE, neither starts a shutdown nor changes the exit status. Each
// signal arrives in the run phase. SIGPIPE is tested both sent by kill and
// raised by a write to a broken stderr: on macOS a SIGPIPE sent by kill never
// reaches the program's signal channels, one raised by a write does.
func TestSubprocess_OtherSignalsUntouched(t *testing.T) {
	// start runs notify in the run phase, with the runtime's default
	// traceback setting, and returns once a line has been committed.
	start := func(t *testing.T, recv *collector) *child {
		c := startChild(t, []string{"--url", recv.URL, "-i", testInterval}, fromPipe(), withEnv("GOTRACEBACK=single"))
		c.awaitHook("READY", exitTimeout)
		fmt.Fprint(c.stdin, "before\n")
		c.awaitHook("COMMITTED 1", exitTimeout)
		return c
	}
	t.Run("SIGQUIT", func(t *testing.T) {
		t.Parallel()
		c := start(t, newCollector(t))
		c.signal(syscall.SIGQUIT)
		code := c.wait(exitTimeout)
		if !c.state.Exited() || code != 2 {
			t.Errorf("child ended with %v, want exit status 2", c.state)
		}
		if out := c.stderr.String(); !strings.Contains(out, "SIGQUIT: quit") || !strings.Contains(out, "\ngoroutine ") {
			t.Errorf("stderr has no goroutine dump:\n%s", out)
		}
		if sum := c.summary(); sum != "" {
			t.Errorf("summary %q, want none: SIGQUIT must not shut down gracefully", sum)
		}
	})
	t.Run("SIGHUP", func(t *testing.T) {
		t.Parallel()
		c := start(t, newCollector(t))
		c.signal(syscall.SIGHUP)
		c.wait(exitTimeout)
		if ws, ok := c.state.Sys().(syscall.WaitStatus); !ok || !ws.Signaled() || ws.Signal() != syscall.SIGHUP {
			t.Errorf("child ended with %v, want it terminated by SIGHUP", c.state)
		}
		if sum := c.summary(); sum != "" {
			t.Errorf("summary %q, want none: SIGHUP must not shut down gracefully", sum)
		}
	})
	t.Run("SIGPIPE sent", func(t *testing.T) {
		t.Parallel()
		recv := newCollector(t)
		c := start(t, recv)
		c.signal(syscall.SIGPIPE)
		time.Sleep(200 * time.Millisecond)
		if c.exited() {
			t.Fatalf("child ended with %v after SIGPIPE\nstderr:\n%s", c.state, c.stderr.String())
		}
		fmt.Fprint(c.stdin, "after\n") // still read and delivered
		awaitReceived(t, recv, 2, exitTimeout)
		c.stdin.Close()
		if code := exitStatus(t, c); code != 0 {
			t.Errorf("exit %d, want 0\nstderr:\n%s", code, c.stderr.String())
		}
		if sum := c.summary(); counter(sum, "delivered") != 2 || !strings.HasSuffix(sum, " shutdown=none drain=completed") {
			t.Errorf("summary %q, want delivered=2, shutdown=none and drain=completed", sum)
		}
	})
	t.Run("SIGPIPE from a broken stderr", func(t *testing.T) {
		t.Parallel()
		recv := newStatusCollector(t, http.StatusInternalServerError)
		c := startChild(t, []string{"--url", recv.URL, "-i", testInterval}, fromPipe(), withStderr(brokenStderr(t)))
		c.awaitHook("READY", exitTimeout)
		fmt.Fprint(c.stdin, "first\n")
		awaitReceived(t, recv, 1, exitTimeout)
		// Its failure detail is written within microseconds of the response:
		// EPIPE and SIGPIPE. If the wait were too short, the test would only
		// prove less, never fail wrongly.
		time.Sleep(200 * time.Millisecond)
		fmt.Fprint(c.stdin, "second\n") // still read and sent
		c.awaitHook("COMMITTED 2", exitTimeout)
		awaitReceived(t, recv, 2, exitTimeout)
		c.stdin.Close()
		if code := exitStatus(t, c); code != 1 {
			t.Errorf("exit %d, want 1, as with a working stderr", code)
		}
	})
}
