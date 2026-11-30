package main

// The subprocess harness (spec §5.4, AD11 PK6, OQ-6). TestMain re-executes
// the test binary as the notify process: with NOTIFY_SUBPROCESS=1 it runs
// run(NOTIFY_ARGS) on the real stdin, stdout and stderr and exits with its
// status, never calling m.Run. Only that child branch sets subprocessHooks;
// they report READY and COMMITTED <n> on fd 3.

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	subprocessEnv = "NOTIFY_SUBPROCESS"
	argsEnv       = "NOTIFY_ARGS"
	harnessError  = 125 // the child could not start run
)

func TestMain(m *testing.M) {
	if os.Getenv(subprocessEnv) == "1" {
		os.Exit(childMain())
	}
	os.Exit(m.Run())
}

// childMain is the child process: it installs the hooks on fd 3 and runs
// the program.
func childMain() int {
	installSIGPIPESink() // as main does, before any output (AD10 DR7)
	var args []string
	if err := json.Unmarshal([]byte(os.Getenv(argsEnv)), &args); err != nil {
		fmt.Fprintf(os.Stderr, "harness: bad %s: %v\n", argsEnv, err)
		return harnessError
	}
	hooks := os.NewFile(3, "hooks")
	if hooks == nil {
		fmt.Fprintln(os.Stderr, "harness: fd 3 is not a valid descriptor")
		return harnessError
	}
	if _, err := hooks.Stat(); err != nil {
		fmt.Fprintf(os.Stderr, "harness: fd 3: %v\n", err)
		return harnessError
	}
	var mu sync.Mutex
	say := func(format string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		fmt.Fprintf(hooks, format+"\n", a...)
	}
	subprocessHooks.runPhase = func() { say("READY") }
	subprocessHooks.onCommit = func(n int) { say("COMMITTED %d", n) }
	return run(args, os.Stdin, os.Stdout, os.Stderr)
}

// lockedBuffer is a bytes.Buffer safe for a writer goroutine and a reader.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// childInput says where the child's stdin comes from.
type childInput struct{ file string }

// fromFile makes the file at path the child's stdin (a redirected file).
func fromFile(path string) childInput { return childInput{file: path} }

// fromPipe makes an os.Pipe the child's stdin; the test writes to
// child.stdin and closes it for EOF.
func fromPipe() childInput { return childInput{} }

// child is a running notify process.
type child struct {
	t              *testing.T
	cmd            *exec.Cmd
	stdin          *os.File     // the pipe's write end, for fromPipe; nil otherwise
	stdout, stderr lockedBuffer // with withStderr, stderr stays empty
	stderrFile     *os.File

	mu       sync.Mutex
	hooks    []string      // every line the child wrote on fd 3, drained continuously
	changed  chan struct{} // closed and replaced whenever hooks grows or fd 3 closes
	hooksEOF bool

	done  chan struct{}
	state *os.ProcessState // set when done is closed
}

// childOption changes how a child is started.
type childOption func(*child)

// withStderr makes f the child's stderr instead of a captured buffer: a pipe
// nobody reads, or whose read end is closed. The parent's copy is closed
// once the child has started.
func withStderr(f *os.File) childOption {
	return func(c *child) { c.cmd.Stderr, c.stderrFile = f, f }
}

// startChild starts notify with args.
func startChild(t *testing.T, args []string, in childInput, opts ...childOption) *child {
	t.Helper()
	encoded, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	c := &child{t: t, changed: make(chan struct{}), done: make(chan struct{})}
	c.cmd = exec.Command(os.Args[0], "-test.run=^$")
	c.cmd.Env = append(withoutProxyVars(os.Environ()), subprocessEnv+"=1", argsEnv+"="+string(encoded))
	c.cmd.Stdout, c.cmd.Stderr = &c.stdout, &c.stderr
	for _, o := range opts {
		o(c)
	}

	var closeAfterStart []*os.File // the child keeps its own copies
	if c.stderrFile != nil {
		closeAfterStart = append(closeAfterStart, c.stderrFile)
	}
	if in.file != "" {
		f, err := os.Open(in.file)
		if err != nil {
			t.Fatal(err)
		}
		c.cmd.Stdin = f
		closeAfterStart = append(closeAfterStart, f)
	} else {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		c.cmd.Stdin, c.stdin = r, w
		closeAfterStart = append(closeAfterStart, r)
		t.Cleanup(func() { w.Close() })
	}
	hr, hw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	c.cmd.ExtraFiles = []*os.File{hw} // fd 3 in the child
	closeAfterStart = append(closeAfterStart, hw)
	err = c.cmd.Start()
	for _, f := range closeAfterStart {
		f.Close()
	}
	if err != nil {
		hr.Close()
		t.Fatal(err)
	}
	go c.drainHooks(hr)
	go func() {
		c.cmd.Wait() // the exit status is in ProcessState
		c.state = c.cmd.ProcessState
		close(c.done)
	}()
	t.Cleanup(func() {
		select {
		case <-c.done:
		default:
			c.cmd.Process.Kill()
			<-c.done
		}
	})
	return c
}

