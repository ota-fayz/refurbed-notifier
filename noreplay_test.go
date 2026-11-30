package notifier_test

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// noReplayCase sends an optional warm-up and then one target message that
// the receiver answers with reply. It returns once the target has failed and
// a further T has passed, so a resend would have been seen.
func noReplayCase(t *testing.T, reply h2Reply, payload string, warm bool) (*env, *h2Receiver) {
	t.Helper()
	first := 0
	if warm {
		first = 1
	}
	h := &h2Receiver{reply: func(n int) h2Reply {
		if n <= first {
			return h2OK // the warm-up
		}
		return reply
	}}
	e := newEnvH2Raw(t, notifier.Config{}, h)
	if warm {
		mustNotify(t, e.client, []byte("warm-up"))
		synctest.Wait()
		if e.outcomes.Count(notifier.OutcomeDelivered) != 1 {
			t.Errorf("warm-up not delivered")
		}
	}
	mustNotify(t, e.client, []byte(payload))
	waitOutResends()
	return e, h
}

// waitOutResends lets a full attempt timeout pass after the current activity
// settles, so any resend the transport would make has happened.
func waitOutResends() {
	synctest.Wait()
	time.Sleep(h2Timeout)
	synctest.Wait()
}

// closeAndAssertOneFailedRequest closes the client, then checks that the
// receiver saw wantHeaders request HEADERS in total (the target exactly once),
// that no new connection was dialled for a resend, and that the target failed
// once as category 2.
func closeAndAssertOneFailedRequest(t *testing.T, e *env, h *h2Receiver, wantHeaders int) {
	t.Helper()
	e.closeClient(t) // first, so a failed assertion still ends the bubble cleanly
	if got := h.Headers(); got != wantHeaders {
		t.Errorf("receiver saw %d request HEADERS, want %d (the target exactly once)", got, wantHeaders)
	}
	if got := e.net.Total(); got != 1 {
		t.Errorf("dials = %d, want 1 (no new connection for a resend)", got)
	}
	if fs := e.failed.All(); len(fs) != 1 || !isCategory2(fs[0].Cause()) {
		t.Errorf("handler got %v, want one category-2 failure for the target", fs)
	}
}

// headersFor is the expected request HEADERS count: the target, plus the
// warm-up when there is one.
func headersFor(warm bool) int {
	if warm {
		return 2
	}
	return 1
}

// LIB-F6e, D3 (F2 regression): the receiver reads the whole request and then
// resets the stream with PROTOCOL_ERROR. With a replayable body, Go 1.26
// would resend without limit; with the one-shot body nothing is resent.
func TestNoReplay_HTTP2ProtocolErrorAfterBody(t *testing.T) {
	for _, payload := range []string{"", "payload"} {
		for _, warm := range []bool{false, true} {
			t.Run(fmt.Sprintf("len=%d/warm=%v", len(payload), warm), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					e, h := noReplayCase(t, h2RSTProtocol, payload, warm)
					closeAndAssertOneFailedRequest(t, e, h, headersFor(warm))
				})
			})
		}
	}
}

// LIB-F6e, D3: REFUSED_STREAM, or a GOAWAY whose last-stream-ID is below the
// message's stream, after the body was read: one request, one category-2
// failure, no resend within T.
func TestNoReplay_HTTP2RefusedStreamAfterBody(t *testing.T) {
	for name, reply := range map[string]h2Reply{"REFUSED_STREAM": h2RSTRefused, "GOAWAY below the stream": h2GoAwayBelow} {
		for _, warm := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/warm=%v", name, warm), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					e, h := noReplayCase(t, reply, "payload", warm)
					closeAndAssertOneFailedRequest(t, e, h, headersFor(warm))
				})
			})
		}
	}
}

