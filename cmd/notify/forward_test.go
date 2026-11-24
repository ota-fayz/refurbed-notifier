package main

import (
	"bytes"
	"context"
	"io"
	"log"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"notifier"
)

// fakeClient records accepted messages and rejects with ErrQueueFull once
// capacity accepted-but-not-drained messages are held.
type fakeClient struct {
	mu       sync.Mutex
	accepted []string
	held     int
	capacity int // 0 means unlimited
}

func (f *fakeClient) Notify(msg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.capacity > 0 && f.held >= f.capacity {
		return notifier.ErrQueueFull
	}
	f.held++
	f.accepted = append(f.accepted, msg)
	return nil
}

// drain simulates the library's workers freeing queue space.
func (f *fakeClient) drain() {
	f.mu.Lock()
	f.held = 0
	f.mu.Unlock()
}

func (f *fakeClient) got() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.accepted)
}

// syncBuffer is a goroutine-safe bytes.Buffer for capturing stderr.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type forwardHarness struct {
	client *fakeClient
	ticks  chan time.Time
	stderr *syncBuffer
	done   chan forwardResult
}

// startForward runs forward in the background with a manual tick channel.
func startForward(t *testing.T, ctx context.Context, in io.Reader, client *fakeClient, maxLine, maxPending int) *forwardHarness {
	t.Helper()
	h := &forwardHarness{client: client, ticks: make(chan time.Time), stderr: &syncBuffer{}, done: make(chan forwardResult, 1)}
	logger := log.New(h.stderr, "", 0)
	go func() {
		h.done <- forward(ctx, client, in, h.ticks, maxLine, maxPending, logger)
	}()
	return h
}

// tick delivers one tick; it blocks until forward's loop receives it.
func (h *forwardHarness) tick(t *testing.T) {
	t.Helper()
	select {
	case h.ticks <- time.Now():
	case r := <-h.done:
		h.done <- r
		t.Fatal("forward returned before tick was delivered")
	case <-time.After(5 * time.Second):
		t.Fatal("forward did not accept tick")
	}
}

func (h *forwardHarness) wait(t *testing.T) forwardResult {
	t.Helper()
	select {
	case r := <-h.done:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("forward did not return")
		return forwardResult{}
	}
}

// tickOrDone delivers one tick and reports false if forward has returned.
func (h *forwardHarness) tickOrDone(t *testing.T) bool {
	t.Helper()
	select {
	case h.ticks <- time.Now():
		return true
	case r := <-h.done:
		h.done <- r
		return false
	case <-time.After(5 * time.Second):
		t.Fatal("forward neither accepted a tick nor returned")
		return false
	}
}

// tickUntilDone ticks until forward returns (after EOF and an empty backlog).
func (h *forwardHarness) tickUntilDone(t *testing.T) forwardResult {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case h.ticks <- time.Now():
		case r := <-h.done:
			return r
		case <-deadline:
			t.Fatal("forward did not finish")
		}
	}
}

func TestForwardSubmitsEachLineInOrderIncludingEmptyAndUnterminated(t *testing.T) {
	client := &fakeClient{}
	h := startForward(t, context.Background(), strings.NewReader("a\n\nb\r\nc"), client, 100, 100)
	r := h.tickUntilDone(t)

	want := []string{"a", "", "b", "c"}
	if got := client.got(); !slices.Equal(got, want) {
		t.Errorf("submitted %q, want %q", got, want)
	}
	if r != (forwardResult{}) {
		t.Errorf("result = %+v, want zero", r)
	}
}

// lineFeed is a stdin stand-in that lets a test know when everything written
// so far has been handed to forward's loop. readLines only asks for more input
// after it has passed on every complete line it holds, and the hand-over
// channel is unbuffered, so "the reader is asking for more" means "all earlier
// lines are pending in the loop".
type lineFeed struct {
	data    chan string
	waiting chan struct{}
	quit    chan struct{}
	buf     string
	acked   bool // the current waiting signal was already consumed by settle
}

func newLineFeed(t *testing.T) *lineFeed {
	f := &lineFeed{data: make(chan string), waiting: make(chan struct{}), quit: make(chan struct{})}
	t.Cleanup(func() { close(f.quit) })
	return f
}

func (f *lineFeed) Read(p []byte) (int, error) {
	if f.buf == "" {
		select {
		case f.waiting <- struct{}{}:
		case <-f.quit:
			return 0, io.EOF
		}
		select {
		case s, ok := <-f.data:
			if !ok {
				return 0, io.EOF
			}
			f.buf = s
		case <-f.quit:
			return 0, io.EOF
		}
	}
	n := copy(p, f.buf)
	f.buf = f.buf[n:]
	return n, nil
}

func (f *lineFeed) awaitReader(t *testing.T) {
	t.Helper()
	if f.acked {
		return
	}
	select {
	case <-f.waiting:
		f.acked = true
	case <-time.After(5 * time.Second):
		t.Fatal("reader did not ask for more input")
	}
}

// write feeds s and waits until every complete line in it is pending.
func (f *lineFeed) write(t *testing.T, s string) {
	t.Helper()
	f.awaitReader(t)
	f.data <- s
	f.acked = false
	f.awaitReader(t)
}

func (f *lineFeed) close(t *testing.T) {
	t.Helper()
	f.awaitReader(t)
	close(f.data)
}

// submitted ticks once more so the previous tick's batch is fully processed
// (forward handles ticks one at a time), then returns what was submitted.
func (h *forwardHarness) submitted(t *testing.T) []string {
	t.Helper()
	h.tickOrDone(t)
	return h.client.got()
}

