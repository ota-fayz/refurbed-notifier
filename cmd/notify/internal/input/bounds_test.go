package input

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
)

// readers are the ways a test feeds input: everything at once, one byte per
// Read, and half of what was asked per Read.
var readers = map[string]func(io.Reader) io.Reader{
	"whole":    func(r io.Reader) io.Reader { return r },
	"one byte": iotest.OneByteReader,
	"half":     iotest.HalfReader,
}

// event is an Event reduced to what the tests compare.
type event struct {
	kind    Kind
	text    string // Line, or Excerpt for too large and invalid encoding
	length  int64
	offset  int
	partial bool
}

// String shows every compared field, so a mismatch names what differs.
func (r event) String() string {
	return fmt.Sprintf("{%v %q len=%d off=%d partial=%v}", r.kind, r.text, r.length, r.offset, r.partial)
}

// line is the event of a line with content s.
func line(s string) event { return event{kind: KindLine, text: s} }

// tooLarge is the event of a too-large line of n content bytes.
func tooLarge(excerpt string, n int64) event {
	return event{kind: KindTooLarge, text: excerpt, length: n}
}

// invalid is the event of a line of n bytes that is not valid UTF-8 from
// offset on.
func invalid(excerpt string, n int64, offset int) event {
	return event{kind: KindInvalidEncoding, text: excerpt, length: n, offset: offset}
}

// readErr is the event of a read error, with or without a partial line
// discarded.
func readErr(partial bool) event { return event{kind: KindReadError, partial: partial} }

// events reads every event from lr until EOF or a read error, which is
// included; EOF is not.
func events(t *testing.T, lr *LineReader) []event {
	t.Helper()
	var out []event
	for range 1000 {
		ev := lr.Next()
		switch ev.Kind {
		case KindEOF:
			return out
		case KindLine:
			out = append(out, line(string(ev.Line)))
		case KindReadError:
			return append(out, readErr(ev.PartialLineDiscarded))
		default:
			out = append(out, event{ev.Kind, string(ev.Excerpt), ev.Length, ev.InvalidOffset, false})
		}
	}
	t.Fatal("no EOF after 1000 events")
	return nil
}

// assertEvents splits in by every reader with maximum size s and compares
// the events.
func assertEvents(t *testing.T, s int, in string, want []event) {
	t.Helper()
	for name, wrap := range readers {
		got := events(t, NewLineReader(wrap(strings.NewReader(in)), s))
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: S=%d, %q\n got %v\nwant %v", name, s, in, got, want)
		}
	}
}

// EXE-L1 (D21 L4): a line is measured after its CRLF is stripped; exactly S
// bytes is a line, S+1 is too large, and the next line is still read.
func TestLineReader_SizeBoundary(t *testing.T) {
	const s = 8
	x := strings.Repeat
	for _, c := range []struct {
		name, in string
		want     []event
	}{
		{"S bytes", x("a", s) + "\nnext\n", []event{line(x("a", s)), line("next")}},
		{"S+1 bytes", x("a", s+1) + "\nnext\n", []event{tooLarge(x("a", s+1), s+1), line("next")}},
		{"S bytes and CRLF", x("a", s) + "\r\nnext\n", []event{line(x("a", s)), line("next")}},
		{"S+1 bytes and CRLF", x("a", s+1) + "\r\nnext\n", []event{tooLarge(x("a", s+1), s+1), line("next")}},
		{"S bytes at EOF", x("a", s), []event{line(x("a", s))}},
		{"S+1 bytes at EOF", x("a", s+1), []event{tooLarge(x("a", s+1), s+1)}},
		{"S bytes and a CR at EOF: the CR is content", x("a", s) + "\r", []event{tooLarge(x("a", s)+"\r", s+1)}},
	} {
		t.Run(c.name, func(t *testing.T) { assertEvents(t, s, c.in, c.want) })
	}

	t.Run("the excerpt is the first 64 bytes", func(t *testing.T) {
		long := "0123456789abcdef" + x("z", 100)
		assertEvents(t, 100, long+"\n", []event{tooLarge(long[:64], 116)}) // discarded as it is read
		assertEvents(t, 115, long+"\n", []event{tooLarge(long[:64], 116)}) // S+1 bytes: assembled, then too large
	})
}

