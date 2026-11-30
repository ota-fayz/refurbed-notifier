package notifier_test

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// LIB-F6c: an admission error is seen only as Notify's return value, and a
// delivery error only through the handler. No message produces both.
func TestErrorStageSeparation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		held := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
			<-release
			w.WriteHeader(http.StatusBadGateway) // every admitted message fails
		}}
		const C, Q, S = 1, 2, 8
		e := newEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q, MaxMessageSize: S}, held)

		var admitted, refused []string
		wantRefusal := map[string]error{"m3": notifier.ErrQueueFull, "m4": notifier.ErrQueueFull, "too-large-message": notifier.ErrMessageTooLarge, "m6": notifier.ErrQueueFull, "m7": notifier.ErrQueueFull}
		for i := range 8 {
			msg := fmt.Sprintf("m%d", i)
			if i == 5 {
				msg = "too-large-message" // > S bytes
			}
			if i == 1 {
				synctest.Wait() // m0 is now in flight, so Q further messages fit
			}
			err := e.client.Notify([]byte(msg))
			if err == nil {
				admitted = append(admitted, msg)
				continue
			}
			if want := wantRefusal[msg]; !errors.Is(err, want) || want == nil {
				t.Fatalf("Notify(%q) = %v, want %v", msg, err, want)
			}
			refused = append(refused, msg)
		}
		close(release)
		e.closeClient(t)
		if err := e.client.Notify([]byte("late")); !errors.Is(err, notifier.ErrClosed) {
			t.Fatalf("Notify after Close = %v, want ErrClosed", err)
		}
		refused = append(refused, "late")

		handled := failureMessages(e.failed.All())
		slices.Sort(admitted)
		if !slices.Equal(handled, admitted) {
			t.Errorf("handler saw %q, want exactly the admitted %q", handled, admitted)
		}
		for _, m := range refused {
			if slices.Contains(handled, m) {
				t.Errorf("%q got an admission error and also reached the handler", m)
			}
		}
		for _, r := range e.recv.Requests() {
			if slices.Contains(refused, string(r.Body)) {
				t.Errorf("refused message %q reached the receiver", r.Body)
			}
		}
		if len(admitted) != C+Q || len(refused) != 6 {
			t.Errorf("admitted %d, refused %d; want %d and 6", len(admitted), len(refused), C+Q)
		}
	})
}

// LIB-F6d: with a handler that blocks and a burst of failures, at most C
// handler invocations run at once, all on the C worker goroutines; no
// goroutine is started per failure (spec §5.3 goroutine-profile check).
func TestHandlerConcurrencyBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const C, N = 4, 20
		h := newBlockingHandler()
		e := newEnv(t, notifier.Config{MaxConcurrency: C, ErrorHandler: h.handle}, always500())
		for i := range N {
			mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
		}
		synctest.Wait() // every worker is now blocked in the handler
		if active, _, _ := h.stats(); active != C {
			t.Errorf("handlers running = %d, want %d", active, C)
		}
		checkHandlerStacks(t, C)

		h.releaseAll()
		e.closeClient(t)
		if _, peak, calls := h.stats(); peak != C || calls != N {
			t.Errorf("peak concurrent handlers = %d (want %d), calls = %d (want %d)", peak, C, calls, N)
		}
	})
}

// TestNoGoroutinePerFailure is the LIB-F6d goroutine-profile check on its
// own: blocked handlers appear only inside the C worker stacks.
func TestNoGoroutinePerFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const C = 3
		h := newBlockingHandler()
		e := newEnv(t, notifier.Config{MaxConcurrency: C, ErrorHandler: h.handle}, always500())
		for i := range 3 * C {
			mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
		}
		synctest.Wait()
		checkHandlerStacks(t, C)
		h.releaseAll()
		e.closeClient(t)
	})
}