func TestForwardSubmitsNothingBeforeFirstTick(t *testing.T) {
	in := newLineFeed(t)
	client := &fakeClient{}
	h := startForward(t, context.Background(), in, client, 100, 100)

	in.write(t, "one\ntwo\n")
	if got := client.got(); len(got) != 0 {
		t.Fatalf("submitted %q before first tick", got)
	}
	h.tick(t)
	if got := h.submitted(t); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("after tick submitted %q, want [one two]", got)
	}
	in.close(t)
	h.tickUntilDone(t)
}

func TestForwardSendsLinesReadSinceLastTickAsOneBatchPerTick(t *testing.T) {
	in := newLineFeed(t)
	client := &fakeClient{}
	h := startForward(t, context.Background(), in, client, 100, 100)

	in.write(t, "1\n2\n")
	h.tick(t)
	if got := h.submitted(t); !slices.Equal(got, []string{"1", "2"}) {
		t.Fatalf("after batch 1: %q", got)
	}
	in.write(t, "3\n")
	if got := client.got(); len(got) != 2 {
		t.Fatalf("line 3 submitted before its tick: %q", got)
	}
	h.tick(t)
	if got := h.submitted(t); !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Fatalf("after batch 2: %q", got)
	}
	in.close(t)
	h.tickUntilDone(t)
}

func TestForwardRetriesQueueFullLinesOnNextTickWithoutLosingOrder(t *testing.T) {
	in := newLineFeed(t)
	client := &fakeClient{capacity: 2}
	h := startForward(t, context.Background(), in, client, 100, 100)

	in.write(t, "1\n2\n3\n4\n5\n")
	in.close(t)
	h.tick(t) // submits 1 and 2, then the (fake) queue is full
	if got := h.submitted(t); !slices.Equal(got, []string{"1", "2"}) {
		t.Fatalf("first batch %q, want [1 2]", got)
	}
	for {
		client.drain() // workers free the queue
		if !h.tickOrDone(t) {
			break
		}
	}
	if got := client.got(); !slices.Equal(got, []string{"1", "2", "3", "4", "5"}) {
		t.Errorf("submitted %q, want 1..5 in order", got)
	}
	if r := h.wait(t); r != (forwardResult{}) {
		t.Errorf("result = %+v, want zero (nothing lost)", r)
	}
	if !strings.Contains(h.stderr.String(), "queue full") {
		t.Errorf("stderr %q does not mention queue full", h.stderr.String())
	}
}

func TestForwardReportsAndSkipsOversizedLines(t *testing.T) {
	long := strings.Repeat("x", 50)
	in := "ok1\n" + long + "\nok2\n" + long // last oversized line has no newline
	client := &fakeClient{}
	h := startForward(t, context.Background(), strings.NewReader(in), client, 20, 100)
	r := h.tickUntilDone(t)

	if got := client.got(); !slices.Equal(got, []string{"ok1", "ok2"}) {
		t.Errorf("submitted %q, want [ok1 ok2]", got)
	}
	if r.oversized != 2 {
		t.Errorf("oversized = %d, want 2", r.oversized)
	}
	if s := h.stderr.String(); !strings.Contains(s, "line 2 ") || !strings.Contains(s, "line 4 ") {
		t.Errorf("stderr %q should name lines 2 and 4", s)
	}
}

func TestForwardAcceptsLineOfExactlyMaxLength(t *testing.T) {
	exact := strings.Repeat("y", 20)
	client := &fakeClient{}
	h := startForward(t, context.Background(), strings.NewReader(exact+"\r\n"+exact), client, 20, 100)
	if r := h.tickUntilDone(t); r.oversized != 0 {
		t.Errorf("oversized = %d, want 0", r.oversized)
	}
	if got := client.got(); !slices.Equal(got, []string{exact, exact}) {
		t.Errorf("submitted %q", got)
	}
}

func TestForwardStopsOnCancelAndReportsUnsubmittedLines(t *testing.T) {
	in := newLineFeed(t) // never closed: cancellation must not wait for EOF
	ctx, cancel := context.WithCancel(context.Background())
	client := &fakeClient{}
	h := startForward(t, ctx, in, client, 100, 100)

	in.write(t, "sent\n")
	h.tick(t)
	if got := h.submitted(t); !slices.Equal(got, []string{"sent"}) {
		t.Fatalf("submitted %q, want [sent]", got)
	}
	in.write(t, "pending1\npending2\n")
	cancel()

	r := h.wait(t)
	if got := client.got(); !slices.Equal(got, []string{"sent"}) {
		t.Errorf("submitted %q after cancel, want [sent]", got)
	}
	if r.unsent != 2 {
		t.Errorf("unsent = %d, want 2", r.unsent)
	}
}

func TestForwardStopsReadingWhenPendingIsFull(t *testing.T) {
	in := newLineFeed(t)
	client := &fakeClient{capacity: 1}
	h := startForward(t, context.Background(), in, client, 100, 2)

	in.write(t, "1\n2\n") // fills pending (maxPending = 2)
	in.awaitReader(t)
	in.data <- "3\n" // the reader takes it but cannot hand it over ...
	in.acked = false
	select {
	case <-in.waiting: // ... so it must not ask for more input
		t.Fatal("reader asked for more input while pending was full")
	case <-time.After(50 * time.Millisecond):
	}
	h.tick(t) // "1" accepted, "2" hits the full queue; pending has room again
	in.awaitReader(t)
	in.close(t)
	for {
		client.drain()
		if !h.tickOrDone(t) {
			break
		}
	}
	if got := client.got(); !slices.Equal(got, []string{"1", "2", "3"}) {
		t.Errorf("submitted %q, want [1 2 3]", got)
	}
}
