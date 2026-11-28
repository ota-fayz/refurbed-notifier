// Package input reads standard input as lines (spec §4.11).
package input

import (
	"bytes"
	"io"
)

// Kind is the kind of an input Event.
type Kind uint8

const (
	KindLine      Kind = iota + 1 // one complete line, without its terminator
	KindReadError                 // a non-EOF read error; input ends
	KindEOF                       // end of input
)

// Event is one record of input.
type Event struct {
	Kind Kind
	// Line is the line's content (KindLine), in fresh storage whose
	// ownership passes to the caller.
	Line []byte
	// Err is the read error (KindReadError).
	Err error
	// PartialLineDiscarded reports, for KindReadError, that an incomplete
	// final line (bytes after the last LF) was dropped (OQ-3).
	PartialLineDiscarded bool
}

const readAhead = 64 << 10

// LineReader splits an io.Reader into lines (D21): LF ends a line; one CR
// before the LF is dropped; a final line without LF is still a line, with
// any trailing CR kept as content.
type LineReader struct {
	r          io.Reader
	buf        [readAhead]byte
	head, tail int    // unread bytes are buf[head:tail]
	acc        []byte // the line being assembled
	pendingErr error  // an error returned with data, kept until that data is used
}

// NewLineReader returns a LineReader over r. maxLine is the maximum message
// size S; this tracer version does not enforce it yet.
func NewLineReader(r io.Reader, maxLine int) *LineReader {
	return &LineReader{r: r}
}

// Next returns exactly one record. It reads from the underlying reader only
// when the buffered bytes don't complete a record. After KindEOF or
// KindReadError it must not be called again.
func (lr *LineReader) Next() Event {
	for {
		if i := bytes.IndexByte(lr.buf[lr.head:lr.tail], '\n'); i >= 0 {
			lr.acc = append(lr.acc, lr.buf[lr.head:lr.head+i]...)
			lr.head += i + 1
			line := lr.acc
			if n := len(line); n > 0 && line[n-1] == '\r' {
				line = line[:n-1] // exactly one CR before the LF
			}
			return lr.emit(line)
		}
		lr.acc = append(lr.acc, lr.buf[lr.head:lr.tail]...)
		lr.head, lr.tail = 0, 0

		if err := lr.pendingErr; err != nil {
			if err == io.EOF {
				if len(lr.acc) > 0 {
					return lr.emit(lr.acc) // a final line without LF, CR kept
				}
				return Event{Kind: KindEOF}
			}
			return Event{Kind: KindReadError, Err: err, PartialLineDiscarded: len(lr.acc) > 0}
		}
		n, err := lr.r.Read(lr.buf[:])
		lr.tail = n
		lr.pendingErr = err // (0, nil) is simply retried
	}
}

// emit returns line as a KindLine event in fresh, exactly sized storage and
// resets the assembly buffer.
func (lr *LineReader) emit(line []byte) Event {
	out := make([]byte, len(line))
	copy(out, line)
	lr.acc = lr.acc[:0]
	return Event{Kind: KindLine, Line: out}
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
