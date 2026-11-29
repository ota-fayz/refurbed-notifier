package main

import (
	"net/http"
	"strings"
	"testing"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// hangingReceiver answers no request: each one waits until the client gives
// up on it, or the test ends. It records the messages.
func hangingReceiver(t *testing.T) *collector {
	t.Helper()
	release := make(chan struct{})
	c := newReceiver(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	t.Cleanup(func() { close(release) }) // runs before the server closes
	return c
}

// EXE-X2 (D20, D21): each kind of failure on its own gives exit 1: a non-2xx
// response, a request timeout (the library's default 5 s), a line too
// large, a line of invalid UTF-8, and a stdin read error (stdin is a
// directory, so the real read fails with EISDIR). The summary counts that
// one failure; every other line is delivered.
func TestSubprocess_Exit1Cases(t *testing.T) {
	tooLong := strings.Repeat("x", notifier.DefaultMaxMessageSize+1)
	for _, c := range []struct {
		name      string
		recv      func(*testing.T) *collector
		input     func(*testing.T) childInput
		counter   string // the summary counter of the failure, which must be 1
		delivered int
		detail    string // the start of its detail line on stderr
	}{
		{"non-2xx", func(t *testing.T) *collector { return newStatusCollector(t, http.StatusServiceUnavailable) },
			fileInput("one\n"), "failed_status", 0, `notify: delivery failed: status 503 Service Unavailable; message (len=3) "one"`},
		{"timeout", hangingReceiver, fileInput("one\n"), "failed_transport", 0, "notify: delivery failed: no valid response: "},
		{"too large", newCollector, fileInput("ok\n" + tooLong + "\nalso-ok\n"), "too_large", 2,
			`notify: line too large: 65537 bytes exceeds max 65536; excerpt "` + tooLong[:64] + `"...`},
		{"invalid UTF-8", newCollector, fileInput("ok\nbad\xff\nalso-ok\n"), "invalid_encoding", 2, `notify: invalid UTF-8 at byte 3; excerpt "bad\xff"`},
		{"read error", newCollector, func(t *testing.T) childInput { return fromFile(t.TempDir()) }, "read_errors", 0,
			"notify: stdin read error: read /dev/stdin: is a directory"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			recv := c.recv(t)
			child := startChild(t, []string{"--url", recv.URL, "-i", testInterval}, c.input(t))
			if code := exitStatus(t, child); code != 1 {
				t.Errorf("exit %d, want 1\nstderr:\n%s", code, child.stderr.String())
			}
			if !strings.Contains("\n"+child.stderr.String(), "\n"+c.detail) {
				t.Errorf("stderr has no line starting %q:\n%s", c.detail, child.stderr.String())
			}
			s := child.summary()
			if got := counter(s, c.counter); got != 1 {
				t.Errorf("summary %q: %s=%d, want 1", s, c.counter, got)
			}
			if got := counter(s, "delivered"); got != c.delivered {
				t.Errorf("summary %q: delivered=%d, want %d", s, got, c.delivered)
			}
			if failures := failureCounters(s); failures != 1 {
				t.Errorf("summary %q: %d failures in all, want only the one", s, failures)
			}
		})
	}
}

// fileInput returns an input that is a file holding content.
func fileInput(content string) func(*testing.T) childInput {
	return func(t *testing.T) childInput { return fromFile(writeInput(t, content)) }
}

// failureCounters is the sum of the summary's failure counters.
func failureCounters(summary string) int {
	n := 0
	for _, name := range []string{"failed_status", "failed_transport", "not_attempted", "too_large", "invalid_encoding", "not_submitted", "read_errors"} {
		n += counter(summary, name)
	}
	return n
}
