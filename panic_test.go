package notifier_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

const (
	panicChildEnv         = "NOTIFIER_PANIC_CHILD"
	panicChildLifetimeEnv = "NOTIFIER_PANIC_CHILD_LIFETIME" // how long the child waits for the panic
)

// LIB-X1 (D14): a panicking ErrorHandler is not recovered by the library: it
// terminates the process with Go's panic output (exit status 2), from the
// worker goroutine that called it. The handler runs in a re-executed child
// process, which writes NOTIFY_RETURNED to stderr once Notify returned nil
// and then waits for the panic, for at most its lifetime.
func TestHandlerPanic_TerminatesProcess(t *testing.T) {
	switch os.Getenv(panicChildEnv) {
	case "1":
		panicChild(true) // never returns: the handler's panic ends the process
	case "no-panic":
		panicChild(false) // never returns: the child's lifetime ends it
	}
	// Bounded: a child whose panic was recovered would block forever.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := reexecTest(ctx, "TestHandlerPanic_TerminatesProcess", panicChildEnv+"=1", panicChildLifetimeEnv+"=20s", "GOTRACEBACK=single")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("the child did not terminate within 30 s: the handler's panic was recovered\nstderr:\n%s", stderr.String())
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Fatalf("child exited with %v, want exit status 2\nstderr:\n%s", err, stderr.String())
	}
	out := stderr.String()
	if !strings.Contains(out, "NOTIFY_RETURNED") {
		t.Errorf("stderr lacks NOTIFY_RETURNED: Notify did not return before the panic\n%s", out)
	}
	_, trace, ok := strings.Cut(out, "panic: notifier-panic-marker")
	if !ok {
		t.Fatalf("stderr lacks the handler's panic\n%s", out)
	}
	if !strings.Contains(trace, "goroutine ") || !strings.Contains(trace, "refurbed-notifier.(*Client).worker(") {
		t.Errorf("the panicking goroutine's stack does not include (*Client).worker\n%s", out)
	}
	if strings.Contains(out, "recovered") {
		t.Errorf("the panic was recovered somewhere\n%s", out)
	}
}

// panicChild runs in the child process: one message fails, and its handler
// panics on a worker goroutine (or, for the harness's own test, returns).
func panicChild(panics bool) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	c, err := notifier.New(notifier.Config{
		URL: srv.URL + "/notify",
		ErrorHandler: func(notifier.Failure) {
			if panics {
				panic("notifier-panic-marker")
			}
		},
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "New:", err)
		os.Exit(3)
	}
	if err := c.Notify([]byte("m")); err != nil {
		fmt.Fprintln(os.Stderr, "Notify:", err)
		os.Exit(3)
	}
	fmt.Fprintln(os.Stderr, "NOTIFY_RETURNED")
	// The handler's panic ends the process. If it doesn't, the child ends
	// itself, so it can't outlive a parent that was killed or timed out.
	lifetime, err := time.ParseDuration(os.Getenv(panicChildLifetimeEnv))
	if err != nil {
		lifetime = 20 * time.Second
	}
	time.Sleep(lifetime)
	fmt.Fprintf(os.Stderr, "the handler's panic did not end the process within %v\n", lifetime)
	os.Exit(4)
}

// The panic child must not outlive its parent. A recovered panic leaves it
// waiting, and the parent's 30 s bound kills it only while the parent is
// alive; a parent ended by go test's -timeout or a signal left it running
// for ever. Here the handler returns, as a recovered panic would: the child
// must end itself after its lifetime, with status 4.
func TestPanicChild_EndsItselfIfThePanicDoesNot(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := reexecTest(ctx, "TestHandlerPanic_TerminatesProcess", panicChildEnv+"=no-panic", panicChildLifetimeEnv+"=200ms")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("the child did not end itself within 10 s\nstderr:\n%s", stderr.String())
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 4 || !strings.Contains(stderr.String(), "NOTIFY_RETURNED") {
		t.Fatalf("child exited with %v, want exit status 4 after NOTIFY_RETURNED\nstderr:\n%s", err, stderr.String())
	}
}
