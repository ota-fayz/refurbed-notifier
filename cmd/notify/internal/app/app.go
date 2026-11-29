// Package app is the executable's event loop (spec §4.13): it reads lines,
// submits them at anchored ticks, and closes the client after the input
// ends. The loop goroutine owns all of its state.
package app

import (
	"context"
	"errors"
	"io"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
	"github.com/ota-fayz/refurbed-notifier/cmd/notify/internal/input"
	"github.com/ota-fayz/refurbed-notifier/cmd/notify/internal/report"
	"github.com/ota-fayz/refurbed-notifier/cmd/notify/internal/schedule"
)

// Notifier is the part of the library the loop uses; *notifier.Client
// satisfies it.
type Notifier interface {
	Notify(message []byte) error
	Close(ctx context.Context) error
}

// Diagnostics receives the loop's records and reports the library's
// delivery failures; *report.Reporter satisfies it.
type Diagnostics interface {
	Offer(report.Record)
	DeliveryCounts() report.DeliveryCounts
}

// Deps is everything Run needs.
type Deps struct {
	Notifier    Notifier
	Diagnostics Diagnostics
	Input       io.Reader
	Interval    time.Duration
	MaxLine     int             // the effective maximum message size S
	OnCommit    func(total int) // optional test hook: called after each committed line
}

// Result is the outcome of a run.
type Result struct {
	ExitCode int
	Snapshot report.Snapshot
}

// ExitCode is the process status: 1 if any message or line failed, else 0.
func ExitCode(failures uint64) int {
	if failures > 0 {
		return 1
	}
	return 0
}

// loop is the state Run owns.
type loop struct {
	d                                                   Deps
	pending                                             [][]byte
	committedLines                                      int // lines committed so far (for OnCommit)
	budget                                              int // P: the bytes pending input may hold
	committed, reserved                                 int // charged against P: pending lines, and the outstanding credit
	creditOut                                           bool
	inputDone                                           bool
	admitted                                            uint64
	notSubmitted, tooLarge, invalidEncoding, readErrors uint64
	credits                                             chan struct{}
	sched                                               *schedule.Scheduler
	closeStarted                                        bool
	closeResult                                         chan error
}

// Run runs the event loop until the input has ended, every line has been
// submitted, and the client's Close has returned.
func Run(d Deps) Result {
	start := time.Now() // D22: ticks are anchored here
	l := &loop{d: d, budget: pendingBudget(d.MaxLine), credits: make(chan struct{}, 1), closeResult: make(chan error, 1)}
	l.sched = schedule.NewScheduler(start, d.Interval)
	events, stop := make(chan input.Event), make(chan struct{})
	defer close(stop) // releases the reader if it is waiting; never joined
	go input.Run(input.NewLineReader(d.Input, d.MaxLine), l.credits, events, stop)
	l.maybeGrantCredit()

	for {
		var eventsC <-chan input.Event
		if l.creditOut {
			eventsC = events
		}
		var tickC <-chan time.Time
		var closeC <-chan error
		if l.closeStarted {
			closeC = l.closeResult
		} else {
			tickC = l.sched.C()
		}
		select {
		case ev := <-eventsC:
			l.commit(ev)
		case <-tickC:
			l.sched.Begin()
			l.runTick()
			for l.sched.Complete(time.Now()) {
				l.runTick()
			}
		case <-closeC:
			// Close's result decides the drain status once signals exist
			// (ticket 16); a natural close has no deadline and completes.
			return l.finish()
		}
		l.maybeGrantCredit()
		l.maybeStartNaturalClose()
	}
}

// pendingBudget is P = max(1 MiB, S + 64) (AD7): room for at least one line
// of S bytes.
func pendingBudget(maxLine int) int { return max(1<<20, lineCost(maxLine)) }

// lineCost is what a pending line of n bytes is charged against P: its bytes
// and 64 for its bookkeeping.
func lineCost(n int) int { return n + 64 }

// maybeGrantCredit lets the reader produce one more record, if P has room
// for a line of S bytes; the credit reserves that room until the record is
// committed.
func (l *loop) maybeGrantCredit() {
	if !l.inputDone && !l.creditOut && l.budget-l.committed-l.reserved >= lineCost(l.d.MaxLine) {
		l.reserved = lineCost(l.d.MaxLine)
		l.credits <- struct{}{} // capacity 1, at most one outstanding
		l.creditOut = true
	}
}

// commit takes ownership of one input event.
func (l *loop) commit(ev input.Event) {
	l.creditOut, l.reserved = false, 0
	switch ev.Kind {
	case input.KindLine:
		l.pending = append(l.pending, ev.Line)
		l.committed += lineCost(len(ev.Line))
		l.committedLines++
		if l.d.OnCommit != nil {
			l.d.OnCommit(l.committedLines)
		}
	case input.KindTooLarge:
		l.offerTooLarge(ev.Excerpt, ev.Length)
	case input.KindInvalidEncoding:
		l.invalidEncoding++
		rec := report.NewRecord(report.InvalidEncoding, ev.Excerpt, "")
		rec.Length, rec.Offset = ev.Length, ev.InvalidOffset
		l.d.Diagnostics.Offer(rec)
	case input.KindReadError:
		l.readErrors++
		rec := report.NewRecord(report.ReadError, nil, ev.Err.Error())
		rec.PartialLineDiscarded = ev.PartialLineDiscarded
		l.d.Diagnostics.Offer(rec)
		l.inputDone = true
	case input.KindEOF:
		l.inputDone = true
	}
}

// offerTooLarge counts a line of length n that is too large and offers its
// record, with the line's excerpt.
func (l *loop) offerTooLarge(excerpt []byte, n int64) {
	l.tooLarge++
	rec := report.NewRecord(report.TooLarge, excerpt, "")
	rec.Length, rec.Max = n, l.d.MaxLine
	l.d.Diagnostics.Offer(rec)
}

// runTick submits a snapshot of the pending lines, one Notify call each,
// stopping at the first queue-full refusal (the refused line stays first).
func (l *loop) runTick() {
	n := len(l.pending)
	for range n {
		err := l.d.Notifier.Notify(l.pending[0])
		switch {
		case err == nil:
			l.admitted++
		case errors.Is(err, notifier.ErrQueueFull):
			return
		case errors.Is(err, notifier.ErrMessageTooLarge):
			l.offerTooLarge(l.pending[0], int64(len(l.pending[0]))) // defensive: the reader enforces the limit first
		default: // ErrClosed or anything else (defensive): never retried
			l.notSubmitted++
		}
		l.committed -= lineCost(len(l.pending[0]))
		l.pending[0] = nil
		l.pending = l.pending[1:]
	}
}

// maybeStartNaturalClose closes the client once the input has ended and every line
// was submitted. There is exactly one Close per run.
func (l *loop) maybeStartNaturalClose() {
	if l.inputDone && len(l.pending) == 0 && !l.closeStarted {
		l.closeStarted = true
		l.sched.Stop()
		go func() { l.closeResult <- l.d.Notifier.Close(context.Background()) }()
	}
}

func (l *loop) finish() Result {
	dc := l.d.Diagnostics.DeliveryCounts()
	failures := dc.Cat1 + dc.Cat2 + dc.NotAttempted + l.tooLarge + l.invalidEncoding + l.notSubmitted + l.readErrors
	return Result{
		ExitCode: ExitCode(failures),
		Snapshot: report.Snapshot{
			Admitted: l.admitted, TooLarge: l.tooLarge, InvalidEncoding: l.invalidEncoding, NotSubmitted: l.notSubmitted, ReadErrors: l.readErrors,
			FinalizeStart: time.Now(),
		},
	}
}
