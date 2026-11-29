package notifier_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// headerSized answers with status and one header value of n bytes.
func headerSized(status, n int) *receiver {
	return &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Big", strings.Repeat("h", n))
		w.WriteHeader(status)
		io.WriteString(w, "ok")
	}}
}

// LIB-X2 (OQ-4): response headers above MaxResponseHeaderBytes (64 KiB) end
// the attempt as category 2 with no panic, on HTTP/1 and on HTTP/2 over TLS.
// Headers well below the limit are classified by status. The exact boundary
// is not asserted (HTTP/2 counts header-list units with padding; spike S4).
func TestOversizedResponseHeaders(t *testing.T) {
	const (
		wellAbove = 2 * notifier.MaxResponseHeaderBytes // 128 KiB
		wellBelow = notifier.MaxResponseHeaderBytes / 4 // 16 KiB
	)
	cases := []struct {
		name         string
		status, size int
		oversized    bool // category 2 expected; otherwise classified by status
	}{
		{"200 with 128 KiB of headers", 200, wellAbove, true},
		{"500 with 128 KiB of headers", 500, wellAbove, true}, // no status is known
		{"200 with 16 KiB of headers", 200, wellBelow, false},
		{"503 with 16 KiB of headers", 503, wellBelow, false},
	}
	for _, overTLS := range []bool{false, true} {
		for _, tc := range cases {
			name := map[bool]string{false: "HTTP1/", true: "HTTP2/"}[overTLS] + tc.name
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var e *env
					if overTLS {
						e = newEnvHTTPS(t, notifier.Config{}, headerSized(tc.status, tc.size), nil)
					} else {
						e = newEnv(t, notifier.Config{}, headerSized(tc.status, tc.size))
					}
					r := sendOneOn(t, e)
					if tc.oversized {
						wantCategory2(t, r)
					} else {
						wantByStatus(t, r, tc.status)
					}
					if overTLS {
						if req := onlyRequest(t, e); req.Proto != "HTTP/2.0" {
							t.Errorf("protocol = %q, want HTTP/2.0", req.Proto)
						}
					}
				})
			})
		}
	}
}

// LIB-X2: adversarial receiver behaviour and edge-case input never panic.
// Each message ends in exactly one outcome of the expected kind; a status of
// 0 means category 2, any other is classified by status.
func TestAdversarialReceivers_NoPanic(t *testing.T) {
	const S = 1024
	cases := []struct {
		name   string
		msg    []byte
		script func(w io.Writer, clientGone <-chan struct{})
		status int
	}{
		{"malformed status line", []byte("m"), func(w io.Writer, _ <-chan struct{}) {
			io.WriteString(w, "HTTP/1.1 abc Weird\r\n\r\n")
		}, 0},
		{"not HTTP at all", []byte("m"), func(w io.Writer, _ <-chan struct{}) {
			io.WriteString(w, "\x00\xff garbage\r\n\r\n")
		}, 0},
		{"reset before any response", []byte("m"), func(w io.Writer, _ <-chan struct{}) {}, 0},
		{"endless body", []byte("m"), func(w io.Writer, _ <-chan struct{}) { endless(w, 200) }, 200},
		{"trickle", []byte("m"), func(w io.Writer, clientGone <-chan struct{}) {
			headers(w, 200, 1000)
			for {
				if _, err := io.WriteString(w, "x"); err != nil {
					return
				}
				select {
				case <-time.After(time.Second):
				case <-clientGone:
					return
				}
			}
		}, 0},
		{"redirect loop to itself", []byte("m"), func(w io.Writer, _ <-chan struct{}) {
			io.WriteString(w, "HTTP/1.1 302 Found\r\nLocation: http://localhost/notify\r\nContent-Length: 0\r\n\r\n")
		}, 302},
		{"malformed Location", []byte("m"), func(w io.Writer, _ <-chan struct{}) {
			io.WriteString(w, "HTTP/1.1 307 Temporary Redirect\r\nLocation: http://[::1\r\nContent-Length: 0\r\n\r\n")
		}, 307},
		{"empty message", []byte{}, func(w io.Writer, _ <-chan struct{}) { headers(w, 200, 0) }, 200},
		{"message of exactly S bytes", []byte(strings.Repeat("s", S)), func(w io.Writer, _ <-chan struct{}) { headers(w, 200, 0) }, 200},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnvWith(t, notifier.Config{RequestTimeout: attemptTimeout, MaxMessageSize: S},
					func(m *memnet) { serveScripted(t, m, tc.script) })
				start := time.Now()
				mustNotify(t, e.client, tc.msg)
				e.closeClient(t)
				if n := e.outcomes.Total(); n != 1 {
					t.Fatalf("%d outcomes, want exactly 1", n)
				}
				r := bodyResult{delivered: e.outcomes.Count(notifier.OutcomeDelivered) == 1}
				if fs := e.failed.All(); len(fs) == 1 {
					r.cause, r.at = fs[0].Cause(), e.failed.Times()[0].Sub(start)
				}
				if tc.status == 0 {
					wantCategory2(t, r)
				} else {
					wantByStatus(t, r, tc.status)
				}
				if addrs := e.net.Addrs(); len(addrs) != 1 {
					t.Errorf("dialled %v, want one connection (no redirect followed)", addrs)
				}
			})
		})
	}
	t.Run("message of S + 1 bytes is refused", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEnv(t, notifier.Config{MaxMessageSize: S}, &receiver{})
			if err := e.client.Notify([]byte(strings.Repeat("s", S+1))); !errors.Is(err, notifier.ErrMessageTooLarge) {
				t.Errorf("Notify = %v, want ErrMessageTooLarge", err)
			}
			e.closeClient(t)
		})
	})
}

