package notifier_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"notifier"
)

// recorded is one request as seen by the test server.
type recorded struct {
	method      string
	path        string
	contentType string
	body        string
}

// newRecordingServer returns a server that answers 200 and forwards every
// request it receives on the returned channel.
func newRecordingServer(t *testing.T) (*httptest.Server, <-chan recorded) {
	t.Helper()
	got := make(chan recorded, 100)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got <- recorded{r.Method, r.URL.Path, r.Header.Get("Content-Type"), string(b)}
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func closeClient(t *testing.T, c *notifier.Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.Close(ctx); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestNotifySendsPOSTWithMessageBodyToConfiguredURL(t *testing.T) {
	srv, got := newRecordingServer(t)

	c, err := notifier.New(notifier.Config{URL: srv.URL + "/notify"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer closeClient(t, c)

	if err := c.Notify("hello world"); err != nil {
		t.Fatalf("Notify: %v", err)
	}

	select {
	case r := <-got:
		if r.method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.method)
		}
		if r.path != "/notify" {
			t.Errorf("path = %q, want /notify", r.path)
		}
		if r.body != "hello world" {
			t.Errorf("body = %q, want %q", r.body, "hello world")
		}
		if r.contentType != "text/plain; charset=utf-8" {
			t.Errorf("content-type = %q", r.contentType)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no request received")
	}
}

// failures collects OnError calls in a concurrency-safe way.
type failures struct {
	mu   sync.Mutex
	list []failure
	ch   chan failure
}

type failure struct {
	msg string
	err error
}

func newFailures() *failures { return &failures{ch: make(chan failure, 1000)} }

func (f *failures) handler(msg string, err error) {
	f.mu.Lock()
	f.list = append(f.list, failure{msg, err})
	f.mu.Unlock()
	f.ch <- failure{msg, err}
}

func (f *failures) next(t *testing.T) failure {
	t.Helper()
	select {
	case got := <-f.ch:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for OnError")
		return failure{}
	}
}

func (f *failures) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.list)
}

func TestNewRejectsInvalidURL(t *testing.T) {
	for _, u := range []string{"", "localhost:8080", "ftp://example.com", "http://", "::bad"} {
		if _, err := notifier.New(notifier.Config{URL: u}); err == nil {
			t.Errorf("New(%q) succeeded, want error", u)
		}
	}
}

func TestSuccessfulDeliveryDoesNotReportError(t *testing.T) {
	srv, got := newRecordingServer(t)
	f := newFailures()
	c, err := notifier.New(notifier.Config{URL: srv.URL, OnError: f.handler})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		if err := c.Notify(fmt.Sprint("m", i)); err != nil {
			t.Fatal(err)
		}
	}
	closeClient(t, c) // waits for all deliveries
	if len(got) != 10 {
		t.Errorf("server received %d requests, want 10", len(got))
	}
	if n := f.count(); n != 0 {
		t.Errorf("OnError called %d times for successful deliveries", n)
	}
}

