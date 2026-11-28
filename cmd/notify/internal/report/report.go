// Package report writes the executable's diagnostics to stderr (spec
// §4.14): one line per failure record, then a final summary.
package report

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// Kind is the kind of a diagnostic record.
type Kind uint8

const (
	FailedStatus    Kind = iota + 1 // category 1
	FailedTransport                 // category 2
	NotAttempted                    // shutdown interrupted before the attempt
	ReadError                       // stdin read error
	NotSubmitted                    // lines never submitted
)

// Record is one diagnostic line, before rendering.
type Record struct {
	Kind                 Kind
	Status               int
	Length               int64
	Count                int
	PartialLineDiscarded bool
	excerpt              string
	cause                string
}

// Excerpt and cause limits (spec §4.14).
const (
	excerptLimit = 64
	causeLimit   = 512
)

// NewRecord returns a record of kind with copies of at most the first 64
// bytes of excerpt and 512 bytes of cause; it never aliases either.
func NewRecord(kind Kind, excerpt []byte, cause string) Record {
	return Record{
		Kind:    kind,
		excerpt: string(excerpt[:min(len(excerpt), excerptLimit)]),  // string([]byte) copies
		cause:   strings.Clone(cause[:min(len(cause), causeLimit)]), // a substring would share the full cause
	}
}

// DeliveryCounts are the delivery failures reported by the library.
type DeliveryCounts struct{ Cat1, Cat2, NotAttempted uint64 }

// Snapshot is the run's final state, rendered as the summary.
type Snapshot struct {
	Admitted, TooLarge, NotSubmitted, ReadErrors uint64
	FinalizeStart                                time.Time
}

// Reporter collects failures from the library's handler and the event loop,
// and writes them from a single writer goroutine.
type Reporter struct {
	w                        io.Writer
	ch                       chan Record
	final                    chan Snapshot
	done                     chan struct{}
	cat1, cat2, notAttempted atomic.Uint64
	enqueueSuppressed        atomic.Uint64
	writeSuppressed          uint64 // writer-owned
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

// Finalize hands over the final snapshot, stops accepting records, and
// returns after the summary was written.
func (r *Reporter) Finalize(s Snapshot) {
	r.final <- s
	close(r.ch)
	<-r.done
}

func (r *Reporter) write() {
	defer close(r.done)
	for rec := range r.ch {
		line := "notify: " + render(rec) + "\n"
		if n, err := io.WriteString(r.w, line); err != nil || n < len(line) {
			r.writeSuppressed++
		}
	}
	s := <-r.final
	io.WriteString(r.w, "notify: "+r.summary(s)+"\n")
}

func render(rec Record) string {
	msg := fmt.Sprintf("; message (len=%d) %s", rec.Length, quote(rec.excerpt, rec.Length > excerptLimit))
	switch rec.Kind {
	case FailedStatus:
		return fmt.Sprintf("delivery failed: status %d %s%s", rec.Status, http.StatusText(rec.Status), msg)
	case FailedTransport:
		// The library's TransportError text is "notifier: no valid response: …".
		return "delivery failed: " + strings.TrimPrefix(escape(rec.cause), "notifier: ") + msg
	case NotAttempted:
		return "not attempted (shutdown interrupted)" + msg
	case ReadError:
		s := "stdin read error: " + escape(rec.cause)
		if rec.PartialLineDiscarded {
			s += "; incomplete final line discarded"
		}
		return s
	default: // NotSubmitted
		return fmt.Sprintf("shutdown signal: %d pending line(s) not submitted", rec.Count)
	}
}

func (r *Reporter) summary(s Snapshot) string {
	dc := r.DeliveryCounts()
	delivered := s.Admitted - dc.Cat1 - dc.Cat2 - dc.NotAttempted
	// invalid_encoding, shutdown and drain are fixed until the tickets that
	// add UTF-8 checking (14) and signals (16, 17).
	return fmt.Sprintf("summary: delivered=%d failed_status=%d failed_transport=%d not_attempted=%d too_large=%d invalid_encoding=0 not_submitted=%d read_errors=%d details_suppressed=%d shutdown=none drain=completed",
		delivered, dc.Cat1, dc.Cat2, dc.NotAttempted, s.TooLarge, s.NotSubmitted, s.ReadErrors, r.enqueueSuppressed.Load()+r.writeSuppressed)
}

// quote renders an excerpt in double quotes, escaped, with "..." when it
// was truncated.
func quote(excerpt string, truncated bool) string {
	s := `"` + escape(excerpt) + `"`
	if truncated {
		s += "..."
	}
	return s
}

// escape keeps printable ASCII except " and \ and writes every other byte
// as \xNN.
func escape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 0x20 && c <= 0x7e && c != '"' && c != '\\' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, `\x%02x`, c)
		}
	}
	return b.String()
}
