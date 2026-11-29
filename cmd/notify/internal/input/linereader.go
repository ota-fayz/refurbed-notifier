// Package input reads standard input as lines (spec §4.11).
package input

import (
	"bytes"
	"io"
	"unicode/utf8"
)

// Kind is the kind of an input Event.
type Kind uint8

const (
	KindLine            Kind = iota + 1 // one complete line, without its terminator
	KindTooLarge                        // a line longer than S, discarded
	KindInvalidEncoding                 // a line that is not valid UTF-8
	KindReadError                       // a non-EOF read error; input ends
	KindEOF                             // end of input
)

// Event is one record of input.
type Event struct {
	Kind Kind
	// Line is the line's content (KindLine), in fresh storage whose
	// ownership passes to the caller.
	Line []byte
	// Excerpt is, for KindTooLarge and KindInvalidEncoding, the line's first
	// content bytes (at most 64), in fresh storage.
	Excerpt []byte
	// Length is, for KindTooLarge, the content bytes discarded and, for
	// KindInvalidEncoding, the line's length.
	Length int64
	// InvalidOffset is, for KindInvalidEncoding, the offset of the first
	// invalid byte.
	InvalidOffset int
	// Err is the read error (KindReadError).
	Err error
	// PartialLineDiscarded reports, for KindReadError, that an incomplete
	// final line (bytes after the last LF) was dropped (OQ-3).
	PartialLineDiscarded bool
}

const readAhead = 64 << 10

// LineReader splits an io.Reader into lines (D21): LF ends a line; one CR
// before the LF is dropped; a final line without LF is still a line, with
// any trailing CR kept as content. A line longer than S is discarded as it
// is read, never stored or split (L4).
type LineReader struct {
	r          io.Reader
	buf        [readAhead]byte
	head, tail int    // unread bytes are buf[head:tail]
	acc        []byte // the line being assembled, at most S + 1 bytes
	pendingErr error  // an error returned with data, kept until that data is used
	max        int    // S

	// The overlong line being discarded, if discarding.
	discarding bool
	excerpt    []byte // its first content bytes
	discarded  int64  // its bytes so far
	lastCR     bool   // its last byte so far is a CR
}

// NewLineReader returns a LineReader over r for lines of at most maxLine
// bytes (S).
func NewLineReader(r io.Reader, maxLine int) *LineReader {
	return &LineReader{r: r, max: maxLine}
}

// Next returns exactly one record. It reads from the underlying reader only
// when the buffered bytes don't complete a record. After KindEOF or
// KindReadError it must not be called again.
func (lr *LineReader) Next() Event {
	for {
		unread := lr.buf[lr.head:lr.tail]
		if i := bytes.IndexByte(unread, '\n'); i >= 0 {
			lr.store(unread[:i])
			lr.head += i + 1
			return lr.end(true)
		}
		lr.store(unread)
		lr.head, lr.tail = 0, 0

		if err := lr.pendingErr; err != nil {
			inLine := len(lr.acc) > 0 || lr.discarding
			if err == io.EOF {
				if inLine {
					return lr.end(false) // a final line without LF
				}
				return Event{Kind: KindEOF}
			}
			return Event{Kind: KindReadError, Err: err, PartialLineDiscarded: inLine}
		}
		n, err := lr.r.Read(lr.buf[:])
		lr.tail = n
		lr.pendingErr = err // (0, nil) is simply retried
	}
}

// store adds content bytes to the current line: to the assembly buffer, or,
// once the line would pass S + 1 bytes, only to the discard count. S + 1
// bytes may still be a line of S bytes and the CR of its CRLF.
func (lr *LineReader) store(b []byte) {
	if len(b) == 0 {
		return
	}
	switch {
	case lr.discarding:
	case len(lr.acc)+len(b) > lr.max+1:
		lr.discarding = true
		lr.excerpt = make([]byte, 0, excerptLimit)
		lr.addToExcerpt(lr.acc)
		lr.discarded = int64(len(lr.acc))
		lr.acc = lr.acc[:0]
	default:
		lr.grow(len(b))
		n := len(lr.acc)
		lr.acc = lr.acc[:n+len(b)] // within the capacity grow ensured
		copy(lr.acc[n:], b)
		return
	}
	lr.addToExcerpt(b)
	lr.discarded += int64(len(b))
	lr.lastCR = b[len(b)-1] == '\r'
}