// D3 clarification, point 3: the only retry left is one Go takes before any
// body byte is read. A GOAWAY(0) on an idle pooled connection makes it
// unusable; the next message is delivered exactly once, on a new connection,
// and the old one never sees it (whether Go skips it in the pool or retries
// with errClientConnUnusable). C = 2, because on Go 1.26 a connection that
// receives GOAWAY while idle keeps its slot until IdleConnTimeout (the
// accepted OQ-8 trade-off, ticket 02 F7).
func TestTransportRetry_OnlyUnconsumedBody(t *testing.T) {
	t.Run("unusable before the request: delivered once", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := &h2Receiver{}
			e := newEnvH2Raw(t, notifier.Config{MaxConcurrency: 2}, h)
			mustNotify(t, e.client, []byte("first"))
			synctest.Wait()
			h.GoAway(0, 0)
			synctest.Wait() // the client has processed the GOAWAY
			mustNotify(t, e.client, []byte("second"))
			e.closeClient(t)
			if got := e.outcomes.Count(notifier.OutcomeDelivered); got != 2 || len(e.failed.All()) != 0 {
				t.Errorf("delivered = %d, failures = %v; want both delivered", got, e.failed.All())
			}
			if got := h.ConnHeaders(); len(got) != 2 || got[0] != 1 || got[1] != 1 {
				t.Errorf("request HEADERS per connection = %v, want [1 1] (second only on the new connection)", got)
			}
		})
	})
	t.Run("body partly consumed: no second request", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := &h2Receiver{rstOnPartial: true}
			e := newEnvH2Raw(t, notifier.Config{}, h)
			mustNotify(t, e.client, []byte(strings.Repeat("b", 32<<10))) // more than one DATA frame
			waitOutResends()
			closeAndAssertOneFailedRequest(t, e, h, 1)
		})
	})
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

// LIB-F6e: against receivers that fail every request, each admitted message
// produces exactly one POST and one handler call, never a second POST.
func TestOneAttemptPerAdmission(t *testing.T) {
	const N = 12
	t.Run("500", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEnv(t, notifier.Config{MaxConcurrency: 3}, always500())
			for i := range N {
				mustNotify(t, e.client, fmt.Appendf(nil, "m%02d", i))
			}
			e.closeClient(t)
			assertOnePostEach(t, requestBodies(e.recv.Requests()), failureMessages(e.failed.All()), N)
		})
	})
	t.Run("reset after reading the request", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var mu sync.Mutex
			var bodies []string
			e := newEnvWith(t, notifier.Config{MaxConcurrency: 3}, func(m *memnet) {
				serveRaw(t, m, func(c net.Conn) {
					defer c.Close() // reset: close without any response
					req, err := http.ReadRequest(bufio.NewReader(c))
					if err != nil {
						return
					}
					b, _ := io.ReadAll(req.Body)
					mu.Lock()
					bodies = append(bodies, string(b))
					mu.Unlock()
				})
			})
			for i := range N {
				mustNotify(t, e.client, fmt.Appendf(nil, "m%02d", i))
			}
			e.closeClient(t)
			mu.Lock()
			defer mu.Unlock()
			slices.Sort(bodies)
			assertOnePostEach(t, bodies, failureMessages(e.failed.All()), N)
			for _, f := range e.failed.All() {
				if !isCategory2(f.Cause()) {
					t.Errorf("%q: cause %v is not category 2", f.Message(), f.Cause())
				}
			}
		})
	})
}

// assertOnePostEach checks requests == admitted == handler calls, message by
// message (both slices sorted).
func assertOnePostEach(t *testing.T, posts, handled []string, n int) {
	t.Helper()
	var want []string
	for i := range n {
		want = append(want, fmt.Sprintf("m%02d", i))
	}
	if !slices.Equal(posts, want) {
		t.Errorf("POSTs seen = %q, want each admitted message exactly once: %q", posts, want)
	}
	if !slices.Equal(handled, want) {
		t.Errorf("handler calls = %q, want each admitted message exactly once", handled)
	}
}

// D3 clarification (spec §5.11): with a one-shot body, a reused HTTP/1
// connection that fails before writing a byte is not retried. The message is
// one category-2 failure; the receiver never sees it, and no second
// connection is dialled for it. (The accepted cost of F2.)
func TestHTTP1_ReusedConnPreWriteFailureIsCat2(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, notifier.Config{MaxConcurrency: 1}, &receiver{})
		mustNotify(t, e.client, []byte("first"))
		synctest.Wait() // delivered; its connection is idle in the pool
		if e.outcomes.Count(notifier.OutcomeDelivered) != 1 || e.net.Total() != 1 {
			t.Fatalf("setup: delivered=%d dials=%d, want 1 and 1", e.outcomes.Count(notifier.OutcomeDelivered), e.net.Total())
		}

		e.net.FailNextWrite(0) // the pooled connection that delivered "first"
		mustNotify(t, e.client, []byte("second"))
		e.closeClient(t)

		fs := e.failed.All()
		if len(fs) != 1 || string(fs[0].Message()) != "second" || !isCategory2(fs[0].Cause()) {
			t.Fatalf("handler got %v, want one category-2 failure for %q", fs, "second")
		}
		if got := requestBodies(e.recv.Requests()); !slices.Equal(got, []string{"first"}) {
			t.Errorf("receiver saw %q, want only %q", got, "first")
		}
		if n := e.net.Total(); n != 1 {
			t.Errorf("dials = %d, want 1 (no new connection for the failed message)", n)
		}
	})
}