func TestEmptyMessageIsDelivered(t *testing.T) {
	srv, got := newRecordingServer(t)
	c, err := notifier.New(notifier.Config{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Notify(""); err != nil {
		t.Fatal(err)
	}
	closeClient(t, c)
	if r := <-got; r.body != "" {
		t.Errorf("body = %q, want empty", r.body)
	}
}

func TestNon2xxResponseIsReportedAsStatusError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	f := newFailures()
	c, err := notifier.New(notifier.Config{URL: srv.URL, OnError: f.handler})
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient(t, c)

	if err := c.Notify("payload"); err != nil {
		t.Fatal(err)
	}
	got := f.next(t)
	if got.msg != "payload" {
		t.Errorf("failed msg = %q, want payload", got.msg)
	}
	var se *notifier.StatusError
	if !errors.As(got.err, &se) || se.StatusCode != http.StatusInternalServerError {
		t.Errorf("err = %v, want *StatusError{500}", got.err)
	}
}

func TestTransportErrorIsReported(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close() // nothing listens any more: connection refused
	f := newFailures()
	c, err := notifier.New(notifier.Config{URL: srv.URL, OnError: f.handler})
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient(t, c)
	if err := c.Notify("x"); err != nil {
		t.Fatal(err)
	}
	if got := f.next(t); got.err == nil || got.msg != "x" {
		t.Errorf("got %+v, want transport error for x", got)
	}
}

func TestRequestTimeoutIsReported(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	f := newFailures()
	c, err := notifier.New(notifier.Config{URL: srv.URL, RequestTimeout: 50 * time.Millisecond, OnError: f.handler})
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient(t, c)
	if err := c.Notify("slow"); err != nil {
		t.Fatal(err)
	}
	if got := f.next(t); !errors.Is(got.err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", got.err)
	}
}

func TestNotifyRejectsOversizedMessage(t *testing.T) {
	srv, _ := newRecordingServer(t)
	c, err := notifier.New(notifier.Config{URL: srv.URL, MaxMessageSize: 4})
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient(t, c)
	if err := c.Notify("12345"); !errors.Is(err, notifier.ErrMessageTooLarge) {
		t.Errorf("Notify(5 bytes) = %v, want ErrMessageTooLarge", err)
	}
	if err := c.Notify("1234"); err != nil {
		t.Errorf("Notify(4 bytes) = %v, want nil", err)
	}
}

// blockingServer holds every request until release is closed and announces
// each arrival on started. It tracks the peak number of concurrent requests.
type blockingServer struct {
	*httptest.Server
	started  chan string
	release  chan struct{}
	inFlight atomic.Int32
	peak     atomic.Int32
}

func newBlockingServer(t *testing.T) *blockingServer {
	t.Helper()
	s := &blockingServer{started: make(chan string, 1000), release: make(chan struct{})}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := s.inFlight.Add(1)
		defer s.inFlight.Add(-1)
		for {
			p := s.peak.Load()
			if n <= p || s.peak.CompareAndSwap(p, n) {
				break
			}
		}
		b, _ := io.ReadAll(r.Body)
		s.started <- string(b)
		select {
		case <-s.release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(s.Server.Close)
	return s
}

func (s *blockingServer) waitStarted(t *testing.T, n int) {
	t.Helper()
	for range n {
		select {
		case <-s.started:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %d requests to start", n)
		}
	}
}

func TestNotifyReturnsErrQueueFullWhenSaturated(t *testing.T) {
	srv := newBlockingServer(t)
	c, err := notifier.New(notifier.Config{URL: srv.URL, Workers: 1, QueueSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient(t, c)
	defer close(srv.release)

	// The single worker takes the first message and blocks on the server.
	if err := c.Notify("in-flight"); err != nil {
		t.Fatal(err)
	}
	srv.waitStarted(t, 1)
	// Two more fill the queue.
	for _, m := range []string{"q1", "q2"} {
		if err := c.Notify(m); err != nil {
			t.Fatalf("Notify(%s) = %v", m, err)
		}
	}
	// The next one is rejected (and returned to the caller) instead of
	// blocking or being dropped. A blocking Notify would hang this test.
	if err := c.Notify("overflow"); !errors.Is(err, notifier.ErrQueueFull) {
		t.Fatalf("Notify on full queue = %v, want ErrQueueFull", err)
	}
}

func TestConcurrentDeliveryIsBoundedByWorkers(t *testing.T) {
	const workers = 4
	srv := newBlockingServer(t)
	c, err := notifier.New(notifier.Config{URL: srv.URL, Workers: workers, QueueSize: 100})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		if err := c.Notify(fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	// Exactly `workers` requests start while the server holds them: delivery
	// is concurrent (not serial) ...
	srv.waitStarted(t, workers)
	// ... and no fifth request is started while those are held.
	select {
	case m := <-srv.started:
		t.Fatalf("request %q started beyond the worker limit", m)
	case <-time.After(100 * time.Millisecond):
	}
	close(srv.release)
	closeClient(t, c)
	if p := srv.peak.Load(); p != workers {
		t.Errorf("peak concurrency = %d, want %d", p, workers)
	}
}

func TestCloseDeliversAllAcceptedMessages(t *testing.T) {
	srv, got := newRecordingServer(t)
	c, err := notifier.New(notifier.Config{URL: srv.URL, Workers: 2, QueueSize: 50})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for i := range 50 {
		m := fmt.Sprint("msg-", i)
		want[m] = true
		if err := c.Notify(m); err != nil {
			t.Fatal(err)
		}
	}
	closeClient(t, c)
	if len(got) != 50 {
		t.Fatalf("delivered %d of 50 accepted messages", len(got))
	}
	for range 50 {
		delete(want, (<-got).body)
	}
	if len(want) != 0 {
		t.Errorf("not delivered: %v", want)
	}
}

func TestNotifyAfterCloseReturnsErrClosed(t *testing.T) {
	srv, _ := newRecordingServer(t)
	c, err := notifier.New(notifier.Config{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	closeClient(t, c)
	if err := c.Notify("late"); !errors.Is(err, notifier.ErrClosed) {
		t.Errorf("Notify after Close = %v, want ErrClosed", err)
	}
	// Close is idempotent.
	closeClient(t, c)
}

func TestCloseDeadlineAbortsAndReportsEveryUndeliveredMessage(t *testing.T) {
	srv := newBlockingServer(t) // never releases on its own
	f := newFailures()
	c, err := notifier.New(notifier.Config{URL: srv.URL, Workers: 2, QueueSize: 10, OnError: f.handler})
	if err != nil {
		t.Fatal(err)
	}
	const n = 7
	for i := range n {
		if err := c.Notify(fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	srv.waitStarted(t, 2)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Close = %v, want DeadlineExceeded", err)
	}
	// Close returned only after every worker exited, so all reports are in.
	if got := f.count(); got != n {
		t.Fatalf("OnError called %d times, want %d (one per accepted message)", got, n)
	}
	// Every undelivered message is identifiable as a shutdown abort. Queued
	// ones get ErrAborted itself; the two in flight get a wrapped transport
	// error (*url.Error) that still matches ErrAborted.
	inFlight := 0
	for _, fl := range f.list {
		if !errors.Is(fl.err, notifier.ErrAborted) {
			t.Errorf("error %v does not match ErrAborted", fl.err)
		}
		var ue *url.Error
		if errors.As(fl.err, &ue) {
			inFlight++
		}
	}
	if inFlight != 2 {
		t.Errorf("%d in-flight cancellations, want 2", inFlight)
	}
}

// TestConcurrentNotifyAndClose checks there is no send-on-closed-channel panic
// and that every accepted message has exactly one outcome. Run with -race.
func TestConcurrentNotifyAndClose(t *testing.T) {
	var delivered atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		delivered.Add(1)
	}))
	defer srv.Close()
	var failed atomic.Int64
	c, err := notifier.New(notifier.Config{URL: srv.URL, Workers: 4, QueueSize: 16,
		OnError: func(string, error) { failed.Add(1) }})
	if err != nil {
		t.Fatal(err)
	}

	var accepted atomic.Int64
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			for i := range 200 {
				switch err := c.Notify(fmt.Sprint(g, "-", i)); {
				case err == nil:
					accepted.Add(1)
				case errors.Is(err, notifier.ErrQueueFull), errors.Is(err, notifier.ErrClosed):
				default:
					t.Errorf("unexpected Notify error %v", err)
				}
			}
		})
	}
	// Several concurrent Close calls racing with the submitters.
	for range 3 {
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := c.Close(ctx); err != nil {
				t.Errorf("Close: %v", err)
			}
		})
	}
	wg.Wait()
	if a, d, f := accepted.Load(), delivered.Load(), failed.Load(); a != d+f {
		t.Errorf("accepted=%d but delivered=%d + failed=%d", a, d, f)
	}
}

