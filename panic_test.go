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

const panicChildEnv = "NOTIFIER_PANIC_CHILD"

// LIB-X1 (D14): a panicking ErrorHandler is not recovered by the library: it
// terminates the process with Go's panic output (exit status 2), from the
// worker goroutine that called it. The handler runs in a re-executed child
// process, which writes NOTIFY_RETURNED to stderr once Notify returned nil
// and then waits forever.
func TestHandlerPanic_TerminatesProcess(t *testing.T) {
	if os.Getenv(panicChildEnv) == "1" {
		panicChild() // never returns: the handler's panic ends the process
	}
	// Bounded: a child whose panic was recovered would block forever.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := reexecTest(ctx, "TestHandlerPanic_TerminatesProcess", panicChildEnv+"=1", "GOTRACEBACK=single")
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
// panics on a worker goroutine.
func panicChild() {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	c, err := notifier.New(notifier.Config{
		URL:          srv.URL + "/notify",
		ErrorHandler: func(notifier.Failure) { panic("notifier-panic-marker") },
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
	select {} // the handler's panic ends the process
}
