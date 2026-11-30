package notifier_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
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

// scriptedReader returns its steps in order, one per Read; then it reports
// any further Read as a test failure.
type scriptedReader struct {
	t     *testing.T
	steps []readStep
	calls int
}

type readStep struct {
	n   int
	err error
}

func (r *scriptedReader) Read(p []byte) (int, error) {
	if r.calls >= len(r.steps) {
		r.t.Errorf("Read called %d times, script has %d steps", r.calls+1, len(r.steps))
		return 0, io.EOF
	}
	s := r.steps[r.calls]
	r.calls++
	if s.n > len(p) {
		r.t.Fatalf("step %d returns %d bytes but Read was given only %d", r.calls, s.n, len(p))
	}
	for i := range s.n {
		p[i] = 'b'
	}
	return s.n, s.err
}

// LIB-B3 (§5.10): a Read that reaches exactly L together with a non-EOF
// error completes the drain: (L, nil), no further Read, classified by status.
func TestDrain_ErrorAtLimitCompletesDrain(t *testing.T) {
	errReset := errors.New("reset after L")
	scratch := make([]byte, notifier.DrainScratchSize)
	t.Run("L", func(t *testing.T) {
		var steps []readStep
		for range notifier.ResponseDrainLimit/notifier.DrainScratchSize - 1 {
			steps = append(steps, readStep{notifier.DrainScratchSize, nil})
		}
		steps = append(steps, readStep{notifier.DrainScratchSize, errReset}) // reaches L exactly
		r := &scriptedReader{t: t, steps: steps}
		n, err := notifier.Drain(r, scratch, notifier.ResponseDrainLimit)
		if n != notifier.ResponseDrainLimit || err != nil {
			t.Fatalf("Drain = (%d, %v), want (%d, nil)", n, err, notifier.ResponseDrainLimit)
		}
	})
	t.Run("small limit", func(t *testing.T) {
		r := &scriptedReader{t: t, steps: []readStep{{4, nil}, {3, nil}, {3, errReset}}}
		n, err := notifier.Drain(r, scratch, 10)
		if n != 10 || err != nil {
			t.Fatalf("Drain = (%d, %v), want (10, nil)", n, err)
		}
	})
	ctx := context.Background()
	if err := notifier.Classify(ctx, 200, nil); err != nil {
		t.Errorf("Classify(200, nil) = %v, want delivered", err)
	}
	var se *notifier.HTTPStatusError
	if err := notifier.Classify(ctx, 503, nil); !errors.As(err, &se) || se.StatusCode != 503 {
		t.Errorf("Classify(503, nil) = %v, want *HTTPStatusError{503}", err)
	}
}

// LIB-B4 (§5.10): an error returned with n > 0 while total < L ends the
// drain with that error, which classify turns into category 2 for any status.
func TestDrain_ErrorBeforeLimitIsCat2(t *testing.T) {
	errReset := errors.New("connection reset")
	scratch := make([]byte, notifier.DrainScratchSize)
	for name, steps := range map[string][]readStep{
		"first read": {{100, errReset}},
		"later read": {{notifier.DrainScratchSize, nil}, {50, nil}, {7, errReset}},
	} {
		t.Run(name, func(t *testing.T) {
			wantTotal := int64(0)
			for _, s := range steps {
				wantTotal += int64(s.n)
			}
			r := &scriptedReader{t: t, steps: steps}
			n, err := notifier.Drain(r, scratch, notifier.ResponseDrainLimit)
			if n != wantTotal || !errors.Is(err, errReset) {
				t.Fatalf("Drain = (%d, %v), want (%d, errReset)", n, err, wantTotal)
			}
			for _, status := range []int{200, 503} {
				cause := notifier.Classify(context.Background(), status, err)
				if !isCategory2(cause) || !errors.Is(cause, errReset) {
					t.Errorf("Classify(%d, err) = %v, want a category-2 error matching errReset", status, cause)
				}
			}
		})
	}
}

// countingReader serves bytes without end and counts them. Past stopAfter
// bytes it reports EOF, so a Drain that ignores its limit fails the test
// instead of looping forever.
type countingReader struct {
	served    int64
	stopAfter int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	if r.served > r.stopAfter {
		return 0, io.EOF
	}
	r.served += int64(len(p))
	return len(p), nil
}

// LIB-B3: against an endless reader, Drain reads exactly L bytes in total
// (each Read asks for no more than is left before L) and returns (L, nil).
func TestDrain_ReadsAtMostL(t *testing.T) {
	for _, limit := range []int64{1, 10, notifier.DrainScratchSize, notifier.DrainScratchSize + 1, notifier.ResponseDrainLimit} {
		r := &countingReader{stopAfter: 4 * limit}
		n, err := notifier.Drain(r, make([]byte, notifier.DrainScratchSize), limit)
		if n != limit || err != nil {
			t.Errorf("limit %d: Drain = (%d, %v), want (%d, nil)", limit, n, err, limit)
		}
		if r.served != limit {
			t.Errorf("limit %d: reader served %d bytes, want exactly %d", limit, r.served, limit)
		}
	}
}

