package notifier_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// LIB-F6f: with the body read to EOF, any 2xx is delivered with no handler
// call, and every other status is exactly one category-1 failure with that
// exact code. A 3xx with a malformed Location is still category 1.
func TestClassification_StatusSample(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Each body is "<code>" or "<code>-badlocation"; the receiver answers
		// with that status, the Location if asked for, and a small body.
		rv := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
			code, variant, _ := strings.Cut(bodyOf(r), "-")
			n, _ := strconv.Atoi(code)
			if variant == "badlocation" {
				w.Header().Set("Location", "http://[::1")
			}
			w.WriteHeader(n)
			io.WriteString(w, "response body")
		}}
		// Expected outcome per payload, written out from LIB-F6f: 0 means
		// delivered (no handler call), otherwise the HTTPStatusError code.
		want := map[string]int{
			"200": 0, "201": 0, "204": 0, "299": 0,
			"301": 301, "301-badlocation": 301,
			"302": 302, "302-badlocation": 302,
			"307": 307, "307-badlocation": 307,
			"308": 308, "308-badlocation": 308,
			"400": 400, "404": 404, "429": 429, "500": 500, "503": 503,
		}
		e := newEnv(t, notifier.Config{}, rv)
		for m := range want {
			mustNotify(t, e.client, []byte(m))
		}
		e.closeClient(t)

		got := map[string]int{}
		for _, f := range e.failed.All() {
			var se *notifier.HTTPStatusError
			if !errors.As(f.Cause(), &se) {
				t.Errorf("%q: cause %v is not category 1", f.Message(), f.Cause())
				continue
			}
			if _, dup := got[string(f.Message())]; dup {
				t.Errorf("%q: handler called more than once", f.Message())
			}
			got[string(f.Message())] = se.StatusCode
		}
		for m, code := range want {
			if got[m] != code {
				t.Errorf("%s: got status %d in the handler (0 = no call), want %d", m, got[m], code)
			}
		}
		if got := e.outcomes.Count(notifier.OutcomeDelivered); got != 4 {
			t.Errorf("delivered = %d, want 4 (200, 201, 204, 299)", got)
		}
	})
}

// LIB-F6g: (a) a closed port, (b) a receiver that accepts and never answers,
// and (c) a receiver that closes or resets the connection before a complete
// response each give exactly one category-2 failure, never category 1.
func TestClassification_NoValidResponse(t *testing.T) {
	const T = 2 * time.Second
	// readRequest consumes a request, so the script answers only after it.
	readRequest := func(c net.Conn) bool {
		_, err := http.ReadRequest(bufio.NewReader(c))
		return err == nil
	}
	cases := []struct {
		name   string
		setup  func(t *testing.T, m *memnet)
		expect func(t *testing.T, cause error)
	}{
		{"(a) closed port", func(t *testing.T, m *memnet) { m.Refuse(true) }, func(t *testing.T, cause error) {
			if !errors.Is(cause, syscall.ECONNREFUSED) {
				t.Errorf("cause %v does not match ECONNREFUSED", cause)
			}
		}},
		{"(b) accept then silence", func(t *testing.T, m *memnet) {
			serveRaw(t, m, func(c net.Conn) { io.Copy(io.Discard, c); c.Close() }) // reads, never writes
		}, func(t *testing.T, cause error) {
			if !errors.Is(cause, context.DeadlineExceeded) {
				t.Errorf("cause %v does not match context.DeadlineExceeded", cause)
			}
		}},
		{"(c) reset before any response byte", func(t *testing.T, m *memnet) {
			serveRaw(t, m, func(c net.Conn) {
				if readRequest(c) {
					writeThenClose(c, "")
				}
			})
		}, notDeadline},
		{"(c) close inside the status line", func(t *testing.T, m *memnet) {
			serveRaw(t, m, func(c net.Conn) {
				if readRequest(c) {
					writeThenClose(c, "HTTP/1.1 50")
				}
			})
		}, notDeadline},
		{"(c) close mid-body", func(t *testing.T, m *memnet) {
			serveRaw(t, m, func(c net.Conn) {
				if readRequest(c) {
					writeThenClose(c, "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\npartial")
				}
			})
		}, func(t *testing.T, cause error) {
			if !errors.Is(cause, io.ErrUnexpectedEOF) {
				t.Errorf("cause %v does not match io.ErrUnexpectedEOF", cause)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnvWith(t, notifier.Config{RequestTimeout: T}, func(m *memnet) { tc.setup(t, m) })
				start := time.Now()
				mustNotify(t, e.client, []byte("m"))
				e.closeClient(t)
				fs := e.failed.All()
				if len(fs) != 1 {
					t.Fatalf("handler called %d times, want 1", len(fs))
				}
				if !isCategory2(fs[0].Cause()) {
					t.Fatalf("cause %v (%T) is not category 2", fs[0].Cause(), fs[0].Cause())
				}
				tc.expect(t, fs[0].Cause())
				if elapsed := time.Since(start); elapsed > T {
					t.Errorf("failure took %v, more than T = %v", elapsed, T)
				}
				if e.outcomes.Count(notifier.OutcomeCategory2) != 1 {
					t.Errorf("want exactly one category-2 outcome")
				}
			})
		})
	}
}

// notDeadline: a connection the receiver closed fails at once, not at T.
func notDeadline(t *testing.T, cause error) {
	if errors.Is(cause, context.DeadlineExceeded) {
		t.Errorf("cause %v is a timeout; want an immediate connection failure", cause)
	}
}

// LIB-F6h: against a receiver that never answers, every attempt fails as
// category 2 exactly T after it started (the attempt context is the only
// deadline). With C = 2 and four messages, two attempts start at 0 and two
// at T.
func TestAttemptTimeout_FailsAtT(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const T = 3 * time.Second
		hang := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
			panic(http.ErrAbortHandler) // harness rule 5
		}}
		start := time.Now()
		var mu sync.Mutex // the handler runs on the C = 2 workers
		var at []time.Duration
		var causes []error
		record := func(f notifier.Failure) {
			mu.Lock()
			defer mu.Unlock()
			at = append(at, time.Since(start))
			causes = append(causes, f.Cause())
		}
		e := newEnv(t, notifier.Config{MaxConcurrency: 2, RequestTimeout: T, ErrorHandler: record}, hang)
		for i := range 4 {
			mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
		}
		e.closeClient(t) // orders the handler's writes before these reads

		if want := []time.Duration{T, T, 2 * T, 2 * T}; !slices.Equal(at, want) {
			t.Errorf("failures at %v, want %v", at, want)
		}
		for _, c := range causes {
			if !isCategory2(c) || !errors.Is(c, context.DeadlineExceeded) || errors.Is(c, notifier.ErrInterrupted) {
				t.Errorf("cause %v: want category 2 matching DeadlineExceeded and not ErrInterrupted", c)
			}
		}
	})
}