// LIB-X2, AD4 P6: Close(nil) returns a non-nil ordinary error at once and
// neither starts nor interrupts shutdown, before, during and after it.
func TestClose_NilContext(t *testing.T) {
	isOrdinary := func(err error) bool {
		return err != nil && !errors.Is(err, notifier.ErrInterrupted) && !errors.Is(err, notifier.ErrClosed)
	}
	var nilCtx context.Context // Close(nil) is the case under test
	t.Run("before shutdown", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEnv(t, notifier.Config{}, &receiver{})
			if err := e.client.Close(nilCtx); !isOrdinary(err) {
				t.Fatalf("Close(nil) = %v, want an ordinary non-nil error", err)
			}
			mustNotify(t, e.client, []byte("still open")) // no shutdown started
			e.closeClient(t)
			if e.outcomes.Count(notifier.OutcomeDelivered) != 1 {
				t.Errorf("the message after Close(nil) was not delivered")
			}
		})
	})
	t.Run("during shutdown", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			release := make(chan struct{})
			var releaseOnce sync.Once
			releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
			defer releaseAll() // a failed assertion must not leave the receiver blocked
			held := &receiver{respond: func(w http.ResponseWriter, r *http.Request) { <-release }}
			e := newEnv(t, notifier.Config{}, held)
			mustNotify(t, e.client, []byte("in flight"))
			synctest.Wait()
			closed := make(chan error, 1)
			go func() { closed <- e.client.Close(context.Background()) }()
			synctest.Wait() // draining, the attempt still held by the receiver
			if err := e.client.Close(nilCtx); !isOrdinary(err) {
				t.Fatalf("Close(nil) during the drain = %v, want an ordinary non-nil error", err)
			}
			releaseAll()
			if err := <-closed; err != nil {
				t.Errorf("the drain returned %v, want nil (Close(nil) must not interrupt)", err)
			}
			if e.outcomes.Count(notifier.OutcomeDelivered) != 1 {
				t.Errorf("the in-flight message was not delivered")
			}
			assertClosedClean(t, e.client, e.net)
		})
	})
	t.Run("after shutdown", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEnv(t, notifier.Config{}, &receiver{})
			e.closeClient(t)
			if err := e.client.Close(nilCtx); !isOrdinary(err) {
				t.Errorf("Close(nil) after shutdown = %v, want an ordinary non-nil error", err)
			}
			if err := e.client.Close(context.Background()); err != nil {
				t.Errorf("a later Close = %v, want the stored nil result", err)
			}
		})
	})
}