// LIB-B6: a 3xx response with a body is drained and closed, its Location is
// never requested, and nothing leaks (the bubble exiting proves no goroutine
// is left behind; closeClient asserts no connection remains).
//
// The Close itself is not observable on its own: the attempt also ends its
// context right after, which frees the connection too. Removing both makes
// the "larger than L" case fail (checked by mutation, ticket 07 Comments).
func TestRedirect_BodyClosedNoLeak(t *testing.T) {
	redirectWithBody := func(size int) *receiver {
		return &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", "http://elsewhere.example/target")
			w.WriteHeader(http.StatusFound)
			io.WriteString(w, strings.Repeat("r", size))
		}}
	}
	run := func(t *testing.T, size int) *env {
		e := newEnv(t, notifier.Config{MaxConcurrency: 1, RequestTimeout: attemptTimeout}, redirectWithBody(size))
		start := time.Now()
		for i := range 3 {
			mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
		}
		e.closeClient(t)
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("three redirects took %v of fake time, want none (nothing waited for T)", elapsed)
		}
		if got := e.outcomes.Count(notifier.OutcomeCategory1); got != 3 {
			t.Errorf("category-1 outcomes = %d, want 3", got)
		}
		reqs := e.recv.Requests()
		if len(reqs) != 3 {
			t.Errorf("receiver saw %d requests, want 3", len(reqs))
		}
		for _, r := range reqs {
			if r.RequestURI != "/notify" {
				t.Errorf("request to %q: the Location was followed", r.RequestURI)
			}
		}
		for _, a := range e.net.Addrs() {
			if a != "localhost:80" {
				t.Errorf("dialled %q: the Location was followed", a)
			}
		}
		return e
	}
	// A small body is read to EOF, so with C = 1 all three messages reuse one
	// connection.
	t.Run("body read to EOF", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			if e := run(t, 7<<10); e.net.Total() != 1 {
				t.Errorf("dials = %d, want 1 (each 3xx body drained to EOF)", e.net.Total())
			}
		})
	})
	// A body larger than L is not read to EOF; its connection is freed only by
	// releasing the response. If it were not, the next message (C = 1) would
	// wait until T. Whether Go reuses or discards the connection is
	// version-specific and not asserted.
	t.Run("body larger than L", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) { run(t, 2*drainLimit) })
	})
}

const canary = "CANARY-7f3a-response-body"

// canaryAsBytes is how fmt prints the canary held in a []byte, minus brackets.
var canaryAsBytes = strings.Trim(fmt.Sprint([]byte(canary)), "[]")

// LIB-B8: response-body bytes never appear in a Failure, a cause, or any
// error text: not for category 1, not for a body read failure (category 2).
func TestNoBodyRetention(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Category 2: a 500 whose body is cut off right after the canary.
		e := newEnvWith(t, notifier.Config{}, func(m *memnet) {
			serveScripted(t, m, func(w io.Writer, _ <-chan struct{}) {
				headers(w, 500, 1000)
				io.WriteString(w, canary)
			})
		})
		mustNotify(t, e.client, []byte("payload"))
		e.closeClient(t)

		// Category 1: a complete 418 body that contains the canary.
		teapot := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTeapot)
			io.WriteString(w, canary+" complete body")
		}}
		e2 := newEnv(t, notifier.Config{}, teapot)
		mustNotify(t, e2.client, []byte("payload"))
		e2.closeClient(t)

		fs := append(e.failed.All(), e2.failed.All()...)
		if len(fs) != 2 {
			t.Fatalf("got %d failures, want 2 (one category 2, one category 1)", len(fs))
		}
		var te *notifier.TransportError
		var se *notifier.HTTPStatusError
		if !errors.As(fs[0].Cause(), &te) || !errors.As(fs[1].Cause(), &se) {
			t.Fatalf("causes %v and %v, want category 2 then category 1", fs[0].Cause(), fs[1].Cause())
		}
		for _, f := range fs {
			for _, text := range append(errorChainTexts(f.Cause()),
				fmt.Sprintf("%+v", f.Cause()), fmt.Sprintf("%#v", f.Cause()), fmt.Sprintf("%+v", f), string(f.Message())) {
				// A retained []byte would print as decimal numbers, not text.
				if strings.Contains(text, "CANARY") || strings.Contains(text, canaryAsBytes) {
					t.Errorf("response body found in %q", text)
				}
			}
		}
	})
}

// LIB-B8, SD4 (§5.10): after an attempt, every byte of the worker's drain
// scratch is zero, including the part a short body never reached. A prefix
// clear sized by the drained count fails both cases.
func TestAttempt_ClearsEntireDrainScratch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var body string
		rv := &receiver{respond: func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) }}
		e := newEnv(t, notifier.Config{}, rv)
		scratch := make([]byte, notifier.DrainScratchSize)
		allZero := func() bool {
			for _, b := range scratch {
				if b != 0 {
					return false
				}
			}
			return true
		}
		for _, tc := range []struct{ name, body string }{
			{"empty body", ""},
			{"body shorter than the scratch", strings.Repeat("Z", notifier.DrainScratchSize/2)},
		} {
			for i := range scratch {
				scratch[i] = 0xA5
			}
			body = tc.body // the receiver runs only during AttemptForTest
			if err := e.client.AttemptForTest([]byte("m"), scratch); err != nil {
				t.Fatalf("%s: attempt = %v, want delivered", tc.name, err)
			}
			if !allZero() {
				t.Errorf("%s: scratch not entirely zero after the attempt", tc.name)
			}
		}
		e.closeClient(t)
	})
}
