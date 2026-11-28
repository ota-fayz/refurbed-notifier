package notifier_test

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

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
