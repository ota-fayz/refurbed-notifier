package notifier_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

func slowReceiver(d time.Duration) *receiver {
	return &receiver{respond: func(w http.ResponseWriter, r *http.Request) { time.Sleep(d) }}
}

// LIB-L2: with a healthy receiver and a non-expiring context, Close returns
// nil only after every admitted message was delivered (D6).
func TestClose_FullDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const n, C, d = 10, 2, 100 * time.Millisecond
		// One message takes 20·d, so one worker exits while the other is still
		// busy: a Close that returned when the first worker exited is visible.
		rv := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Length") == "4" { // "slow"
				time.Sleep(20 * d)
				return
			}
			time.Sleep(d)
		}}
		e := newEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: n}, rv)
		mustNotify(t, e.client, []byte("slow"))
		for i := range n - 1 {
			mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
		}
		start := time.Now()
		closed := make(chan error, 1)
		go func() { closed <- e.client.Close(context.Background()) }()

		time.Sleep(d) // part-way through the drain
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatalf("Close returned %v after %v with %d of %d delivered", err, time.Since(start), e.outcomes.Count(notifier.OutcomeDelivered), n)
		default:
		}
		if err := <-closed; err != nil {
			t.Fatalf("Close = %v, want nil", err)
		}
		if got := e.outcomes.Count(notifier.OutcomeDelivered); got != n {
			t.Errorf("delivered when Close returned = %d, want %d", got, n)
		}
		if got := len(e.recv.Requests()); got != n {
			t.Errorf("receiver saw %d requests, want %d", got, n)
		}
		// Worker A spends 20·d on "slow" while worker B delivers the other 9
		// and exits at 9·d; the drain ends when A finishes, at 20·d.
		if want := 20 * d; time.Since(start) != want {
			t.Errorf("drain took %v of fake time, want %v", time.Since(start), want)
		}
		if err := e.client.Notify([]byte("late")); !errors.Is(err, notifier.ErrClosed) {
			t.Errorf("Notify after Close = %v, want ErrClosed", err)
		}
		e.closeClient(t) // a repeated Close returns the same nil result
	})
}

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
