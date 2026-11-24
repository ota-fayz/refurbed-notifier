package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		interval time.Duration
		wantErr  string
	}{
		{"default interval", []string{"--url", "http://x"}, 5 * time.Second, ""},
		{"long flag", []string{"--url=http://x", "--interval=250ms"}, 250 * time.Millisecond, ""},
		{"short flag", []string{"--url", "http://x", "-i", "2s"}, 2 * time.Second, ""},
		{"missing url", []string{"-i", "1s"}, 0, "--url is required"},
		{"bad interval", []string{"--url", "http://x", "-i", "soon"}, 0, "invalid value"},
		{"zero interval", []string{"--url", "http://x", "-i", "0s"}, 0, "must be positive"},
		{"stray argument", []string{"--url", "http://x", "extra"}, 0, "unexpected arguments"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o, err := parseArgs(tt.args, io.Discard)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if o.interval != tt.interval {
				t.Errorf("interval = %v, want %v", o.interval, tt.interval)
			}
		})
	}
}

func TestRunUsageErrors(t *testing.T) {
	var stderr syncBuffer
	if code := run(context.Background(), nil, strings.NewReader(""), &stderr); code != exitUsage {
		t.Errorf("no args: exit %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "--url is required") {
		t.Errorf("stderr = %q", stderr.String())
	}
	if code := run(context.Background(), []string{"--url", "not a url"}, strings.NewReader(""), io.Discard); code != exitUsage {
		t.Errorf("invalid url: exit %d, want %d", code, exitUsage)
	}
	if code := run(context.Background(), []string{"--help"}, strings.NewReader(""), io.Discard); code != exitOK {
		t.Errorf("--help: exit %d, want %d", code, exitOK)
	}
}

// collector is a notification endpoint that records bodies.
type collector struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []string
}

func newCollector(t *testing.T, status int) *collector {
	t.Helper()
	c := &collector{}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.bodies = append(c.bodies, string(b))
		c.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(c.Server.Close)
	return c
}

func (c *collector) got() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.bodies)
}

func TestRunDeliversEveryLine(t *testing.T) {
	srv := newCollector(t, http.StatusOK)
	var stderr syncBuffer
	code := run(context.Background(), []string{"--url", srv.URL, "-i", "1ms"},
		strings.NewReader("first\n\nlast without newline"), &stderr)
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr.String())
	}
	got := srv.got()
	slices.Sort(got) // delivery is concurrent, so arrival order is not guaranteed
	want := []string{"", "first", "last without newline"}
	if !slices.Equal(got, want) {
		t.Errorf("delivered %q, want %q", got, want)
	}
}

