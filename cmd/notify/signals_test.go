package main

import (
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// shutdownSignals are the two signals that shut down gracefully (D24), with
// their exit statuses and summary names.
var shutdownSignals = []struct {
	sig  syscall.Signal
	exit int
	name string
}{{syscall.SIGINT, 130, "SIGINT"}, {syscall.SIGTERM, 143, "SIGTERM"}}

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
