// Package report writes the executable's diagnostics to stderr (spec
// §4.14): one line per failure record, then a final summary.
package report

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync/atomic"
	"syscall"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// Kind is the kind of a diagnostic record.
type Kind uint8

const (
	FailedStatus    Kind = iota + 1 // category 1
	FailedTransport                 // category 2
	NotAttempted                    // shutdown interrupted before the attempt
	TooLarge                        // a line longer than S, skipped
	InvalidEncoding                 // a line that is not valid UTF-8, skipped
	ReadError                       // stdin read error
	NotSubmitted                    // lines never submitted
)

// Record is one diagnostic line, before rendering. Its excerpt and cause
// are fixed-size copies, so a queued record never retains or aliases a
// message (spec §4.14, AD10 DR1).
type Record struct {
	Kind                 Kind
	Status               int
	Length               int64 // message or line length
	Max                  int   // TooLarge: the maximum size S
	Offset               int   // InvalidEncoding: the offset of the first invalid byte
	Count                int   // NotSubmitted
	PartialLineDiscarded bool  // ReadError: an incomplete final line was discarded
	excerptLen           uint8
	excerpt              [excerptLimit]byte
	causeLen             uint16
	cause                [causeLimit]byte
}

// Excerpt and cause limits (spec §4.14).
const (
	excerptLimit = 64  // message bytes kept for the excerpt
	causeLimit   = 512 // cause bytes kept, and the escaped cause's bound
)

// NewRecord returns a record of kind with copies of at most the first 64
// bytes of excerpt and 512 bytes of cause.
func NewRecord(kind Kind, excerpt []byte, cause string) Record {
	rec := Record{Kind: kind}
	rec.excerptLen = uint8(copy(rec.excerpt[:], excerpt))
	rec.causeLen = uint16(copy(rec.cause[:], cause))
	return rec
}

// DeliveryCounts are the delivery failures reported by the library.
type DeliveryCounts struct{ Cat1, Cat2, NotAttempted uint64 }

// Snapshot is the run's final state, rendered as the summary.
type Snapshot struct {
	Admitted, TooLarge, InvalidEncoding, NotSubmitted, ReadErrors uint64
	Signal                                                        os.Signal // the first shutdown signal; nil if none
	Interrupted                                                   bool      // the drain was interrupted
	Cause                                                         string    // why: "grace period expired" or "second signal"
	FinalizeStart                                                 time.Time
}

// Stats are the reporter's final detail counts (EXE-R3): Emitted +
// EnqueueSuppressed + WriteSuppressed + FlushSuppressed == Offered.
type Stats struct{ Offered, Emitted, EnqueueSuppressed, WriteSuppressed, FlushSuppressed uint64 }

// Reporter collects failures from the library's handler and the event loop,
// and writes them from a single writer goroutine.
type Reporter struct {
	w                        io.Writer
	ch                       chan Record
	final                    chan Snapshot
	done                     chan struct{}
	cat1, cat2, notAttempted atomic.Uint64
	offered                  atomic.Uint64
	enqueueSuppressed        atomic.Uint64
	// Writer-owned; final, and safe to read, once done is closed.
	emitted, writeSuppressed, flushSuppressed uint64
}

// New returns a Reporter writing to w. Start starts its writer.
func New(w io.Writer) *Reporter {
	return &Reporter{w: w, ch: make(chan Record, 2048), final: make(chan Snapshot, 1), done: make(chan struct{})}
}

// Handle is the executable's ErrorHandler: it classifies and counts the
// failure and offers a record. It never blocks and never writes.
func (r *Reporter) Handle(f notifier.Failure) {
	kind, status := FailedTransport, 0
	var se *notifier.HTTPStatusError
	switch {
	case errors.Is(f.Cause(), notifier.ErrNotAttempted):
		kind = NotAttempted
		r.notAttempted.Add(1)
	case errors.As(f.Cause(), &se):
		kind, status = FailedStatus, se.StatusCode
		r.cat1.Add(1)
	default: // unknown causes count as category 2
		r.cat2.Add(1)
	}
	rec := NewRecord(kind, f.Message(), f.Cause().Error())
	rec.Status, rec.Length = status, int64(len(f.Message()))
	r.Offer(rec)
}

// Offer queues rec without blocking; when the queue is full the record is
// suppressed and counted.
func (r *Reporter) Offer(rec Record) {
	r.offered.Add(1)
	select {
	case r.ch <- rec:
	default:
		r.enqueueSuppressed.Add(1)
	}
}

// DeliveryCounts returns the library's failure counts so far; they are
// final once the client's Close has returned.
func (r *Reporter) DeliveryCounts() DeliveryCounts {
	return DeliveryCounts{r.cat1.Load(), r.cat2.Load(), r.notAttempted.Load()}
}

// Start starts the writer goroutine.
func (r *Reporter) Start() { go r.write() }

// Finalize hands over the final snapshot and stops accepting records. It
// returns the detail counts once the writer has written or suppressed every
// queued record and attempted the summary (AD10 DR5). Every producer must
// have stopped: the library's handler once Close returned, the loop once
// app.Run returned.
func (r *Reporter) Finalize(s Snapshot) Stats {
	r.final <- s
	close(r.ch)
	<-r.done
	return r.stats()
}

// flushWindow is F: once it has passed since finalisation began, no further
// detail write begins (AD10 DR6).
const flushWindow = time.Second