// More lines than the library queue holds: the CLI must hit ErrQueueFull,
// keep the excess pending and still deliver everything exactly once.
func TestRunDeliversBurstLargerThanQueue(t *testing.T) {
	srv := newCollector(t, http.StatusOK)
	const n = 3000
	var in strings.Builder
	for i := range n {
		fmt.Fprintln(&in, i)
	}
	var stderr syncBuffer
	code := run(context.Background(), []string{"--url", srv.URL, "-i", "1ms"}, strings.NewReader(in.String()), &stderr)
	if code != exitOK {
		t.Fatalf("exit %d, stderr: %s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "queue full") {
		t.Error("burst never hit the library's queue limit; test does not exercise backpressure")
	}
	got := srv.got()
	if len(got) != n {
		t.Fatalf("delivered %d, want %d", len(got), n)
	}
	seen := map[string]bool{}
	for _, b := range got {
		if seen[b] {
			t.Fatalf("duplicate delivery of %q", b)
		}
		seen[b] = true
	}
}

func TestRunReportsDeliveryFailures(t *testing.T) {
	srv := newCollector(t, http.StatusServiceUnavailable)
	var stderr syncBuffer
	code := run(context.Background(), []string{"--url", srv.URL, "-i", "1ms"}, strings.NewReader("a\nb\n"), &stderr)
	if code != exitIncomplete {
		t.Errorf("exit %d, want %d", code, exitIncomplete)
	}
	out := stderr.String()
	if strings.Count(out, "delivery failed") != 2 || !strings.Contains(out, "503") {
		t.Errorf("stderr should report both failures with status 503:\n%s", out)
	}
}

func TestRunReportsOversizedLine(t *testing.T) {
	srv := newCollector(t, http.StatusOK)
	huge := strings.Repeat("z", 100<<10) // larger than the 64 KiB limit
	var stderr syncBuffer
	code := run(context.Background(), []string{"--url", srv.URL, "-i", "1ms"},
		strings.NewReader("ok\n"+huge+"\nalso ok\n"), &stderr)
	if code != exitIncomplete {
		t.Errorf("exit %d, want %d", code, exitIncomplete)
	}
	got := srv.got()
	slices.Sort(got)
	if !slices.Equal(got, []string{"also ok", "ok"}) {
		t.Errorf("delivered %q", got)
	}
	if !strings.Contains(stderr.String(), "line 2 skipped") {
		t.Errorf("stderr = %q", stderr.String())
	}
}

// gate is an endpoint that holds requests until opened.
type gate struct {
	*httptest.Server
	arrived  chan string
	open     chan struct{}
	finished chan string
}

func newGate(t *testing.T) *gate {
	t.Helper()
	g := &gate{arrived: make(chan string, 100), open: make(chan struct{}), finished: make(chan string, 100)}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		g.arrived <- string(b)
		select {
		case <-g.open:
			g.finished <- string(b)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(g.Server.Close)
	return g
}

func recv(t *testing.T, ch <-chan string, what string) string {
	t.Helper()
	select {
	case s := <-ch:
		return s
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		return ""
	}
}

// Cancelling ctx is what SIGINT does in main. stdin stays open throughout:
// shutdown must not wait for EOF, but must let in-flight deliveries finish.
func TestRunCancelWaitsForInFlightDeliveryThenExits(t *testing.T) {
	g := newGate(t)
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithCancel(context.Background())
	var stderr syncBuffer
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"--url", g.URL, "-i", "1ms"}, pr, &stderr) }()

	io.WriteString(pw, "in flight\n")
	recv(t, g.arrived, "request to arrive")
	cancel()

	select {
	case code := <-done:
		t.Fatalf("run exited (%d) before the in-flight request finished", code)
	case <-time.After(50 * time.Millisecond):
	}
	close(g.open)
	select {
	case code := <-done:
		if code != exitOK {
			t.Errorf("exit %d, want %d; stderr: %s", code, exitOK, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not exit after cancellation")
	}
	if got := recv(t, g.finished, "completed delivery"); got != "in flight" {
		t.Errorf("completed %q", got)
	}
}

func TestRunShutdownDeadlineReportsUndelivered(t *testing.T) {
	g := newGate(t) // never opened
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithCancel(context.Background())
	var stderr syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"--url", g.URL, "-i", "1ms", "--shutdown-timeout", "100ms"}, pr, &stderr)
	}()
	io.WriteString(pw, "stuck\n")
	recv(t, g.arrived, "request to arrive")
	cancel()

	select {
	case code := <-done:
		if code != exitIncomplete {
			t.Errorf("exit %d, want %d", code, exitIncomplete)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown deadline was not enforced")
	}
	out := stderr.String()
	if !strings.Contains(out, "delivery failed") || !strings.Contains(out, "deadline exceeded") {
		t.Errorf("stderr should report the aborted delivery:\n%s", out)
	}
}

// TestMain lets the test binary act as the notify executable, so the real
// signal wiring in main can be tested in a subprocess.
func TestMain(m *testing.M) {
	if os.Getenv("NOTIFY_RUN_MAIN") == "1" {
		os.Args = append([]string{"notify"}, strings.Fields(os.Getenv("NOTIFY_ARGS"))...)
		main()
		return
	}
	os.Exit(m.Run())
}