// drainHooks records every fd-3 line as soon as it is written, so the
// child's event loop never blocks on its hook writes.
func (c *child) drainHooks(r *os.File) {
	defer r.Close()
	s := bufio.NewScanner(r)
	for {
		more := s.Scan()
		c.mu.Lock()
		if more {
			c.hooks = append(c.hooks, s.Text())
		} else {
			c.hooksEOF = true
		}
		close(c.changed)
		c.changed = make(chan struct{})
		c.mu.Unlock()
		if !more {
			return
		}
	}
}

// awaitHook waits until the child has reported want on fd 3.
func (c *child) awaitHook(want string, timeout time.Duration) {
	c.t.Helper()
	deadline := time.After(timeout)
	for {
		c.mu.Lock()
		seen, eof, changed := slices.Contains(c.hooks, want), c.hooksEOF, c.changed
		c.mu.Unlock()
		switch {
		case seen:
			return
		case eof:
			c.t.Fatalf("child closed fd 3 before reporting %q\nstderr:\n%s", want, c.stderr.String())
		}
		select {
		case <-changed:
		case <-deadline:
			c.t.Fatalf("child did not report %q within %v\nstderr:\n%s", want, timeout, c.stderr.String())
		}
	}
}

// wait waits for the child to exit by itself and returns its exit status
// (-1 if a signal ended it; the ProcessState says which).
func (c *child) wait(timeout time.Duration) int {
	c.t.Helper()
	select {
	case <-c.done:
		return c.state.ExitCode()
	case <-time.After(timeout):
		c.t.Fatalf("child did not exit by itself within %v\nstderr:\n%s", timeout, c.stderr.String())
		return -1
	}
}

// summary returns the child's summary line from stderr, or "".
func (c *child) summary() string { return summaryIn(c.stderr.String()) }

// withoutProxyVars drops inherited proxy variables (and REQUEST_METHOD,
// under which net/http ignores HTTP_PROXY), so the child talks to the local
// receiver directly. It mirrors the library tests' helper of the same name,
// which lives in another package.
func withoutProxyVars(env []string) []string {
	return slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "REQUEST_METHOD", subprocessEnv, argsEnv:
			return true
		}
		return false
	})
}

// collector is a receiver that records every message it is sent.
type collector struct {
	*httptest.Server
	mu     sync.Mutex
	bodies []string
}

// newCollector returns a receiver that answers every request with 200.
func newCollector(t *testing.T) *collector { return newStatusCollector(t, http.StatusOK) }

// newStatusCollector returns a receiver that answers every request with
// status.
func newStatusCollector(t *testing.T, status int) *collector {
	return newReceiver(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) })
}

// newReceiver returns a receiver that records each message, then lets
// answer respond to the request.
func newReceiver(t *testing.T, answer http.HandlerFunc) *collector {
	t.Helper()
	c := &collector{}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body) // read in full first: only then does the server notice a client closing
		c.mu.Lock()
		c.bodies = append(c.bodies, string(b))
		c.mu.Unlock()
		answer(w, r)
	}))
	t.Cleanup(c.Close)
	return c
}

// Received returns how many requests have arrived so far.
func (c *collector) Received() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.bodies)
}

// Bodies returns the received messages, sorted (no ordering contract).
func (c *collector) Bodies() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := slices.Clone(c.bodies)
	slices.Sort(out)
	return out
}

// writeInput writes content to a temporary file and returns its path.
func writeInput(t *testing.T, content string) string {
	t.Helper()
	p := t.TempDir() + "/input.txt"
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const (
	testInterval = "50ms"           // short ticks keep the subprocess tests fast
	exitTimeout  = 10 * time.Second // generous bound for a child to exit by itself
)

// sortedLines returns n lines named prefix-NNN, sorted, for comparison with
// collector.Bodies.
func sortedLines(prefix string, n int) []string {
	out := make([]string, n)
	for i := range n {
		out[i] = fmt.Sprintf("%s-%03d", prefix, i)
	}
	slices.Sort(out)
	return out
}

// awaitReceived waits until recv has received n requests.
func awaitReceived(t *testing.T, recv *collector, n int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for recv.Received() < n {
		if time.Now().After(deadline) {
			t.Fatalf("receiver got %d requests within %v, want %d", recv.Received(), timeout, n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// summaryIn returns the summary line in stderr output, or "".
func summaryIn(stderr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		if strings.HasPrefix(line, "notify: summary: ") {
			return line
		}
	}
	return ""
}

// counter returns the value of name=N in a summary line, or -1.
func counter(summary, name string) int {
	m := regexp.MustCompile(` ` + name + `=(\d+)`).FindStringSubmatch(summary)
	if m == nil {
		return -1
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// exitStatus fails unless the child exited by itself (not by a signal such
// as SIGPIPE) and returns its status.
func exitStatus(t *testing.T, c *child) int {
	t.Helper()
	code := c.wait(exitTimeout)
	if !c.state.Exited() {
		t.Fatalf("child ended by %v, want it to exit by itself", c.state)
	}
	return code
}

// hangingReceiver answers no request: each one waits until the client gives
// up on it, or the test ends. It records the messages.
func hangingReceiver(t *testing.T) *collector {
	t.Helper()
	release := make(chan struct{})
	c := newReceiver(t, func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	t.Cleanup(func() { close(release) }) // runs before the server closes
	return c
}

// fileInput returns an input that is a file holding content.
func fileInput(content string) func(*testing.T) childInput {
	return func(t *testing.T) childInput { return fromFile(writeInput(t, content)) }
}
