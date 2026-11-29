// Package app is the executable's event loop (spec §4.13): it reads lines,
// submits them at anchored ticks, and closes the client after the input
// ends or on the first shutdown signal. The loop goroutine owns all of its
// state.
package app

import (
	"context"
	"errors"
	"io"
	"os"
	"syscall"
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
	Signals     <-chan os.Signal // SIGINT and SIGTERM; capacity 2 in production
	Interval    time.Duration
	Grace       time.Duration   // G: how long the drain may run after the first signal
	MaxLine     int             // the effective maximum message size S
	OnCommit    func(total int) // optional test hook: called after each committed line
}

// Result is the outcome of a run.
type Result struct {
	ExitCode int
	Snapshot report.Snapshot
}

// ExitCode is the process status (D20, D24): the first shutdown signal
// decides it (SIGINT 130, SIGTERM 143); otherwise 1 if any message or line
// failed, else 0.
func ExitCode(first os.Signal, failures uint64) int {
	switch first {
	case syscall.SIGINT:
		return 130
	case syscall.SIGTERM:
		return 143
	}
	if failures > 0 {
		return 1
	}
	return 0
}

// The causes with which the shutdown context is cancelled (AD9 §2).
var (
	errGraceExpired = errors.New("grace period expired")
	errSecondSignal = errors.New("second signal")
)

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

	// Shutdown (D18, D24, D28).
	stop           chan struct{} // closed when input stops: releases the reader
	stopping       bool          // input has stopped: no more lines, no more Notify
	firstSignal    os.Signal     // nil until the first SIGINT or SIGTERM
	signalCount    int           // shutdown signals received
	closeReturned  bool          // Close has returned: signals now only record the first
	graceTimer     *time.Timer   // armed by the first signal
	shutdownCtx    context.Context
	cancelShutdown context.CancelCauseFunc
}

// Run runs the event loop until the input has ended, every line has been
// submitted, and the client's Close has returned.
func Run(d Deps) Result {
	start := time.Now() // D22: ticks are anchored here
	l := &loop{
		d: d, budget: pendingBudget(d.MaxLine), credits: make(chan struct{}, 1), closeResult: make(chan error, 1),
		stop: make(chan struct{}),
	}
	l.shutdownCtx, l.cancelShutdown = context.WithCancelCause(context.Background())
	defer l.cancelShutdown(nil)
	l.sched = schedule.NewScheduler(start, d.Interval)
	events := make(chan input.Event)
	defer l.stopInput() // releases the reader if it is waiting; never joined
	go input.Run(input.NewLineReader(d.Input, d.MaxLine), l.credits, events, l.stop)
	l.maybeGrantCredit()

	for {
		var eventsC <-chan input.Event
		if l.creditOut && !l.stopping {
			eventsC = events
		}
		var tickC <-chan time.Time
		if !l.stopping && !l.closeStarted {
			tickC = l.sched.C()
		}
		var closeC <-chan error
		if l.closeStarted {
			closeC = l.closeResult
		}
		var graceC <-chan time.Time
		if l.graceTimer != nil {
			graceC = l.graceTimer.C
		}
		select {
		case ev := <-eventsC:
			l.commit(ev)
		case <-tickC:
			l.sched.Begin()
			l.runTick()
			for !l.stopping && l.sched.Complete(time.Now()) {
				l.runTick()
			}
		case s := <-l.d.Signals:
			l.onSignal(s)
		case <-graceC:
			l.cancelShutdown(errGraceExpired)
		case err := <-closeC:
			return l.finish(err)
		}
		l.maybeGrantCredit()
		l.maybeStartNaturalClose()
	}
}

// stopInput releases the reader, once: it exits instead of handing over
// another event, whether it waits for a credit, in a Read, or to hand over.
func (l *loop) stopInput() {
	select {
	case <-l.stop:
	default:
		close(l.stop)
	}
}