func TestSIGINTShutsDownGracefully(t *testing.T) {
	srv := newCollector(t, http.StatusOK)
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "NOTIFY_RUN_MAIN=1", "NOTIFY_ARGS=--url "+srv.URL+" -i 10ms")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	var stderr syncBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	io.WriteString(stdin, "before signal\n")
	deadline := time.Now().Add(5 * time.Second)
	for len(srv.got()) == 0 {
		if time.Now().After(deadline) {
			cmd.Process.Kill()
			t.Fatalf("message not delivered; stderr: %s", stderr.String())
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	waitErr := make(chan error, 1)
	go func() { waitErr <- cmd.Wait() }()
	select {
	case err := <-waitErr:
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			t.Fatalf("exit code %d; stderr: %s", exitErr.ExitCode(), stderr.String())
		} else if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		cmd.Process.Kill()
		t.Fatal("process did not exit after SIGINT (stdin still open)")
	}
	if got := srv.got(); !slices.Equal(got, []string{"before signal"}) {
		t.Errorf("delivered %q", got)
	}
}

// The shutdown deadline is for interrupted runs only: after a normal EOF the
// program must wait for every accepted notification, however long the
// endpoint takes, rather than abort deliveries after --shutdown-timeout.
func TestRunAtEOFWaitsForAllDeliveriesBeyondShutdownTimeout(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(30 * time.Millisecond) // slow but healthy endpoint
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, string(b))
		mu.Unlock()
	}))
	defer srv.Close()

	// 40 lines / 8 workers × 30ms ≈ 150ms of draining > 20ms shutdown timeout.
	var in strings.Builder
	for i := range 40 {
		fmt.Fprintln(&in, i)
	}
	var stderr syncBuffer
	code := run(context.Background(), []string{"--url", srv.URL, "-i", "1ms", "--shutdown-timeout", "20ms"},
		strings.NewReader(in.String()), &stderr)
	if code != exitOK {
		t.Fatalf("exit %d; stderr: %s", code, stderr.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 40 {
		t.Errorf("delivered %d of 40", len(got))
	}
}

// A signal during the post-EOF drain starts the shutdown deadline.
func TestRunSignalDuringDrainAppliesShutdownTimeout(t *testing.T) {
	g := newGate(t) // never opened
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stderr syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"--url", g.URL, "-i", "1ms", "--shutdown-timeout", "50ms"},
			strings.NewReader("only line\n"), &stderr) // EOF right away
	}()
	recv(t, g.arrived, "request to arrive")
	select {
	case code := <-done:
		t.Fatalf("run exited (%d) while a delivery was still in flight", code)
	case <-time.After(100 * time.Millisecond): // longer than the shutdown timeout
	}
	cancel()
	select {
	case code := <-done:
		if code != exitIncomplete {
			t.Errorf("exit %d, want %d", code, exitIncomplete)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("signal during drain did not bound shutdown")
	}
}

func TestRunInterruptReportsUnsubmittedLines(t *testing.T) {
	srv := newCollector(t, http.StatusOK)
	in := newLineFeed(t) // stays open
	ctx, cancel := context.WithCancel(context.Background())
	var stderr syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"--url", srv.URL, "-i", "1h"}, in, &stderr)
	}()
	in.write(t, "waiting for a tick 1\nwaiting for a tick 2\n")
	cancel()
	select {
	case code := <-done:
		if code != exitIncomplete {
			t.Errorf("exit %d, want %d", code, exitIncomplete)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not exit")
	}
	if !strings.Contains(stderr.String(), "at least 2 line(s) read but not submitted") {
		t.Errorf("stderr = %q", stderr.String())
	}
	if got := srv.got(); len(got) != 0 {
		t.Errorf("lines were sent after interrupt: %q", got)
	}
}

func TestAbbreviateKeepsUTF8Valid(t *testing.T) {
	msg := strings.Repeat("a", 79) + "é" + "tail" // "é" straddles byte 80
	got := abbreviate(msg)
	if !utf8.ValidString(got) || !strings.HasSuffix(got, "…") {
		t.Errorf("abbreviate = %q", got)
	}
}
