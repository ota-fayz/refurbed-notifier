package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// brokenStderr returns the write end of a pipe whose read end is closed:
// every write to it fails with EPIPE (and raises SIGPIPE).
func brokenStderr(t *testing.T) *os.File {
	t.Helper()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	pr.Close()
	return pw
}

// unreadStderr returns the write end of a pipe nobody reads yet, and read,
// which starts reading it. read returns a function that waits until the
// child's end is closed (it has exited) and returns everything it wrote;
// cmd.Wait doesn't wait for a copy from an *os.File stderr.
func unreadStderr(t *testing.T) (stderr *os.File, read func() (output func() string)) {
	t.Helper()
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pr.Close() })
	return pw, func() func() string {
		var b strings.Builder
		copied := make(chan struct{})
		go func() {
			io.Copy(&b, pr)
			close(copied)
		}()
		return func() string {
			select {
			case <-copied:
				return b.String()
			case <-time.After(exitTimeout):
				t.Fatalf("stderr not closed within %v", exitTimeout)
				return ""
			}
		}
	}
}

// startLines starts notify against recv with n distinct lines from a file.
func startLines(t *testing.T, recv *collector, n int, opts ...childOption) *child {
	t.Helper()
	input := strings.Join(sortedLines("line", n), "\n") + "\n"
	return startChild(t, []string{"--url", recv.URL, "-i", testInterval}, fromFile(writeInput(t, input)), opts...)
}

