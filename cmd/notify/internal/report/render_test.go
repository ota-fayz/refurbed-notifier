package report

import (
	"bytes"
	"strings"
	"syscall"
	"testing"
)

// line renders rec as the writer does.
func line(rec Record) string { return string(appendLine(nil, rec)) }

// withLength is rec with the message length set, as Handle sets it.
func withLength(rec Record, n int) Record { rec.Length = int64(n); return rec }

// EXE-R4 (D19): excerpts hold at most the first 64 message bytes, escaped
// (printable ASCII except " and \ as is, every other byte as \xNN), with
// "..." when truncated; causes are escaped and cut to at most 512 bytes at
// an escape boundary; no line exceeds 1 KiB.
func TestRender_ExcerptBoundedEscaped(t *testing.T) {
	repeat := strings.Repeat
	cases := []struct {
		name string
		rec  Record
		want string
	}{
		{
			"status with a short message",
			func() Record {
				r := withLength(NewRecord(FailedStatus, []byte("hello"), "ignored"), 5)
				r.Status = 503
				return r
			}(),
			`notify: delivery failed: status 503 Service Unavailable; message (len=5) "hello"` + "\n",
		},
		{
			"a status without standard text",
			func() Record {
				r := withLength(NewRecord(FailedStatus, []byte("m"), "ignored"), 1)
				r.Status = 599
				return r
			}(),
			`notify: delivery failed: status 599; message (len=1) "m"` + "\n",
		},
		{
			"exactly 64 bytes is not truncated",
			withLength(NewRecord(NotAttempted, []byte(repeat("a", 64)), "notifier: not attempted"), 64),
			`notify: not attempted (shutdown interrupted); message (len=64) "` + repeat("a", 64) + `"` + "\n",
		},
		{
			"65 bytes keeps the first 64 and marks the cut",
			withLength(NewRecord(NotAttempted, []byte(repeat("a", 64)+"b"), "notifier: not attempted"), 65),
			`notify: not attempted (shutdown interrupted); message (len=65) "` + repeat("a", 64) + `"...` + "\n",
		},
		{
			"a long binary message gives 64 escapes",
			withLength(NewRecord(NotAttempted, bytes.Repeat([]byte{0xff}, 100000), "notifier: not attempted"), 100000),
			`notify: not attempted (shutdown interrupted); message (len=100000) "` + repeat(`\xff`, 64) + `"...` + "\n",
		},
		{
			"quote, backslash, controls, DEL and UTF-8 are escaped",
			withLength(NewRecord(NotAttempted, []byte("a\"b\\c\nd\re\x00f\x7fgé ~"), "notifier: not attempted"), 16),
			`notify: not attempted (shutdown interrupted); message (len=16) "a\x22b\x5cc\x0ad\x0de\x00f\x7fg\xc3\xa9 ~"` + "\n",
		},
		{
			"transport cause without the library prefix",
			withLength(NewRecord(FailedTransport, []byte("m"), "notifier: no valid response: dial tcp: connection refused"), 1),
			`notify: delivery failed: no valid response: dial tcp: connection refused; message (len=1) "m"` + "\n",
		},
		{
			"an escaped cause is cut to 512 bytes at an escape boundary",
			withLength(NewRecord(FailedTransport, []byte("m"), "notifier: no valid response: xy"+repeat("\x01", 600)), 1),
			// "no valid response: xy" is 21 bytes; 122 escapes of 4 bytes fit in
			// the remaining 491, and a 123rd would be cut in half.
			`notify: delivery failed: no valid response: xy` + repeat(`\x01`, 122) + `; message (len=1) "m"` + "\n",
		},
		{
			"read error cause is escaped",
			func() Record {
				r := NewRecord(ReadError, nil, "read /dev/stdin: \"bad\"\n")
				r.PartialLineDiscarded = true
				return r
			}(),
			`notify: stdin read error: read /dev/stdin: \x22bad\x22\x0a; incomplete final line discarded` + "\n",
		},
		{
			"too large, with the limit",
			func() Record {
				r := withLength(NewRecord(TooLarge, []byte("abc"), ""), 3)
				r.Max = 2
				return r
			}(),
			`notify: line too large: 3 bytes exceeds max 2; excerpt "abc"` + "\n",
		},
		{
			"too large keeps 64 escaped bytes and marks the cut",
			func() Record {
				r := withLength(NewRecord(TooLarge, []byte("\""+repeat("a", 63)), ""), 1<<30)
				r.Max = 65536
				return r
			}(),
			`notify: line too large: 1073741824 bytes exceeds max 65536; excerpt "\x22` + repeat("a", 63) + `"...` + "\n",
		},
		{
			"invalid encoding",
			func() Record {
				r := withLength(NewRecord(InvalidEncoding, []byte("ab\xffcd"), ""), 5)
				r.Offset = 2
				return r
			}(),
			`notify: invalid UTF-8 at byte 2; excerpt "ab\xffcd"` + "\n",
		},
		{
			"invalid encoding of a long line marks the cut",
			func() Record {
				r := withLength(NewRecord(InvalidEncoding, []byte(repeat("a", 64)), ""), 65)
				r.Offset = 64
				return r
			}(),
			`notify: invalid UTF-8 at byte 64; excerpt "` + repeat("a", 64) + `"...` + "\n",
		},
		{
			"not submitted",
			func() Record { r := NewRecord(NotSubmitted, nil, ""); r.Count = 7; return r }(),
			"notify: shutdown signal: 7 pending line(s) not submitted\n",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := line(c.rec); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
		})
	}

	t.Run("worst cases stay within 1 KiB", func(t *testing.T) {
		msg, cause := bytes.Repeat([]byte{0}, 1<<20), "notifier: no valid response: "+repeat("\x00", 1<<20)
		for _, k := range []Kind{FailedStatus, FailedTransport, NotAttempted, TooLarge, InvalidEncoding, ReadError, NotSubmitted} {
			rec := withLength(NewRecord(k, msg, cause), 1<<62)
			rec.Status, rec.Count, rec.PartialLineDiscarded = 999, 1<<62, true
			rec.Max, rec.Offset = 1<<62, 1<<62
			if n := len(line(rec)); n > 1024 {
				t.Errorf("kind %d: %d bytes, want ≤ 1024", k, n)
			}
		}
	})

	t.Run("the record never aliases the message", func(t *testing.T) {
		msg := []byte("original")
		rec := withLength(NewRecord(NotAttempted, msg, "notifier: not attempted"), len(msg))
		copy(msg, "MODIFIED")
		if got := line(rec); !strings.Contains(got, `"original"`) {
			t.Errorf("got %s, want the excerpt as it was when the record was made", got)
		}
	})
}

