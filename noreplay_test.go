package notifier_test

import (
	"crypto/tls"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

const h2Timeout = 5 * time.Second

// newEnvH2Raw builds an HTTPS client against a raw HTTP/2 receiver.
func newEnvH2Raw(t *testing.T, cfg notifier.Config, h *h2Receiver) *env {
	t.Helper()
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = h2Timeout
	}
	return newEnvTLS(t, cfg, func(m *memnet, cert tls.Certificate) { h.serve(t, m, cert) })
}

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
