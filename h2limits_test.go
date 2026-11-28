package notifier_test

import (
	"fmt"
	"testing"
	"testing/synctest"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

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
	for _, b := range []receiverBehaviour{slow, hanging} {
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
