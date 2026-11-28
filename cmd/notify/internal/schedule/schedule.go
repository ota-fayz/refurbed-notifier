// Package schedule runs anchored ticks (spec §4.12): the k-th tick is due at
// start + k·interval, whatever happened before it.
package schedule

import "time"

// FirstBoundaryAfter returns the smallest start + k·interval, k ≥ 1, that is
// strictly after t.
func FirstBoundaryAfter(start time.Time, interval time.Duration, t time.Time) time.Time {
	k := t.Sub(start)/interval + 1
	if k < 1 {
		k = 1
	}
	return start.Add(k * interval)
}

// Scheduler fires at start + I, start + 2I, ... using one timer. A tick that
// overruns one or more boundaries is followed by exactly one coalesced tick.
type Scheduler struct {
	start    time.Time
	interval time.Duration
	next     time.Time
	timer    *time.Timer
}

// NewScheduler arms the first tick for start + interval.
func NewScheduler(start time.Time, interval time.Duration) *Scheduler {
	return &Scheduler{start: start, interval: interval, next: start.Add(interval), timer: time.NewTimer(interval)}
}

// C delivers a value when a tick is due.
func (s *Scheduler) C() <-chan time.Time { return s.timer.C }

// Begin records that the timer fired and a tick starts.
func (s *Scheduler) Begin() { s.next = s.next.Add(s.interval) }

// Complete records that a tick ended at now. It returns true if a boundary
// is already due (including exactly now): the caller then runs one coalesced
// tick at once and calls Complete again. Otherwise it arms the timer for the
// next boundary and returns false.
func (s *Scheduler) Complete(now time.Time) bool {
	if !now.Before(s.next) {
		s.next = FirstBoundaryAfter(s.start, s.interval, now)
		return true
	}
	s.timer.Reset(s.next.Sub(now))
	return false
}

// Stop stops the timer; no further tick fires.
func (s *Scheduler) Stop() { s.timer.Stop() }
