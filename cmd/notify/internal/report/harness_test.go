package report

// Shared test infrastructure: real notifier.Failure values from a real client. No tests.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// failures are real notifier.Failure values, one of each kind. Failure can't
// be built outside the library and no API exists for it (AD11 PK5), so they
// come from a real client (spec §5.4).
type failures struct {
	status       notifier.Failure // category 1: 500 Internal Server Error
	transport    notifier.Failure // category 2: connection refused
	notAttempted notifier.Failure // queued when an interrupted Close began
}

// realFailures drives real clients against httptest receivers. It runs in
// real time, outside any synctest bubble; the values it returns are plain
// data that tests then pass to Handle inside a bubble.
func realFailures(t *testing.T) failures {
	t.Helper()
	var fs failures
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer failing.Close()
	fs.status = onlyFailure(t, failing.URL, "status-message")

	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close() // nothing listens at its address any more
	fs.transport = onlyFailure(t, closed.URL, "transport-message")

	// One request hangs in the receiver, a second waits in the queue; an
	// already cancelled Close interrupts the first and leaves the second not
	// attempted.
	arrived, release := make(chan struct{}, 1), make(chan struct{})
	hanging := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		arrived <- struct{}{}
		<-release
	}))
	defer hanging.Close()
	defer close(release)
	got := collect(t, hanging.URL, 1, 1, func(c *notifier.Client) {
		notify(t, c, "in-flight")
		<-arrived
		notify(t, c, "not-attempted-message")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		closeWith(t, c, ctx)
	})
	for _, f := range got {
		if string(f.Message()) == "not-attempted-message" {
			fs.notAttempted = f
		}
	}
	if fs.notAttempted.Cause() == nil {
		t.Fatalf("no not-attempted failure among %d", len(got))
	}
	return fs
}

// onlyFailure sends msg to url, drains, and returns the single failure it
// produced.
func onlyFailure(t *testing.T, url, msg string) notifier.Failure {
	t.Helper()
	got := collect(t, url, 1, 1, func(c *notifier.Client) {
		notify(t, c, msg)
		closeWith(t, c, context.Background())
	})
	if len(got) != 1 {
		t.Fatalf("%q: %d failures, want 1", msg, len(got))
	}
	return got[0]
}

// collect runs use with a client for url and returns every failure its
// handler saw. use must Close the client; no handler runs after that.
func collect(t *testing.T, url string, queue, concurrency int, use func(*notifier.Client)) []notifier.Failure {
	t.Helper()
	var (
		mu  sync.Mutex
		got []notifier.Failure
	)
	c, err := notifier.New(notifier.Config{
		URL: url, QueueCapacity: queue, MaxConcurrency: concurrency, RequestTimeout: 2 * time.Second,
		ErrorHandler: func(f notifier.Failure) { mu.Lock(); got = append(got, f); mu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	use(c)
	mu.Lock()
	defer mu.Unlock()
	return got
}

func notify(t *testing.T, c *notifier.Client, msg string) {
	t.Helper()
	if err := c.Notify([]byte(msg)); err != nil {
		t.Fatalf("Notify(%q): %v", msg, err)
	}
}

func closeWith(t *testing.T, c *notifier.Client, ctx context.Context) {
	t.Helper()
	c.Close(ctx) // an interrupted Close reports ErrInterrupted; the failures are what matter here
}
