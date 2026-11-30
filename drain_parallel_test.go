package notifier_test

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// LIB-N5: with per-request latency d, requests run in parallel: more than one
// is in flight, and N messages take ⌈N/C⌉·d rather than N·d.
func TestParallelDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const n, C, d = 16, 4, 100 * time.Millisecond
		e := newEnv(t, notifier.Config{MaxConcurrency: C}, slowReceiver(d))
		start := time.Now()
		for i := range n {
			mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
		}
		e.closeClient(t)
		elapsed := time.Since(start)

		if got := e.recv.MaxInFlight(); got <= 1 || got > C {
			t.Errorf("max in flight = %d, want between 2 and %d", got, C)
		}
		if want := ((n + C - 1) / C) * d; elapsed != want {
			t.Errorf("elapsed = %v, want ⌈N/C⌉·d = %v (N·d would be %v)", elapsed, want, n*d)
		}
		if got := e.outcomes.Count(notifier.OutcomeDelivered); got != n {
			t.Errorf("delivered = %d, want %d", got, n)
		}
	})
}