// checkHandlerStacks is the spec §5.3 goroutine-profile check: exactly c
// stacks contain (*Client).worker, and the handler frame appears only
// inside those stacks.
func checkHandlerStacks(t *testing.T, c int) {
	t.Helper()
	workers, inHandler, outside := 0, 0, 0
	for _, g := range goroutineStacks() {
		isWorker := strings.Contains(g, "refurbed-notifier.(*Client).worker(")
		inHandlerFrame := strings.Contains(g, "refurbed-notifier_test.(*blockingHandler).handle(")
		switch {
		case isWorker && inHandlerFrame:
			workers++
			inHandler++
		case isWorker:
			workers++
		case inHandlerFrame:
			outside++
		}
	}
	if workers != c {
		t.Errorf("goroutines running (*Client).worker = %d, want exactly %d", workers, c)
	}
	if inHandler != c {
		t.Errorf("handler frames inside worker stacks = %d, want %d", inHandler, c)
	}
	if outside != 0 {
		t.Errorf("%d handler invocations run outside the worker goroutines", outside)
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

// LIB-F6b: each failed attempt calls the handler exactly once, with the
// payload snapshot and a categorised cause; a delivered message never does.
func TestDeliveryError_OncePerFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		failPrefixed := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(bodyOf(r), "fail") {
				w.WriteHeader(http.StatusInternalServerError)
			}
		}}
		e := newEnv(t, notifier.Config{MaxConcurrency: 3}, failPrefixed)
		for _, m := range []string{"ok-1", "fail-1", "ok-2", "fail-2", "ok-3", "fail-3", "fail-4"} {
			mustNotify(t, e.client, []byte(m))
		}
		e.closeClient(t)

		fs := e.failed.All()
		if got, want := failureMessages(fs), []string{"fail-1", "fail-2", "fail-3", "fail-4"}; !slices.Equal(got, want) {
			t.Errorf("handler payloads = %q, want %q (each failure exactly once, no delivered message)", got, want)
		}
		for _, f := range fs {
			var se *notifier.HTTPStatusError
			if !errors.As(f.Cause(), &se) || se.StatusCode != 500 {
				t.Errorf("cause for %q = %v, want *HTTPStatusError{500}", f.Message(), f.Cause())
			}
		}
		if got := e.outcomes.Count(notifier.OutcomeDelivered); got != 3 {
			t.Errorf("delivered = %d, want 3", got)
		}
		if got := e.outcomes.Count(notifier.OutcomeCategory1); got != 4 {
			t.Errorf("category-1 outcomes = %d, want 4", got)
		}
	})
}

// LIB-NIL3: nil and empty messages both reach the handler with len == 0.
// Nil-ness is deliberately not asserted (D25).
func TestNil_FailureLenZero(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, notifier.Config{}, always500())
		mustNotify(t, e.client, nil)
		mustNotify(t, e.client, []byte{})
		e.closeClient(t)
		fs := e.failed.All()
		if len(fs) != 2 {
			t.Fatalf("handler called %d times, want 2", len(fs))
		}
		for _, f := range fs {
			if len(f.Message()) != 0 {
				t.Errorf("payload length = %d, want 0", len(f.Message()))
			}
		}
	})
}

// LIB-C3: identical content submitted twice, one copy failing, gives exactly
// one handler call carrying that content. Which submission failed is not
// identified (correlation is by content only, D12).
func TestDuplicatePayloads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		seen := 0
		failFirst := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen++
			first := seen == 1
			mu.Unlock()
			if first {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		}}
		e := newEnv(t, notifier.Config{}, failFirst)
		dup := []byte("same content")
		mustNotify(t, e.client, dup)
		mustNotify(t, e.client, dup)
		e.closeClient(t)
		fs := e.failed.All()
		if len(fs) != 1 || !bytes.Equal(fs[0].Message(), dup) {
			t.Fatalf("handler got %v, want exactly one failure carrying %q", fs, dup)
		}
		if n := len(e.recv.Requests()); n != 2 {
			t.Errorf("receiver saw %d requests, want 2", n)
		}
	})
}
