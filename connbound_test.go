package notifier_test

import (
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// LIB-N4, OQ-8: with the registry's C-slot semaphore, open sockets plus dials
// in progress never exceed C, on HTTP/1 and on HTTP/2, also when the receiver
// retires a connection after every response (Connection: close: HTTP/1
// closes it, Go's HTTP/2 server sends GOAWAY) or when a low HTTP/2 stream
// limit refuses streams. 2C is never asserted: it was an observation without
// the semaphore, not a bound.
//
// The peak is measured at the base dialer (memnet): a dial in progress there
// is exactly a registry reservation, because the registry holds the slot
// across that call. RegistryStats is also checked at every quiescent point:
// tokens never exceed C and always equal tracked connections plus dials.
func TestConnectionBound(t *testing.T) {
	type variant struct {
		name  string
		build func(t *testing.T, cfg notifier.Config, b receiverBehaviour) *env
	}
	variants := []variant{{"HTTP1", func(t *testing.T, cfg notifier.Config, b receiverBehaviour) *env {
		return newEnv(t, cfg, behaving(b))
	}}}
	for _, limit := range []int{1, 2, 100} {
		variants = append(variants, variant{fmt.Sprintf("HTTP2/limit=%d", limit), func(t *testing.T, cfg notifier.Config, b receiverBehaviour) *env {
			return newEnvHTTPS(t, cfg, behaving(b), streamLimit(limit))
		}})
	}
	for _, v := range variants {
		for _, C := range []int{1, 2, 4, 16} {
			for _, b := range []receiverBehaviour{fast, slow, hanging, closePerResponse} {
				perWorker := []int{25, 100} // N and 4N
				if b == hanging {
					perWorker = []int{5, 20} // each round of hanging attempts takes T
				}
				for _, k := range perWorker {
					t.Run(fmt.Sprintf("%s/C=%d/%s/N=%d", v.name, C, b, k*C), func(t *testing.T) {
						synctest.Test(t, func(t *testing.T) {
							n := k * C
							e := v.build(t, notifier.Config{MaxConcurrency: C, RequestTimeout: attemptTimeout, QueueCapacity: n}, b)
							for i := range n {
								mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
							}
							for e.outcomes.Total() < n {
								synctest.Wait()
								if conns, dials, tokens := e.client.RegistryStats(); tokens > C || tokens != conns+dials {
									e.closeClient(t)
									t.Fatalf("registry (conns %d, dials %d, tokens %d): want tokens ≤ C = %d and tokens = conns + dials", conns, dials, tokens, C)
								}
								time.Sleep(100 * time.Millisecond)
							}
							e.closeClient(t)
							if open, combined := e.net.Peaks(); combined > C {
								t.Errorf("peak sockets = %d, peak sockets + dials = %d; want ≤ C = %d", open, combined, C)
							}
							if b == closePerResponse && e.net.Total() < 2 {
								t.Errorf("%d dials, want several: Connection: close should retire connections", e.net.Total())
							}
						})
					})
				}
			}
		}
	}
}