// onSignal handles one SIGINT or SIGTERM (D18, D24). The first stops input,
// counts the pending lines as not submitted, starts Close if the natural
// drain has not, and gives that drain the grace period G. The second
// interrupts the drain at once. Later ones are ignored. Once Close has
// returned, a signal only records the first signal's type (AD9 §2).
func (l *loop) onSignal(s os.Signal) {
	l.signalCount++
	if l.closeReturned {
		if l.firstSignal == nil {
			l.firstSignal = s
		}
		return
	}
	switch l.signalCount {
	case 1:
		l.firstSignal = s
		l.stopping = true
		l.stopInput()
		l.sched.Stop()
		if n := len(l.pending); n > 0 {
			l.notSubmitted += uint64(n)
			rec := report.NewRecord(report.NotSubmitted, nil, "")
			rec.Count = n
			l.d.Diagnostics.Offer(rec)
		}
		clear(l.pending)
		l.pending = l.pending[:0]
		l.committed, l.reserved, l.creditOut = 0, 0, false
		if !l.closeStarted {
			l.startClose()
		}
		if l.d.Grace == 0 {
			l.cancelShutdown(errGraceExpired)
		} else {
			l.graceTimer = time.NewTimer(l.d.Grace)
		}
	case 2:
		l.cancelShutdown(errSecondSignal)
		l.stopGraceTimer()
	}
}

// takeSignal handles one signal that has already arrived, if any, and
// reports whether there was one.
func (l *loop) takeSignal() bool {
	select {
	case s := <-l.d.Signals:
		l.onSignal(s)
		return true
	default:
		return false
	}
}

// stopGraceTimer disarms the grace timer, if armed.
func (l *loop) stopGraceTimer() {
	if l.graceTimer != nil {
		l.graceTimer.Stop()
		l.graceTimer = nil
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
	if !l.stopping && !l.inputDone && !l.creditOut && l.budget-l.committed-l.reserved >= lineCost(l.d.MaxLine) {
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
// Before each call it handles a signal that has arrived; once input has
// stopped, it makes no further call.
func (l *loop) runTick() {
	n := len(l.pending)
	for range n {
		if l.takeSignal(); l.stopping {
			return // the remaining lines were counted as not submitted
		}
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

// maybeStartNaturalClose closes the client once the input has ended and
// every line was submitted, unless a signal already did (D17, EXE-T5).
func (l *loop) maybeStartNaturalClose() {
	if l.inputDone && len(l.pending) == 0 && !l.stopping && !l.closeStarted {
		l.startClose()
	}
}

// startClose starts the run's one Close (AD9 §3). Its context has no
// deadline: only the grace timer or a second signal cancels it.
func (l *loop) startClose() {
	l.closeStarted = true
	l.sched.Stop()
	go func() { l.closeResult <- l.d.Notifier.Close(l.shutdownCtx) }()
}

// finish is the run-completion protocol (AD9 §2): Close has returned, so the
// signals still queued only record the first type; then the exit inputs are
// fixed.
func (l *loop) finish(closeErr error) Result {
	l.stopGraceTimer()
	l.closeReturned = true
	for l.takeSignal() {
	}
	interrupted := errors.Is(closeErr, notifier.ErrInterrupted)
	var cause string
	if interrupted {
		switch c := context.Cause(l.shutdownCtx); {
		case errors.Is(c, errGraceExpired), errors.Is(c, errSecondSignal):
			cause = c.Error()
		}
	}
	dc := l.d.Diagnostics.DeliveryCounts()
	failures := dc.Cat1 + dc.Cat2 + dc.NotAttempted + l.tooLarge + l.invalidEncoding + l.notSubmitted + l.readErrors
	return Result{
		ExitCode: ExitCode(l.firstSignal, failures),
		Snapshot: report.Snapshot{
			Admitted: l.admitted, TooLarge: l.tooLarge, InvalidEncoding: l.invalidEncoding, NotSubmitted: l.notSubmitted, ReadErrors: l.readErrors,
			Signal: l.firstSignal, Interrupted: interrupted, Cause: cause,
			FinalizeStart: time.Now(),
		},
	}
}
