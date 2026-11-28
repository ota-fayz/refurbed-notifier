package input

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
)

// lines reads every record from r until EOF, failing on any other kind.
func lines(t *testing.T, r io.Reader) []string {
	t.Helper()
	lr := NewLineReader(r, 1024)
	var out []string
	for range 100 {
		ev := lr.Next()
		switch ev.Kind {
		case KindLine:
			out = append(out, string(ev.Line))
		case KindEOF:
			return out
		default:
			t.Fatalf("unexpected event kind %v (%v)", ev.Kind, ev.Err)
		}
	}
	t.Fatal("no EOF after 100 records")
	return nil
}

// EXE-F3 (D21 L1–L3): every specified input splits into the expected
// messages, in order, whether the reader returns everything at once or one
// byte per Read.
func TestLineReader_Splitting(t *testing.T) {
	vectors := []struct {
		in   string
		want []string
	}{
		{"", nil},                            // empty stream → none
		{"\n", []string{""}},                 // one empty line
		{"hello\n", []string{"hello"}},       //
		{"hello", []string{"hello"}},         // final line without LF
		{"hello\n\n", []string{"hello", ""}}, //
		{"a\n\nb\n", []string{"a", "", "b"}}, //
		{"hello\r\n", []string{"hello"}},     // CRLF
		{"a\r\r\n", []string{"a\r"}},         // only one CR removed
		{"abc\r", []string{"abc\r"}},         // lone trailing CR at EOF is content
		{"a\rb\n", []string{"a\rb"}},         // lone CR is content
		{"  \t \n", []string{"  \t "}},       // whitespace kept
	}
	for _, v := range vectors {
		for name, wrap := range map[string]func(io.Reader) io.Reader{
			"whole":    func(r io.Reader) io.Reader { return r },
			"one byte": iotest.OneByteReader,
		} {
			t.Run(name+"/"+strings.ReplaceAll(v.in, "\n", `\n`), func(t *testing.T) {
				if got := lines(t, wrap(strings.NewReader(v.in))); !slices.Equal(got, v.want) {
					t.Errorf("%q split into %q, want %q", v.in, got, v.want)
				}
			})
		}
	}
}

// Each emitted line has fresh storage: later reads never change it.
func TestLineReader_FreshLineStorage(t *testing.T) {
	lr := NewLineReader(strings.NewReader("first\nsecond\n"), 1024)
	first := lr.Next()
	second := lr.Next()
	if string(first.Line) != "first" || string(second.Line) != "second" {
		t.Fatalf("got %q then %q", first.Line, second.Line)
	}
	if cap(first.Line) != len(first.Line) {
		t.Errorf("cap %d != len %d: the line shares or over-allocates storage", cap(first.Line), len(first.Line))
	}
}

// A non-EOF read error ends the input with KindReadError, after every
// complete line before it; an incomplete final line is discarded (OQ-3).
func TestLineReader_ReadError(t *testing.T) {
	boom := errors.New("boom")
	r := io.MultiReader(strings.NewReader("done\npart"), iotest.ErrReader(boom))
	lr := NewLineReader(r, 1024)
	if ev := lr.Next(); ev.Kind != KindLine || string(ev.Line) != "done" {
		t.Fatalf("first event %v %q, want the complete line", ev.Kind, ev.Line)
	}
	ev := lr.Next()
	if ev.Kind != KindReadError || !errors.Is(ev.Err, boom) || !ev.PartialLineDiscarded {
		t.Errorf("got kind %v err %v partial %v, want a read error with the partial line discarded", ev.Kind, ev.Err, ev.PartialLineDiscarded)
	}
}
