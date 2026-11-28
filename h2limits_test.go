package notifier_test

import (
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// h2Behaviour is how an HTTP/2 test receiver handles a request.
type h2Behaviour string

const (
	fast             h2Behaviour = "fast"               // answers at once
	slow             h2Behaviour = "slow"               // answers after 50 ms
	hanging          h2Behaviour = "hanging"            // never answers; the attempt ends at T
	closePerResponse h2Behaviour = "close-per-response" // answers, then retires the connection
)

// behaving returns a receiver with that behaviour. The receiver records
// every request it processes (bodies, in arrival order).
func behaving(b h2Behaviour) *receiver {
	return &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
		switch b {
		case slow:
			time.Sleep(50 * time.Millisecond)
		case hanging:
			<-r.Context().Done()
			panic(http.ErrAbortHandler) // harness rule 5
		case closePerResponse:
			w.Header().Set("Connection", "close") // Go's HTTP/2 server then sends GOAWAY
		}
	}}
}

func streamLimit(n int) func(*http.Server) {
	return func(s *http.Server) { s.HTTP2 = &http.HTTP2Config{MaxConcurrentStreams: n} }
}

// processedCounts counts how often the receiver processed each payload.
func processedCounts(e *env) map[string]int {
	out := map[string]int{}
	for _, r := range e.recv.Requests() {
		out[string(r.Body)]++
	}
	return out
}

// OQ-7 decision (LIB-F6e, LIB-F6b, LIB-L4): against an HTTP/2 receiver
// whose concurrent-stream limit is below C, refusals are category 2 and
// never retried, no message is processed twice, and accounting is exact.
// Neither the number of refusals nor success is asserted: zero failures is a
// valid outcome. The hanging variant gives category-2 failures after
// processing, which is why category 2 is not "safe to resubmit"; that count
// is logged, not asserted.
func TestHTTP2StreamLimit_UnconfirmedNeverDuplicated(t *testing.T) {
	for _, b := range []h2Behaviour{slow, hanging} {
		for _, limit := range []int{1, 2} {
			for _, C := range []int{1, 2, 4, 16} {
				t.Run(fmt.Sprintf("%s/limit=%d/C=%d", b, limit, C), func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						e := newEnvHTTPS(t, notifier.Config{MaxConcurrency: C, RequestTimeout: h2Timeout}, behaving(b), streamLimit(limit))
						n := 10 * C
						for i := range n {
							mustNotify(t, e.client, fmt.Appendf(nil, "msg-%03d", i))
						}
						e.closeClient(t)

						processed := processedCounts(e)
						for payload, k := range processed {
							if k > 1 {
								t.Errorf("%s processed %d times, want at most once", payload, k)
							}
						}
						failed := map[string]bool{}
						for _, f := range e.failed.All() {
							if !isCategory2(f.Cause()) {
								t.Errorf("%s: cause %v, want category 2", f.Message(), f.Cause())
							}
							if failed[string(f.Message())] {
								t.Errorf("%s reported twice", f.Message())
							}
							failed[string(f.Message())] = true
						}
						delivered := e.outcomes.Count(notifier.OutcomeDelivered)
						if delivered+len(failed) != n || e.outcomes.Total() != n {
							t.Errorf("delivered %d + failed %d (outcomes %d), want exactly %d", delivered, len(failed), e.outcomes.Total(), n)
						}
						for i := range n {
							if payload := fmt.Sprintf("msg-%03d", i); !failed[payload] && processed[payload] != 1 {
								t.Errorf("%s delivered but processed %d times", payload, processed[payload])
							}
						}
						processedButFailed := 0
						for payload := range failed {
							processedButFailed += processed[payload]
						}
						t.Logf("%s, limit %d, C = %d: %d delivered, %d category 2, of which %d had been processed",
							b, limit, C, delivered, len(failed), processedButFailed)
					})
				})
			}
		}
	}
}

// LIB-N4, OQ-8 (HTTP/2 variants; the HTTP/1 variants come with ticket 05):
// with the registry's C-slot semaphore, open sockets plus dials in progress
// never exceed C, also when a low stream limit or Connection: close makes Go
// retire HTTP/2 connections. 2C is never asserted: it was an observation
// without the semaphore, not a bound.
//
// The peak is measured at the base dialer (memnet): a dial in progress there
// is exactly a registry reservation, because the registry holds the slot
// across that call. RegistryStats is also checked at every quiescent point:
// tokens never exceed C and always equal tracked connections plus dials.
func TestConnectionBound(t *testing.T) {
	for _, limit := range []int{1, 2, 100} {
		for _, C := range []int{1, 2, 4, 16} {
			for _, b := range []h2Behaviour{fast, slow, hanging, closePerResponse} {
				perWorker := []int{25, 100} // N and 4N
				if b == hanging {
					perWorker = []int{5, 20} // each round of hanging attempts takes T
				}
				for _, k := range perWorker {
					t.Run(fmt.Sprintf("HTTP2/limit=%d/C=%d/%s/N=%d", limit, C, b, k*C), func(t *testing.T) {
						synctest.Test(t, func(t *testing.T) {
							e := newEnvHTTPS(t, notifier.Config{MaxConcurrency: C, RequestTimeout: h2Timeout, QueueCapacity: k * C},
								behaving(b), streamLimit(limit))
							n := k * C
							for i := range n {
								mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
							}
							for e.outcomes.Total() < n {
								synctest.Wait()
								if conns, dials, tokens := e.client.RegistryStats(); tokens > C || tokens != conns+dials {
									t.Fatalf("registry (conns %d, dials %d, tokens %d): want tokens ≤ C = %d and tokens = conns + dials", conns, dials, tokens, C)
								}
								time.Sleep(100 * time.Millisecond)
							}
							e.closeClient(t)
							if open, combined := e.net.Peaks(); combined > C {
								t.Errorf("peak sockets = %d, peak sockets + dials = %d; want ≤ C = %d", open, combined, C)
							}
						})
					})
				}
			}
		}
	}
}
