package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

// The userinfo in every test URL, and the Basic value it makes.
const (
	userinfoName, userinfoPassword = "alice", "s3cret"
	basicValue                     = "Basic YWxpY2U6czNjcmV0" // base64("alice:s3cret")
	threeLines                     = "one\ntwo\nthree\n"
)

// withCredentials returns url, an http or https URL, with the test's
// userinfo added.
func withCredentials(url string) string {
	scheme, rest, _ := strings.Cut(url, "://")
	return scheme + "://" + userinfoName + ":" + userinfoPassword + "@" + rest
}

// assertNoCredentials fails if the username, the password or their Basic
// value appears anywhere in the child's stdout or stderr.
func assertNoCredentials(t *testing.T, c *child) {
	t.Helper()
	for stream, out := range map[string]string{"stdout": c.stdout.String(), "stderr": c.stderr.String()} {
		for _, secret := range []string{userinfoName, userinfoPassword, strings.TrimPrefix(basicValue, "Basic ")} {
			if strings.Contains(out, secret) {
				t.Errorf("%s contains %q:\n%s", stream, secret, out)
			}
		}
	}
}

// authHeaders records the Authorization header of each request, safely for
// the receiver's handlers and the test.
type authHeaders struct {
	mu     sync.Mutex
	values []string
}

func (a *authHeaders) record(_ http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.values = append(a.values, r.Header.Get("Authorization"))
}

// Values returns the headers recorded so far, in arrival order.
func (a *authHeaders) Values() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.values)
}

// EXE-C2, part 2 (D23 C2, OQ-2): over HTTPS to a receiver whose certificate
// the child doesn't trust, every message fails in category 2, and neither
// the username nor the password appears in any output.
func TestSubprocess_HTTPSCredentialsRedacted(t *testing.T) {
	recv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(recv.Close)
	c := finished(t, startChild(t, []string{"--url", withCredentials(recv.URL) + "/p", "-i", testInterval, "--timeout", "500ms"},
		fileInput(threeLines)(t)), 1)
	if s := c.summary(); counter(s, "failed_transport") != 3 || counter(s, "delivered") != 0 {
		t.Errorf("summary %q, want failed_transport=3 and delivered=0", s)
	}
	assertNoCredentials(t, c)
}

// EXE-C2, part 3 (D23 C2, SD12): over HTTP the userinfo reaches the receiver
// as a Basic Authorization header on every request, and not in any output.
func TestSubprocess_HTTPAuthorizationReachesReceiver(t *testing.T) {
	auths := &authHeaders{}
	recv := newReceiver(t, auths.record)
	c := finished(t, startChild(t, []string{"--url", withCredentials(recv.URL) + "/p", "-i", testInterval}, fileInput(threeLines)(t)), 0)
	if got, want := auths.Values(), []string{basicValue, basicValue, basicValue}; !slices.Equal(got, want) {
		t.Errorf("Authorization headers %q, want %q on each of the 3 requests", got, want)
	}
	assertNoCredentials(t, c)
}

// EXE-C2 (D23 C2, D29): with userinfo in --url, neither the username nor the
// password appears in stdout or stderr in any scenario: success, failure,
// timeout, usage errors, and shutdown by SIGINT. Until signal handling
// exists (ticket 16), SIGINT ends the child by Go's default action; the
// shutdown case then checks the output it left.
func TestSubprocess_NoCredentialsInOutput(t *testing.T) {
	lines := fileInput(threeLines)
	for _, c := range []struct {
		name string
		run  func(t *testing.T) *child
	}{
		{"success", func(t *testing.T) *child {
			return finished(t, startChild(t, []string{"--url", withCredentials(newCollector(t).URL), "-i", testInterval}, lines(t)), 0)
		}},
		{"failure", func(t *testing.T) *child {
			recv := newStatusCollector(t, http.StatusInternalServerError)
			return finished(t, startChild(t, []string{"--url", withCredentials(recv.URL), "-i", testInterval}, lines(t)), 1)
		}},
		{"timeout", func(t *testing.T) *child {
			recv := hangingReceiver(t)
			return finished(t, startChild(t, []string{"--url", withCredentials(recv.URL), "-i", testInterval, "--timeout", "200ms"}, lines(t)), 1)
		}},
		{"usage error: bad interval", func(t *testing.T) *child {
			return finished(t, startChild(t, []string{"--url", withCredentials("http://127.0.0.1:1/p"), "-i", "abc"}, lines(t)), 2)
		}},
		{"usage error: rejected scheme", func(t *testing.T) *child {
			return finished(t, startChild(t, []string{"--url", withCredentials("ftp://127.0.0.1:1/p")}, lines(t)), 2)
		}},
		{"usage error: rejected tuning", func(t *testing.T) *child {
			return finished(t, startChild(t, []string{"--url", withCredentials("http://127.0.0.1:1/p"), "--concurrency", "-1"}, lines(t)), 2)
		}},
		{"shutdown", func(t *testing.T) *child {
			recv := hangingReceiver(t)
			child := startChild(t, []string{"--url", withCredentials(recv.URL), "-i", testInterval, "--grace-period", "100ms"}, fromPipe())
			child.awaitHook("READY", exitTimeout)
			fmt.Fprint(child.stdin, threeLines)
			child.awaitHook("COMMITTED 3", exitTimeout)
			awaitReceived(t, recv, 1, exitTimeout) // a request is in flight
			if err := child.cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			child.wait(exitTimeout) // until ticket 16, ended by SIGINT itself
			return child
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			assertNoCredentials(t, c.run(t))
		})
	}
}

// finished waits for c to exit by itself and fails unless its status is
// want. It returns c.
func finished(t *testing.T, c *child, want int) *child {
	t.Helper()
	if code := exitStatus(t, c); code != want {
		t.Errorf("exit %d, want %d\nstderr:\n%s", code, want, c.stderr.String())
	}
	return c
}