// filler is an io.Reader of n bytes copied from chunk over and over, then
// tail. Reading it allocates nothing.
type filler struct {
	n     int64
	chunk []byte
	tail  string
}

func (f *filler) Read(p []byte) (int, error) {
	if f.n > 0 {
		k := copy(p[:min(int64(len(p)), f.n)], f.chunk)
		f.n -= int64(k)
		return k, nil
	}
	if f.tail == "" {
		return 0, io.EOF
	}
	k := copy(p, f.tail)
	f.tail = f.tail[k:]
	return k, nil
}

// EXE-L2 (D21 L4): a 1 GiB line is discarded without being stored: the
// reader allocates less than 4·(S + R), with R the 64 KiB read-ahead, and
// the lines after it are still read.
func TestLineReader_OverlongContinues(t *testing.T) {
	const s, r = 4096, 64 << 10
	in := &filler{n: 1 << 30, chunk: bytes.Repeat([]byte("x"), 64<<10), tail: "\nafter\n"}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	got := events(t, NewLineReader(in, s))
	runtime.ReadMemStats(&after)
	want := []event{tooLarge(strings.Repeat("x", 64), 1<<30), line("after")}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc >= 4*(s+r) {
		t.Errorf("allocated %d bytes reading a 1 GiB line, want < %d", alloc, 4*(s+r))
	}
}

// EXE-L2 (AC7, SD13, spec §5.10): the assembly buffer's capacity never
// exceeds S + 1, after any Next, for any input shape and read pattern; every
// line is in storage of exactly its length.
func TestLineReader_AssemblyCapacityBound(t *testing.T) {
	x := strings.Repeat
	for _, s := range []int{1, 2, 63, 64, 4095, 4096, 4097, 65535, 65536, 100003} {
		inputs := map[string]string{
			"S-1":                     x("a", s-1) + "\n",
			"S":                       x("a", s) + "\n",
			"S+1":                     x("a", s+1) + "\n",
			"S and CRLF":              x("a", s) + "\r\n",
			"S+1 ending in CR at EOF": x("a", s) + "\r",
			"3S":                      x("a", 3*s) + "\n",
			"short lines after S":     x("a", s) + "\n" + x("b\n", 50),
		}
		for name, in := range inputs {
			for rname, wrap := range readers {
				lr := NewLineReader(wrap(strings.NewReader(in)), s)
				for n := 0; ; n++ {
					ev := lr.Next()
					if c := lr.AssemblyCap(); c > s+1 {
						t.Fatalf("S=%d %s %s: after Next %d, assembly capacity %d > S+1", s, name, rname, n, c)
					}
					if ev.Kind == KindLine && cap(ev.Line) != len(ev.Line) {
						t.Fatalf("S=%d %s %s: line cap %d != len %d", s, name, rname, cap(ev.Line), len(ev.Line))
					}
					if ev.Kind == KindEOF || ev.Kind == KindReadError {
						break
					}
				}
			}
		}
	}
}

// EXE-L3 (D21 L2, L4): an overlong line that ends at EOF without LF is
// reported as too large, a trailing CR counting as content, and then the
// input ends.
func TestLineReader_OverlongFinal(t *testing.T) {
	const s = 8
	x := strings.Repeat
	assertEvents(t, s, "ok\n"+x("a", 3*s), []event{line("ok"), tooLarge(x("a", 3*s), 3*s)})
	assertEvents(t, s, "ok\n"+x("a", 3*s)+"\r", []event{line("ok"), tooLarge(x("a", 3*s)+"\r", 3*s+1)})
}