// EXE-R5 (D19, D21, D24): the summary reports every counter, invalid_encoding
// included, then the first shutdown signal and how the drain ended, in the
// spec §4.14 format.
func TestRender_Summary(t *testing.T) {
	const counts = "notify: summary: delivered=5 failed_status=0 failed_transport=0 not_attempted=0 too_large=2 invalid_encoding=3 not_submitted=4 read_errors=1 details_suppressed=0 "
	for _, c := range []struct {
		name string
		s    Snapshot
		want string
	}{
		{"no signal", Snapshot{}, "shutdown=none drain=completed"},
		{"SIGINT, drain completed", Snapshot{Signal: syscall.SIGINT}, "shutdown=SIGINT drain=completed"},
		{"SIGTERM, grace expired", Snapshot{Signal: syscall.SIGTERM, Interrupted: true, Cause: "grace period expired"}, `shutdown=SIGTERM drain=interrupted cause="grace period expired"`},
		{"SIGINT, second signal", Snapshot{Signal: syscall.SIGINT, Interrupted: true, Cause: "second signal"}, `shutdown=SIGINT drain=interrupted cause="second signal"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			var out bytes.Buffer
			r := New(&out)
			r.Start()
			s := c.s
			s.Admitted, s.TooLarge, s.InvalidEncoding, s.NotSubmitted, s.ReadErrors = 5, 2, 3, 4, 1
			r.Finalize(s)
			if want := counts + c.want + "\n"; out.String() != want {
				t.Errorf("got  %s\nwant %s", out.String(), want)
			}
		})
	}
}
