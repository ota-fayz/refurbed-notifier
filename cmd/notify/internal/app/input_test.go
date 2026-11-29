package app

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"

	notifier "github.com/ota-fayz/refurbed-notifier"
	"github.com/ota-fayz/refurbed-notifier/cmd/notify/internal/report"
)

// reported is a finished run with the real Reporter writing to a buffer.
type reported struct {
	res    Result
	fake   *fakeNotifier
	stderr []string // the lines the Reporter wrote, summary last
}

// runReported runs the loop on in until it returns, with lines of at most
// maxLine bytes and the real Reporter, then finalises the Reporter as run
// does. Call it inside a bubble.
func runReported(t *testing.T, in io.Reader, maxLine int, s script) reported {
	t.Helper()
	var out bytes.Buffer
	rep := report.New(&out)
	rep.Start()
	fake := newFakeNotifier(s)
	res := Run(Deps{Notifier: fake, Diagnostics: rep, Input: in, Interval: I, MaxLine: maxLine})
	rep.Finalize(res.Snapshot)
	return reported{res, fake, strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")}
}

// assertStderr fails unless the details are exactly want and the summary
// contains every field in fields.
func (r reported) assertStderr(t *testing.T, want []string, fields ...string) {
	t.Helper()
	assertStderrLines(t, r.stderr, want, fields...)
}

// assertStderrLines fails unless the detail lines of stderr are exactly want
// and its summary, the last line, contains every field in fields.
func assertStderrLines(t *testing.T, stderr, want []string, fields ...string) {
	t.Helper()
	details, summary := stderr[:len(stderr)-1], stderr[len(stderr)-1]
	if strings.Join(details, "\n") != strings.Join(want, "\n") {
		t.Errorf("details:\n got %q\nwant %q", details, want)
	}
	for _, f := range fields {
		if !strings.Contains(" "+summary+" ", " "+f+" ") {
			t.Errorf("summary %q, want %s", summary, f)
		}
	}
}

// EXE-L3 (D17, D21 L4): an overlong line that ends at EOF without LF is
// reported as too large; the lines before it are submitted, and natural
// completion follows with one Close and exit 1.
func TestLoop_OverlongFinalThenCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const s = 16
		r := runReported(t, strings.NewReader("ok\n"+strings.Repeat("z", 3*s)), s, nil)
		assertCalls(t, r.fake.Calls(), []call{{I, "ok", nil}})
		if n, at := r.fake.Closes(); n != 1 || at != I {
			t.Errorf("Close called %d times, last at %v; want once, at I", n, at)
		}
		r.assertStderr(t, []string{`notify: line too large: 48 bytes exceeds max 16; excerpt "` + strings.Repeat("z", 48) + `"`},
			"delivered=1", "too_large=1")
		if r.res.ExitCode != 1 {
			t.Errorf("exit code %d, want 1", r.res.ExitCode)
		}
	})
}

// EXE-A4 (D16 point 2, defensive path): when the library refuses a line as
// too large, the line is reported with an escaped excerpt and dropped, never
// resubmitted, and the tick goes on with the lines after it; exit 1.
func TestLoop_LibraryTooLargeSkippedContinues(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		big := "big\t" + strings.Repeat("y", 70)
		s := perMessage(map[string][]step{big: {{err: notifier.ErrMessageTooLarge}}})
		r := runReported(t, strings.NewReader("a\n"+big+"\nc\n"), 1024, s)
		assertCalls(t, r.fake.Calls(), []call{{I, "a", nil}, {I, big, notifier.ErrMessageTooLarge}, {I, "c", nil}})
		r.assertStderr(t, []string{`notify: line too large: 74 bytes exceeds max 1024; excerpt "big\x09` + strings.Repeat("y", 60) + `"...`},
			"delivered=2", "too_large=1")
		if r.res.ExitCode != 1 {
			t.Errorf("exit code %d, want 1", r.res.ExitCode)
		}
	})
}

// EXE-E4 (D17, OQ-3): a read error after complete lines is reported and
// counted once; the lines before it are all submitted, the run completes
// naturally with one Close, and the exit status is 1.
func TestLoop_ReadErrorDrainsBuffered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in := io.MultiReader(strings.NewReader("a\nb\nc\n"), iotest.ErrReader(errors.New("read /dev/stdin: input/output error")))
		r := runReported(t, in, 1024, perTick(2)) // c waits for the second tick
		assertCalls(t, r.fake.Calls(), []call{{I, "a", nil}, {I, "b", nil}, {I, "c", notifier.ErrQueueFull}, {2 * I, "c", nil}})
		if n, at := r.fake.Closes(); n != 1 || at != 2*I {
			t.Errorf("Close called %d times, last at %v; want once, at 2I", n, at)
		}
		r.assertStderr(t, []string{"notify: stdin read error: read /dev/stdin: input/output error"},
			"delivered=3", "read_errors=1")
		if r.res.ExitCode != 1 {
			t.Errorf("exit code %d, want 1", r.res.ExitCode)
		}
	})
}

// EXE-L4 (D21 L5): a line of invalid UTF-8 is reported with its escaped
// excerpt, never submitted, counted, and makes the exit status 1; the lines
// around it are delivered.
func TestLoop_InvalidEncodingCountedExit1(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := runReported(t, strings.NewReader("ok\nbad\xff\"\nalso-ok\n"), 1024, nil)
		assertCalls(t, r.fake.Calls(), []call{{I, "ok", nil}, {I, "also-ok", nil}})
		r.assertStderr(t, []string{`notify: invalid UTF-8 at byte 3; excerpt "bad\xff\x22"`}, "delivered=2", "invalid_encoding=1")
		if r.res.ExitCode != 1 {
			t.Errorf("exit code %d, want 1", r.res.ExitCode)
		}
	})
}