// settledGoroutines waits until the goroutine count stops falling (earlier
// tests' servers and connections finish tearing down) and returns it.
func settledGoroutines() int {
	n := runtime.NumGoroutine()
	for range 50 {
		time.Sleep(10 * time.Millisecond)
		m := runtime.NumGoroutine()
		if m >= n {
			return m
		}
		n = m
	}
	return n
}

func TestCloseLeavesNoGoroutinesBehind(t *testing.T) {
	srv, _ := newRecordingServer(t)
	before := settledGoroutines()

	c, err := notifier.New(notifier.Config{URL: srv.URL, Workers: 16})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 32 {
		_ = c.Notify(fmt.Sprint(i))
	}
	closeClient(t, c)

	// Worker goroutines exit before Close returns; idle keep-alive
	// connection goroutines are torn down asynchronously, so poll briefly.
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			t.Fatalf("goroutines: before=%d after=%d", before, runtime.NumGoroutine())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRedirectIsAFailureNotASilentGET(t *testing.T) {
	var gets atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			gets.Add(1)
		}
	}))
	defer target.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer srv.Close()

	f := newFailures()
	c, err := notifier.New(notifier.Config{URL: srv.URL, OnError: f.handler})
	if err != nil {
		t.Fatal(err)
	}
	defer closeClient(t, c)
	if err := c.Notify("payload"); err != nil {
		t.Fatal(err)
	}
	var se *notifier.StatusError
	if got := f.next(t); !errors.As(got.err, &se) || se.StatusCode != http.StatusFound {
		t.Errorf("err = %v, want *StatusError{302}", got.err)
	}
	if gets.Load() != 0 {
		t.Error("redirect was followed with a GET")
	}
}

func TestNotifyAfterCloseIsErrClosedEvenForOversizedMessage(t *testing.T) {
	srv, _ := newRecordingServer(t)
	c, err := notifier.New(notifier.Config{URL: srv.URL, MaxMessageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	closeClient(t, c)
	if err := c.Notify("too long"); !errors.Is(err, notifier.ErrClosed) {
		t.Errorf("Notify = %v, want ErrClosed", err)
	}
}
