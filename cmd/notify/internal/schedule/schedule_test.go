package schedule

import (
	"testing"
	"time"
)

// EXE-T3 (D22, spec §4.12): the next tick is the first anchored boundary
// start + k·I (k ≥ 1) strictly after a given time. A time exactly on a
// boundary is past it, so the answer is the boundary after.
func TestFirstBoundaryAfter(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	const I = time.Second
	at := func(d time.Duration) time.Time { return start.Add(d) }

	cases := []struct {
		name     string
		interval time.Duration
		t        time.Duration // since start
		want     time.Duration // since start
	}{
		{"at start", I, 0, I},
		{"before the first boundary", I, 300 * time.Millisecond, I},
		{"just before a boundary", I, 2*I - time.Nanosecond, 2 * I},
		{"exactly on the first boundary", I, I, 2 * I},
		{"exactly on a later boundary", I, 3 * I, 4 * I},
		{"just after a boundary", I, 2*I + time.Nanosecond, 3 * I},
		{"many missed boundaries (spec worked example)", I, 4*I + I/2, 5 * I},
		{"far behind: a thousand missed", I, 1000*I + 1, 1001 * I},
		{"repeated overrun: a coalesced tick ends past 5I", I, 5*I + 700*time.Millisecond, 6 * I},
		{"repeated overrun: and again exactly on 6I", I, 6 * I, 7 * I},
		{"interval not a whole second", 1500 * time.Millisecond, 4 * time.Second, 4500 * time.Millisecond},
		{"interval not a whole second, exact", 1500 * time.Millisecond, 4500 * time.Millisecond, 6 * time.Second},
		{"before start (clamped to k = 1)", I, -3 * I, I},
		{"just before start (clamped to k = 1)", I, -time.Nanosecond, I},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := FirstBoundaryAfter(start, c.interval, at(c.t)); !got.Equal(at(c.want)) {
				t.Errorf("FirstBoundaryAfter(start, %v, start%+v) = start%+v, want start%+v",
					c.interval, c.t, got.Sub(start), c.want)
			}
		})
	}
}