// EXE-L5 (D21 L4, L5): a line is checked for size before encoding, so an
// overlong line with invalid UTF-8 is too large and nothing else; the same
// bytes within S are invalid encoding.
func TestLineReader_OverlongInvalidIsTooLargeOnly(t *testing.T) {
	const s = 8
	bad := "ab\xffcd"
	t.Run("within S: invalid encoding", func(t *testing.T) {
		assertEvents(t, s, bad+"\nnext\n", []event{invalid(bad, 5, 2), line("next")})
	})
	for name, in := range map[string]string{
		"S+1 bytes":            bad + "efgh\nnext\n",
		"discarded":            bad + strings.Repeat("z", 100) + "\nnext\n",
		"invalid after byte S": "abcdefgh" + "\xff\xfe\nnext\n",
		"at EOF":               bad + strings.Repeat("z", 100),
	} {
		t.Run(name, func(t *testing.T) {
			lr := NewLineReader(strings.NewReader(in), s)
			got := events(t, lr)
			if len(got) == 0 || got[0].kind != KindTooLarge {
				t.Fatalf("got %v, want too large first", got)
			}
			for _, e := range got {
				if e.kind == KindInvalidEncoding {
					t.Errorf("got %v: the overlong line also counted as invalid encoding", got)
				}
			}
		})
	}
}

// dataWithError returns all of data and err from a single Read.
type dataWithError struct {
	data string
	err  error
}

func (d *dataWithError) Read(p []byte) (int, error) {
	n := copy(p, d.data)
	d.data = d.data[n:]
	if d.data != "" {
		return n, nil
	}
	return n, d.err
}

// EXE-E4 (D17, OQ-3): a read error ends the input after every complete line
// before it; an incomplete line, even an overlong one being discarded, is
// dropped and flagged, never reported as a line or as too large.
func TestLineReader_ReadErrorDiscardsPartialLine(t *testing.T) {
	const s = 8
	boom := errors.New("boom")
	for _, c := range []struct {
		name, before string
		want         []event
	}{
		{"partial line", "a\nbc", []event{line("a"), readErr(true)}},
		{"in the middle of an overlong line", "a\n" + strings.Repeat("z", 3*s), []event{line("a"), readErr(true)}},
		{"right after an LF", "a\n", []event{line("a"), readErr(false)}},
		{"before any input", "", []event{readErr(false)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			for name, wrap := range readers {
				for how, in := range map[string]io.Reader{
					"error after the data": io.MultiReader(strings.NewReader(c.before), iotest.ErrReader(boom)),
					"error with the data":  &dataWithError{c.before, boom},
				} {
					lr := NewLineReader(wrap(in), s)
					if got := events(t, lr); fmt.Sprint(got) != fmt.Sprint(c.want) {
						t.Errorf("%s, %s: got %v\nwant %v", name, how, got, c.want)
					}
				}
			}
		})
	}
}

// EXE-L4 (D21 L5): a line within S that is not valid UTF-8 is one invalid-
// encoding event: its length, the offset of the first invalid byte, and its
// first 64 bytes as the excerpt. Valid multi-byte text, U+FFFD included, is
// a line.
func TestLineReader_InvalidUTF8(t *testing.T) {
	const s = 100
	for _, c := range []struct {
		name, in string
		offset   int
	}{
		{"a lone continuation byte", "ab\x80cd", 2},
		{"a truncated two-byte sequence at the end", "abc\xc3", 3},
		{"a truncated three-byte sequence", "\xe2\x82x", 0},
		{"an overlong encoding of NUL", "x\xc0\x80", 1},
		{"a UTF-16 surrogate", "é\xed\xa0\x80", 2},
		{"above U+10FFFF", "\xf4\x90\x80\x80", 0},
		{"0xFF after valid text", "héllo\xff", 6},
	} {
		t.Run(c.name, func(t *testing.T) {
			assertEvents(t, s, c.in+"\nnext\n", []event{invalid(c.in, int64(len(c.in)), c.offset), line("next")})
		})
	}
	t.Run("the excerpt is the first 64 bytes", func(t *testing.T) {
		long := strings.Repeat("a", 70) + "\xff"
		assertEvents(t, s, long+"\n", []event{invalid(long[:64], 71, 70)})
	})
	t.Run("valid text is a line", func(t *testing.T) {
		for _, ok := range []string{"héllo wörld", "日本語", "emoji 😀", "replacement � char"} {
			assertEvents(t, s, ok+"\n", []event{line(ok)})
		}
	})
}