// write is the single writer: it writes or suppresses each record, then the
// summary, in one Write each.
func (r *Reporter) write() {
	defer close(r.done)
	var (
		buf      = make([]byte, 0, 1024) // a line is at most 1 KiB
		s        Snapshot
		final    bool
		deadline time.Time
	)
	for rec := range r.ch {
		if !final {
			select {
			case s = <-r.final:
				final, deadline = true, s.FinalizeStart.Add(flushWindow)
			default:
			}
		}
		if final && !time.Now().Before(deadline) {
			r.flushSuppressed++
			continue
		}
		buf = appendLine(buf[:0], rec)
		if n, err := r.w.Write(buf); err != nil || n < len(buf) {
			r.writeSuppressed++
		} else {
			r.emitted++
		}
	}
	if !final {
		s = <-r.final // Finalize sends it before closing ch
	}
	r.w.Write(fmt.Appendf(buf[:0], "notify: %s\n", r.summary(s))) // errors ignored: best effort (D19)
}

// stats reads the detail counts; the writer's are final once done is closed.
func (r *Reporter) stats() Stats {
	return Stats{
		Offered: r.offered.Load(), Emitted: r.emitted,
		EnqueueSuppressed: r.enqueueSuppressed.Load(), WriteSuppressed: r.writeSuppressed, FlushSuppressed: r.flushSuppressed,
	}
}

// appendLine appends rec's diagnostic line to dst (spec §4.14 formats). The
// line is at most 1 KiB: the escaped excerpt is at most 256 bytes and the
// escaped cause at most 512.
func appendLine(dst []byte, rec Record) []byte {
	dst = append(dst, "notify: "...)
	switch rec.Kind {
	case FailedStatus:
		dst = fmt.Appendf(dst, "delivery failed: status %d", rec.Status)
		if text := http.StatusText(rec.Status); text != "" {
			dst = append(dst, ' ')
			dst = append(dst, text...)
		}
		dst = appendMessage(dst, rec)
	case FailedTransport:
		// The library's TransportError text is "notifier: no valid response: …".
		dst = append(dst, "delivery failed: "...)
		dst = appendCause(dst, bytes.TrimPrefix(rec.cause[:rec.causeLen], []byte("notifier: ")))
		dst = appendMessage(dst, rec)
	case NotAttempted:
		dst = append(dst, "not attempted (shutdown interrupted)"...)
		dst = appendMessage(dst, rec)
	case TooLarge:
		dst = fmt.Appendf(dst, "line too large: %d bytes exceeds max %d", rec.Length, rec.Max)
		dst = appendExcerpt(dst, rec)
	case InvalidEncoding:
		dst = fmt.Appendf(dst, "invalid UTF-8 at byte %d", rec.Offset)
		dst = appendExcerpt(dst, rec)
	case ReadError:
		dst = append(dst, "stdin read error: "...)
		dst = appendCause(dst, rec.cause[:rec.causeLen])
		if rec.PartialLineDiscarded {
			dst = append(dst, "; incomplete final line discarded"...)
		}
	default: // NotSubmitted
		dst = fmt.Appendf(dst, "shutdown signal: %d pending line(s) not submitted", rec.Count)
	}
	return append(dst, '\n')
}

// appendMessage appends the message length and its excerpt.
func appendMessage(dst []byte, rec Record) []byte {
	dst = fmt.Appendf(dst, "; message (len=%d) ", rec.Length)
	return appendQuoted(dst, rec)
}

// appendExcerpt appends the line's excerpt.
func appendExcerpt(dst []byte, rec Record) []byte {
	return appendQuoted(append(dst, "; excerpt "...), rec)
}

// appendQuoted appends the quoted, escaped excerpt, with "..." when the
// message or line was longer than the excerpt.
func appendQuoted(dst []byte, rec Record) []byte {
	dst = append(dst, '"')
	dst = appendEscaped(dst, rec.excerpt[:rec.excerptLen])
	dst = append(dst, '"')
	if rec.Length > excerptLimit {
		dst = append(dst, "..."...)
	}
	return dst
}

// appendCause appends cause escaped and cut to at most 512 bytes, never in
// the middle of an escape.
func appendCause(dst []byte, cause []byte) []byte {
	limit := len(dst) + causeLimit
	for _, c := range cause {
		n := len(dst)
		dst = appendEscaped(dst, []byte{c})
		if len(dst) > limit {
			return dst[:n]
		}
	}
	return dst
}

func (r *Reporter) summary(s Snapshot) string {
	dc := r.DeliveryCounts()
	delivered := s.Admitted - dc.Cat1 - dc.Cat2 - dc.NotAttempted
	shutdown := "none"
	switch s.Signal {
	case syscall.SIGINT:
		shutdown = "SIGINT"
	case syscall.SIGTERM:
		shutdown = "SIGTERM"
	}
	drain := "completed"
	if s.Interrupted {
		drain = "interrupted"
		if s.Cause != "" {
			drain += fmt.Sprintf(" cause=%q", s.Cause)
		}
	}
	return fmt.Sprintf("summary: delivered=%d failed_status=%d failed_transport=%d not_attempted=%d too_large=%d invalid_encoding=%d not_submitted=%d read_errors=%d details_suppressed=%d shutdown=%s drain=%s",
		delivered, dc.Cat1, dc.Cat2, dc.NotAttempted, s.TooLarge, s.InvalidEncoding, s.NotSubmitted, s.ReadErrors, r.enqueueSuppressed.Load()+r.writeSuppressed+r.flushSuppressed,
		shutdown, drain)
}

// appendEscaped appends b with printable ASCII except " and \ as is and
// every other byte as \xNN.
func appendEscaped(dst, b []byte) []byte {
	const hex = "0123456789abcdef"
	for _, c := range b {
		if c >= 0x20 && c <= 0x7e && c != '"' && c != '\\' {
			dst = append(dst, c)
		} else {
			dst = append(dst, '\\', 'x', hex[c>>4], hex[c&0xf])
		}
	}
	return dst
}
