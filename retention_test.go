package notifier_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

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

// errorChainTexts returns Error() of err and of everything it wraps.
func errorChainTexts(err error) []string {
	var out []string
	var walk func(error)
	walk = func(e error) {
		if e == nil {
			return
		}
		out = append(out, e.Error())
		switch u := e.(type) {
		case interface{ Unwrap() []error }:
			for _, x := range u.Unwrap() {
				walk(x)
			}
		case interface{ Unwrap() error }:
			walk(u.Unwrap())
		}
	}
	walk(err)
	return out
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
