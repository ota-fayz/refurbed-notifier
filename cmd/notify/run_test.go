package main

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// unreadStdin is a stdin that fails the test if it is ever read: the pre-run
// phase must end before reading begins.
type unreadStdin struct{ t *testing.T }

func (s unreadStdin) Read([]byte) (int, error) {
	s.t.Error("stdin was read")
	return 0, io.EOF
}

// emptyStdin is an empty stdin that records whether it was read.
type emptyStdin struct{ read atomic.Bool }

func (s *emptyStdin) Read([]byte) (int, error) {
	s.read.Store(true)
	return 0, io.EOF
}

// runResult is what one in-process run returned and wrote.
type runResult struct {
	code           int
	stdout, stderr string
}

// runWith calls run in-process with args and stdin.
func runWith(args []string, stdin io.Reader) runResult {
	var stdout, stderr bytes.Buffer
	code := run(args, stdin, &stdout, &stderr)
	return runResult{code, stdout.String(), stderr.String()}
}

// assertUsageFailure fails unless r is a usage failure: exit 2, nothing on
// stdout, and on stderr a "notify: " error containing want, then the usage.
func assertUsageFailure(t *testing.T, r runResult, want string) {
	t.Helper()
	if r.code != 2 {
		t.Errorf("exit %d, want 2", r.code)
	}
	if r.stdout != "" {
		t.Errorf("stdout %q, want nothing", r.stdout)
	}
	first, rest, _ := strings.Cut(r.stderr, "\n")
	if !strings.HasPrefix(first, "notify: ") || !strings.Contains(first, want) {
		t.Errorf("stderr first line %q, want a notify: error containing %q", first, want)
	}
	if !strings.HasPrefix(rest, "usage: notify ") {
		t.Errorf("stderr after the error:\n%s\nwant the usage", rest)
	}
}

// EXE-X3, EXE-F5 (D20, D23): a missing or malformed URL, a bad interval or
// grace period, and any library construction error give exit 2 before stdin
// is read and with no request sent.
func TestRun_Exit2Cases(t *testing.T) {
	recv := newCollector(t)
	for _, c := range []struct {
		name string
		args []string
		want string // in the error line
	}{
		{"missing URL", nil, "--url is required"},
		{"malformed URL", []string{"--url", "http://[::1"}, "URL"},
		{"interval 0", []string{"--url", recv.URL, "-i", "0"}, "--interval must be greater than 0"},
		{"interval -1s", []string{"--url", recv.URL, "--interval", "-1s"}, "--interval must be greater than 0"},
		{"interval abc", []string{"--url", recv.URL, "-i", "abc"}, `invalid value "abc" for flag -i`},
		{"negative grace period", []string{"--url", recv.URL, "--grace-period", "-1s"}, "--grace-period must not be negative"},
		{"unparsable grace period", []string{"--url", recv.URL, "--grace-period", "soon"}, `invalid value "soon" for flag -grace-period`},
		{"library construction error", []string{"--url", recv.URL, "--concurrency", "-1"}, "MaxConcurrency"},
		{"unknown flag", []string{"--url", recv.URL, "--colour"}, "flag provided but not defined: -colour"},
	} {
		t.Run(c.name, func(t *testing.T) {
			assertUsageFailure(t, runWith(c.args, unreadStdin{t}), c.want)
		})
	}
	if n := recv.Received(); n != 0 {
		t.Errorf("receiver got %d requests, want none", n)
	}
}

// EXE-C1 (D23 C1): every invalid URL gives exit 2 before stdin is read and
// with no traffic; the error never repeats the URL. Valid URLs start the run
// with no connectivity check, even when nothing listens there.
func TestRun_URLValidation(t *testing.T) {
	const invalidURL = "URL must be an absolute http or https URL with a non-empty host"
	for name, c := range map[string]struct {
		args []string
		want string
	}{
		"missing":       {nil, "--url is required"},
		"not a url":     {[]string{"--url", "not a url"}, invalidURL},
		"relative path": {[]string{"--url", "/relative/path"}, invalidURL},
		"ftp scheme":    {[]string{"--url", "ftp://host/x"}, invalidURL},
		"no host":       {[]string{"--url", "http://"}, invalidURL},
		"mailto":        {[]string{"--url", "mailto:a@b"}, invalidURL},
	} {
		t.Run("rejected/"+name, func(t *testing.T) {
			args := c.args
			r := runWith(args, unreadStdin{t})
			assertUsageFailure(t, r, c.want)
			if len(args) == 2 && strings.Contains(r.stderr, args[1]) {
				t.Errorf("stderr repeats the URL %q:\n%s", args[1], r.stderr)
			}
		})
	}
	for _, url := range []string{"http://localhost:8080/notify", "https://example.com/x?y=1"} {
		t.Run("accepted/"+url, func(t *testing.T) {
			in := &emptyStdin{}
			r := runWith([]string{"--url", url, "-i", "10ms"}, in)
			if r.code != 0 || !in.read.Load() {
				t.Errorf("exit %d, stdin read %v; want the run to start, read the empty input, and exit 0\nstderr:\n%s", r.code, in.read.Load(), r.stderr)
			}
		})
	}
}