// addToExcerpt adds b to the discarded line's excerpt, up to its 64 bytes.
func (lr *LineReader) addToExcerpt(b []byte) {
	room := excerptLimit - len(lr.excerpt)
	lr.excerpt = append(lr.excerpt, b[:min(len(b), room)]...) // within its capacity
}

// grow makes room for k more bytes in the assembly buffer, keeping its
// capacity at most S + 1 (SD13). It never uses append, whose growth policy
// can round the capacity above the request.
func (lr *LineReader) grow(k int) {
	if lr.acc == nil {
		lr.acc = make([]byte, 0, min(4096, lr.max+1))
	}
	need := len(lr.acc) + k // at most S + 1
	if need <= cap(lr.acc) {
		return
	}
	acc := make([]byte, len(lr.acc), min(max(2*cap(lr.acc), need), lr.max+1))
	copy(acc, lr.acc)
	lr.acc = acc
}

// end classifies the line that has just ended, at an LF or at EOF, and
// resets for the next one.
func (lr *LineReader) end(atLF bool) Event {
	if lr.discarding {
		n := lr.discarded
		if atLF && lr.lastCR {
			n-- // the CR of the CRLF is not content
		}
		ev := tooLargeEvent(lr.excerpt[:min(int64(len(lr.excerpt)), n)], n)
		lr.discarding, lr.excerpt = false, nil
		return ev
	}
	line := lr.acc
	if n := len(line); atLF && n > 0 && line[n-1] == '\r' {
		line = line[:n-1] // exactly one CR before the LF
	}
	return lr.emit(line)
}

// excerptLimit is the most content bytes an Event's Excerpt holds.
const excerptLimit = 64

// emit classifies line, returns it as an event in fresh storage, and resets
// the assembly buffer.
func (lr *LineReader) emit(line []byte) Event {
	defer func() { lr.acc = lr.acc[:0] }()
	if len(line) > lr.max {
		return tooLargeEvent(excerptOf(line), int64(len(line)))
	}
	if !utf8.Valid(line) {
		return Event{Kind: KindInvalidEncoding, Excerpt: excerptOf(line), Length: int64(len(line)), InvalidOffset: invalidOffset(line)}
	}
	return Event{Kind: KindLine, Line: fresh(line)}
}

// tooLargeEvent is the event of a too-large line of n content bytes.
func tooLargeEvent(excerpt []byte, n int64) Event {
	return Event{Kind: KindTooLarge, Excerpt: excerpt, Length: n}
}

// excerptOf returns the first content bytes of line, at most 64, in fresh
// storage.
func excerptOf(line []byte) []byte { return fresh(line[:min(len(line), excerptLimit)]) }

// invalidOffset is the offset of the first byte of b that is not part of a
// valid UTF-8 encoding.
func invalidOffset(b []byte) int {
	for i := 0; i < len(b); {
		r, n := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && n <= 1 {
			return i
		}
		i += n
	}
	return len(b)
}

// fresh returns a copy of b whose capacity is its length.
func fresh(b []byte) []byte {
	out := make([]byte, len(b))
	copy(out, b)
	return out
}

// Run is the reader goroutine's body (AD7 §3). For each credit it reads one
// record and hands it to events, until EOF or a read error, or until stop
// is closed. It never reads without a credit.
func Run(lr *LineReader, credits <-chan struct{}, events chan<- Event, stop <-chan struct{}) {
	for {
		select {
		case <-credits:
		case <-stop:
			return
		}
		ev := lr.Next() // may block in the OS read
		select {
		case events <- ev:
		case <-stop:
			return
		}
		if ev.Kind == KindEOF || ev.Kind == KindReadError {
			return
		}
	}
}
