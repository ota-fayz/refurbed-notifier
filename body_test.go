package notifier_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// drainLimit is L, the application-level response drain limit.
const drainLimit = notifier.ResponseDrainLimit

// attemptTimeout is T for the response-body tests.
const attemptTimeout = 5 * time.Second

// bodyResult is the single outcome of one message, and when it was reported.
type bodyResult struct {
	delivered bool
	cause     error         // nil when delivered
	at        time.Duration // fake time of the handler call (failures only)
}

// sendOne delivers one message to a scripted raw receiver and returns its
// single outcome. The attempt timeout is attemptTimeout.
func sendOne(t *testing.T, script func(w io.Writer, clientGone <-chan struct{})) bodyResult {
	t.Helper()
	e := newEnvWith(t, notifier.Config{RequestTimeout: attemptTimeout}, func(m *memnet) { serveScripted(t, m, script) })
	return sendOneOn(t, e)
}

// sendOneOn sends one message through e and returns its single outcome.
func sendOneOn(t *testing.T, e *env) bodyResult {
	t.Helper()
	start := time.Now()
	mustNotify(t, e.client, []byte("m"))
	e.closeClient(t)
	if n := e.outcomes.Total(); n != 1 {
		t.Fatalf("%d outcomes for one message, want exactly 1", n)
	}
	res := bodyResult{delivered: e.outcomes.Count(notifier.OutcomeDelivered) == 1}
	if fs := e.failed.All(); len(fs) == 1 {
		res.cause, res.at = fs[0].Cause(), e.failed.Times()[0].Sub(start)
	}
	return res
}

// headers writes a status line and headers; cl < 0 means chunked.
func headers(w io.Writer, status, cl int) {
	if cl < 0 {
		fmt.Fprintf(w, "HTTP/1.1 %d X\r\nTransfer-Encoding: chunked\r\n\r\n", status)
		return
	}
	fmt.Fprintf(w, "HTTP/1.1 %d X\r\nContent-Length: %d\r\n\r\n", status, cl)
}

// endless writes 1 KiB chunks until the client stops reading.
func endless(w io.Writer, status int) {
	headers(w, status, -1)
	chunk := fmt.Sprintf("%x\r\n%s\r\n", 1024, strings.Repeat("e", 1024))
	for {
		if _, err := io.WriteString(w, chunk); err != nil {
			return
		}
	}
}

func wantByStatus(t *testing.T, r bodyResult, status int) {
	t.Helper()
	if status/100 == 2 {
		if !r.delivered {
			t.Fatalf("status %d: got failure %v, want delivered", status, r.cause)
		}
		return
	}
	var se *notifier.HTTPStatusError
	if r.delivered || !errors.As(r.cause, &se) || se.StatusCode != status {
		t.Fatalf("status %d: got delivered=%v cause=%v, want category 1 with code %d", status, r.delivered, r.cause, status)
	}
}

func wantCategory2(t *testing.T, r bodyResult) {
	t.Helper()
	if r.delivered || !isCategory2(r.cause) {
		t.Fatalf("got delivered=%v cause=%v, want one category-2 failure", r.delivered, r.cause)
	}
}

// wantImmediate checks a failure was reported at fake time 0: nothing in the
// attempt waited (synctest time is exact).
func wantImmediate(t *testing.T, r bodyResult) {
	t.Helper()
	if !r.delivered && r.at != 0 {
		t.Errorf("failure reported after %v of fake time, want at once", r.at)
	}
}

// LIB-B1: empty and complete small bodies, 2xx and non-2xx, are classified
// by status.
func TestResponseBody_CompleteSmallAndEmpty(t *testing.T) {
	for _, status := range []int{200, 204, 404, 500} {
		for _, body := range []string{"", "small body"} {
			if status == 204 && body != "" {
				continue // a 204 carries no body
			}
			t.Run(fmt.Sprintf("%d/%q", status, body), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := sendOne(t, func(w io.Writer, _ <-chan struct{}) {
						headers(w, status, len(body))
						io.WriteString(w, body)
					})
					wantByStatus(t, r, status)
					wantImmediate(t, r)
				})
			})
		}
	}
}

// LIB-B2: a body of exactly L bytes (fixed length and chunked) is classified
// by status.
func TestResponseBody_ExactlyL(t *testing.T) {
	for _, status := range []int{200, 503} {
		for _, chunked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/chunked=%v", status, chunked), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := sendOne(t, func(w io.Writer, _ <-chan struct{}) {
						body := strings.Repeat("x", drainLimit)
						if chunked {
							headers(w, status, -1)
							fmt.Fprintf(w, "%x\r\n%s\r\n0\r\n\r\n", drainLimit, body)
							return
						}
						headers(w, status, drainLimit)
						io.WriteString(w, body)
					})
					wantByStatus(t, r, status)
					wantImmediate(t, r)
				})
			})
		}
	}
}