// EXE-C4 (D23 C5): tuning values the library rejects give exit 2, with the
// library's error, before stdin is read and with no traffic.
func TestRun_LibraryRejectsTuning(t *testing.T) {
	recv := newCollector(t)
	for _, c := range []struct {
		flag, value, want string
	}{
		{"--timeout", "-1s", "RequestTimeout"},
		{"--concurrency", "-1", "MaxConcurrency"},
		{"--concurrency", "1000000", "MaxConcurrency"},
		{"--queue-capacity", "-1", "QueueCapacity"},
		{"--max-message-size", "-1", "MaxMessageSize"},
		{"--max-message-size", "1073741824", "MaxMessageSize"},
	} {
		t.Run(c.flag+"="+c.value, func(t *testing.T) {
			r := runWith([]string{"--url", recv.URL, c.flag, c.value}, unreadStdin{t})
			assertUsageFailure(t, r, c.want)
		})
	}
	if n := recv.Received(); n != 0 {
		t.Errorf("receiver got %d requests, want none", n)
	}
}

// EXE-C5 (D23 C7): positional arguments give exit 2 with a usage error, and
// stdin is never read: they are never taken as input files.
func TestCLI_PositionalArgs(t *testing.T) {
	recv := newCollector(t)
	for name, args := range map[string][]string{
		"one file":         {"--url", recv.URL, "messages.txt"},
		"flags after one":  {"--url", recv.URL, "messages.txt", "-i", "1s"},
		"before any flags": {"messages.txt", "--url", recv.URL},
	} {
		t.Run(name, func(t *testing.T) {
			assertUsageFailure(t, runWith(args, unreadStdin{t}), "unexpected positional argument(s); input is read from stdin only")
		})
	}
	if n := recv.Received(); n != 0 {
		t.Errorf("receiver got %d requests, want none", n)
	}
}

// EXE-C6 (D23): help goes to stdout, with nothing on stderr and exit 0;
// a usage error goes to stderr, with nothing on stdout and exit 2.
func TestRun_HelpAndUsageStreams(t *testing.T) {
	for _, flag := range []string{"-h", "--help", "-help"} {
		t.Run(flag, func(t *testing.T) {
			r := runWith([]string{flag}, unreadStdin{t})
			if r.code != 0 || r.stderr != "" || !strings.HasPrefix(r.stdout, "usage: notify ") {
				t.Errorf("exit %d, stderr %q, stdout:\n%s\nwant exit 0, the usage on stdout and nothing on stderr", r.code, r.stderr, r.stdout)
			}
			for _, want := range []string{
				"--url", "--interval", "--grace-period", "--timeout", "--concurrency", "--queue-capacity", "--max-message-size", "--help",
				"(default 5s)", "(default 8s)", "library default 5s", "library default 16", "library default 1024", "library default 65536",
				"0 selects the library default", "Exit status: 0 all delivered, 1 some failed, 2 usage error",
			} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("usage does not contain %q", want)
				}
			}
		})
	}
	t.Run("usage error", func(t *testing.T) {
		assertUsageFailure(t, runWith([]string{"--url"}, unreadStdin{t}), "flag needs an argument: -url")
	})
}

// EXE-C4 (D23 C5): the tuning flags take effect in the run. With
// --max-message-size 10 the reader reports an 11-byte line against that
// limit and sends nothing; with --timeout 100ms a request the receiver never
// answers fails well before the library's 5 s default.
func TestRun_TuningReachesTheRun(t *testing.T) {
	t.Run("max message size", func(t *testing.T) {
		recv := newCollector(t)
		r := runWith([]string{"--url", recv.URL, "-i", "10ms", "--max-message-size", "10"}, strings.NewReader("1234567890\n12345678901\n"))
		if r.code != 1 || !strings.Contains(r.stderr, "notify: line too large: 11 bytes exceeds max 10;") {
			t.Errorf("exit %d, stderr:\n%s\nwant exit 1 and the 11-byte line reported against max 10", r.code, r.stderr)
		}
		if got := recv.Bodies(); !slices.Equal(got, []string{"1234567890"}) {
			t.Errorf("receiver got %q, want only the 10-byte line", got)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		recv := hangingReceiver(t)
		start := time.Now()
		r := runWith([]string{"--url", recv.URL, "-i", "10ms", "--timeout", "100ms"}, strings.NewReader("one\n"))
		if took := time.Since(start); r.code != 1 || counter(summaryIn(r.stderr), "failed_transport") != 1 || took >= 2*time.Second {
			t.Errorf("exit %d after %v, stderr:\n%s\nwant exit 1 with failed_transport=1 well within the 5 s default", r.code, took, r.stderr)
		}
	})
}