// awaitReceived waits until recv has received n requests.
func awaitReceived(t *testing.T, recv *collector, n int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for recv.Received() < n {
		if time.Now().After(deadline) {
			t.Fatalf("receiver got %d requests within %v, want %d", recv.Received(), timeout, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// summaryIn returns the summary line in stderr output, or "".
func summaryIn(stderr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(line, "notify: summary: ") {
			return line
		}
	}
	return ""
}

// counter returns the value of name=N in a summary line, or -1.
func counter(summary, name string) int {
	m := regexp.MustCompile(` ` + name + `=(\d+)`).FindStringSubmatch(summary)
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// exitStatus fails unless the child exited by itself (not by a signal such
// as SIGPIPE) and returns its status.
func exitStatus(t *testing.T, c *child) int {
	t.Helper()
	code := c.wait(exitTimeout)
	if !c.state.Exited() {
		t.Fatalf("child ended by %v, want it to exit by itself", c.state)
	}
	return code
}

// failingLines is many lines, so the details overflow a pipe buffer and
// the D = 2048 queue together.
const failingLines = 5000

// EXE-R1 (D19): with stderr connected to a pipe nobody reads and a receiver
// that fails every request, every one of M lines still reaches the
// receiver: the handler never waits on output. Once stderr is read, the
// run finishes with exit 1 and the summary counts every failure, with the
// details that could not be queued suppressed.
func TestSubprocess_UnreadStderr(t *testing.T) {
	recv := newStatusCollector(t, http.StatusInternalServerError)
	stderr, read := unreadStderr(t)
	c := startLines(t, recv, failingLines, withStderr(stderr))
	awaitReceived(t, recv, failingLines, 30*time.Second) // while stderr is unread
	if got := recv.Bodies(); !slices.Equal(got, sortedLines("line", failingLines)) {
		t.Errorf("receiver got %d messages, want each of %d lines once", len(got), failingLines)
	}
	output := read()
	if code := exitStatus(t, c); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	s := summaryIn(output())
	if counter(s, "failed_status") != failingLines || counter(s, "delivered") != 0 || counter(s, "details_suppressed") <= 0 {
		t.Errorf("summary %q, want failed_status=%d, delivered=0 and some details suppressed", s, failingLines)
	}
}

// EXE-R5 (D19, D23): stdout stays empty and the summary is the last line on
// stderr, in a run where every notification succeeds and in one where every
// one fails.
func TestSubprocess_StdoutEmptySummaryOnStderr(t *testing.T) {
	const n = 20
	for _, tc := range []struct {
		name    string
		status  int
		exit    int
		details int
		summary string
	}{
		{"all succeed", http.StatusOK, 0, 0, fmt.Sprintf("notify: summary: delivered=%d failed_status=0 ", n)},
		{"all fail", http.StatusServiceUnavailable, 1, n, fmt.Sprintf("notify: summary: delivered=0 failed_status=%d ", n)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recv := newStatusCollector(t, tc.status)
			c := startLines(t, recv, n)
			if code := exitStatus(t, c); code != tc.exit {
				t.Errorf("exit %d, want %d", code, tc.exit)
			}
			if out := c.stdout.String(); out != "" {
				t.Errorf("stdout %q, want it empty", out)
			}
			lines := strings.Split(strings.TrimSuffix(c.stderr.String(), "\n"), "\n")
			if len(lines) != tc.details+1 || !strings.HasPrefix(lines[len(lines)-1], tc.summary) {
				t.Fatalf("stderr has %d lines, want %d details then a summary starting %q:\n%s", len(lines), tc.details, tc.summary, c.stderr.String())
			}
			for _, d := range lines[:tc.details] {
				if !strings.HasPrefix(d, "notify: delivery failed: status 503 Service Unavailable; message (len=8) \"line-") {
					t.Errorf("detail %q, want a status-503 detail", d)
				}
			}
		})
	}
}

// EXE-R6 (D19): with stderr a pipe whose read end is closed (EPIPE), the
// process is not killed, every line reaches the receiver, and the exit
// status is the one a working stderr gives.
func TestSubprocess_ClosedStderr(t *testing.T) {
	const n = 50
	for _, tc := range []struct {
		name   string
		status int
		exit   int
	}{
		{"all succeed (summary only)", http.StatusOK, 0},
		{"all fail (details and summary)", http.StatusInternalServerError, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recv := newStatusCollector(t, tc.status)
			c := startLines(t, recv, n, withStderr(brokenStderr(t)))
			if code := exitStatus(t, c); code != tc.exit {
				t.Errorf("exit %d, want %d", code, tc.exit)
			}
			if got := recv.Bodies(); !slices.Equal(got, sortedLines("line", n)) {
				t.Errorf("receiver got %d messages, want each of %d lines once", len(got), n)
			}
		})
	}
}

// EXE-X5 (D20): the same scenario gives the same exit status with a working
// stderr, a closed one (EPIPE), and one left unread until every request has
// arrived, so that details are suppressed.
func TestSubprocess_DiagnosticsDoNotChangeStatus(t *testing.T) {
	for _, sc := range []struct {
		name   string
		status int
		lines  int
		exit   int
	}{
		{"all succeed", http.StatusOK, 20, 0},
		{"all fail", http.StatusInternalServerError, failingLines, 1},
	} {
		t.Run(sc.name, func(t *testing.T) {
			start := func(opts ...childOption) (*collector, *child) {
				recv := newStatusCollector(t, sc.status)
				return recv, startLines(t, recv, sc.lines, opts...)
			}

			_, working := start()
			if code := exitStatus(t, working); code != sc.exit {
				t.Errorf("working stderr: exit %d, want %d", code, sc.exit)
			}

			_, closed := start(withStderr(brokenStderr(t)))
			if code := exitStatus(t, closed); code != sc.exit {
				t.Errorf("closed stderr: exit %d, want %d", code, sc.exit)
			}

			stderr, read := unreadStderr(t)
			recv, unread := start(withStderr(stderr))
			awaitReceived(t, recv, sc.lines, 30*time.Second)
			output := read()
			if code := exitStatus(t, unread); code != sc.exit {
				t.Errorf("unread stderr: exit %d, want %d", code, sc.exit)
			}
			if s := summaryIn(output()); sc.exit == 1 && counter(s, "details_suppressed") <= 0 {
				t.Errorf("unread stderr: summary %q, want some details suppressed", s)
			}
		})
	}
}