// LIB-B3: a body larger than L is classified by status, and reading stops at
// L. A receiver that sends L bytes of a longer body and then stalls proves
// it: a client that read past L would wait for the stalled bytes until T and
// fail as category 2 (for 2xx too). Bytes the receiver sent are deliberately
// not counted: Go 1.27 may drain more after Close, inside the transport
// (ticket 02 S2). TestDrain_ReadsAtMostL counts the application-level reads.
func TestResponseBody_LargerThanL(t *testing.T) {
	for _, status := range []int{200, 503} {
		for _, size := range []int{drainLimit + 1, 4 * drainLimit} {
			t.Run(fmt.Sprintf("%d/%d bytes", status, size), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := sendOne(t, func(w io.Writer, _ <-chan struct{}) {
						headers(w, status, size)
						io.WriteString(w, strings.Repeat("x", size))
					})
					wantByStatus(t, r, status)
					wantImmediate(t, r)
				})
			})
		}
		t.Run(fmt.Sprintf("%d/L bytes then stall", status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := sendOne(t, func(w io.Writer, clientGone <-chan struct{}) {
					headers(w, status, drainLimit+100)
					io.WriteString(w, strings.Repeat("x", drainLimit))
					<-clientGone // the last 100 bytes never come
				})
				wantByStatus(t, r, status)
				wantImmediate(t, r)
			})
		})
	}
}

// LIB-B4: a truncation or reset before EOF or L is exactly one category-2
// failure, for 2xx and non-2xx, never delivered and never category 1.
func TestResponseBody_ReadFailureIsCat2(t *testing.T) {
	truncations := map[string]func(w io.Writer, status int){
		"Content-Length mismatch": func(w io.Writer, status int) {
			headers(w, status, 100)
			io.WriteString(w, "only ten b") // then close
		},
		"chunked truncation": func(w io.Writer, status int) {
			headers(w, status, -1)
			io.WriteString(w, "a\r\nfirst-chun\r\n") // no terminating chunk
		},
		"close after headers, no body byte": func(w io.Writer, status int) {
			headers(w, status, 100)
		},
	}
	for name, script := range truncations {
		for _, status := range []int{200, 503} {
			t.Run(fmt.Sprintf("%s/%d", name, status), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					r := sendOne(t, func(w io.Writer, _ <-chan struct{}) { script(w, status) })
					wantCategory2(t, r)
					if !errors.Is(r.cause, io.ErrUnexpectedEOF) {
						t.Errorf("cause %v does not match io.ErrUnexpectedEOF", r.cause)
					}
					wantImmediate(t, r)
				})
			})
		}
	}
	// A connection reset mid-body: a non-EOF read error (ECONNRESET), which
	// net.Pipe cannot produce, so memnet injects it on the client's reads.
	for _, status := range []int{200, 503} {
		t.Run(fmt.Sprintf("connection reset mid-body/%d", status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				partSent, resetDone := make(chan struct{}), make(chan struct{})
				e := newEnvWith(t, notifier.Config{RequestTimeout: attemptTimeout}, func(m *memnet) {
					serveScripted(t, m, func(w io.Writer, clientGone <-chan struct{}) {
						headers(w, status, 100)
						io.WriteString(w, "part")
						close(partSent)
						<-resetDone
						io.WriteString(w, "x") // wakes the client's pending Read
						<-clientGone
					})
				})
				go func() {
					<-partSent
					synctest.Wait() // the client is blocked reading the rest of the body
					e.net.ResetReads(0)
					close(resetDone)
				}()
				r := sendOneOn(t, e)
				wantCategory2(t, r)
				if !errors.Is(r.cause, syscall.ECONNRESET) {
					t.Errorf("cause %v does not match ECONNRESET", r.cause)
				}
				wantImmediate(t, r)
			})
		})
	}
}

// LIB-B5: headers, part of the body, then a stall: exactly one category-2
// failure at T, matching context.DeadlineExceeded.
func TestResponseBody_StallTimesOut(t *testing.T) {
	for _, status := range []int{200, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := sendOne(t, func(w io.Writer, clientGone <-chan struct{}) {
					headers(w, status, 1000)
					io.WriteString(w, "some")
					<-clientGone
				})
				wantCategory2(t, r)
				if !errors.Is(r.cause, context.DeadlineExceeded) {
					t.Errorf("cause %v does not match context.DeadlineExceeded", r.cause)
				}
				if r.at != attemptTimeout {
					t.Errorf("failed after %v, want exactly T = %v", r.at, attemptTimeout)
				}
			})
		})
	}
}

// LIB-B7: a body trickling one byte per second ends at T (category 2); an
// endless body ends after L bytes and is classified by status. One outcome
// each, no panic, and bounded memory: an endless-body attempt allocates
// under 1 MiB in total, client and receiver included (measured ≈ 0.3–0.4
// MiB on Go 1.26.11 and 1.27.4, the same as for a body of exactly L).
func TestResponseBody_TrickleAndEndless(t *testing.T) {
	t.Run("trickle", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := sendOne(t, func(w io.Writer, clientGone <-chan struct{}) {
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
			})
			wantCategory2(t, r)
			if !errors.Is(r.cause, context.DeadlineExceeded) || r.at != attemptTimeout {
				t.Errorf("got %v after %v, want DeadlineExceeded at exactly T = %v", r.cause, r.at, attemptTimeout)
			}
		})
	})
	for _, status := range []int{200, 502} {
		t.Run(fmt.Sprintf("endless/%d", status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				r := sendOne(t, func(w io.Writer, _ <-chan struct{}) { endless(w, status) })
				runtime.ReadMemStats(&after)
				wantByStatus(t, r, status)
				wantImmediate(t, r)
				if allocated := after.TotalAlloc - before.TotalAlloc; allocated >= 1<<20 {
					t.Errorf("an endless-body attempt allocated %d bytes, want under 1 MiB", allocated)
				}
			})
		})
	}
}
