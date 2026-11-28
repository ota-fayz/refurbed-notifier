package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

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

// notifyUntilExit runs notify against recv with the test interval, waits for
// it to exit by itself, and fails unless the exit status is 0.
func notifyUntilExit(t *testing.T, recv *collector, in childInput) *child {
	t.Helper()
	c := startChild(t, []string{"--url", recv.URL, "-i", testInterval}, in)
	if code := c.wait(exitTimeout); code != 0 {
		t.Fatalf("exit %d, want 0\nstderr:\n%s", code, c.stderr.String())
	}
	return c
}

// EXE-F2: messages are read from standard input, both from a redirected
// file and from an interactive pipe that stays open between writes.
func TestSubprocess_StdinFileAndPipe(t *testing.T) {
	t.Run("redirected file", func(t *testing.T) {
		recv := newCollector(t)
		notifyUntilExit(t, recv, fromFile(writeInput(t, strings.Join(sortedLines("file", 5), "\n")+"\n")))
		if got := recv.Bodies(); !slices.Equal(got, sortedLines("file", 5)) {
			t.Errorf("receiver got %q, want every line once", got)
		}
	})
	t.Run("interactive pipe", func(t *testing.T) {
		recv := newCollector(t)
		c := startChild(t, []string{"--url", recv.URL, "-i", testInterval}, fromPipe())
		c.awaitHook("READY", exitTimeout)
		for i, line := range sortedLines("pipe", 4) {
			fmt.Fprintln(c.stdin, line)
			c.awaitHook(fmt.Sprintf("COMMITTED %d", i+1), exitTimeout) // read while the pipe stays open
			time.Sleep(60 * time.Millisecond)                          // across tick boundaries
		}
		c.stdin.Close() // EOF
		if code := c.wait(exitTimeout); code != 0 {
			t.Fatalf("exit %d, want 0\nstderr:\n%s", code, c.stderr.String())
		}
		if got := recv.Bodies(); !slices.Equal(got, sortedLines("pipe", 4)) {
			t.Errorf("receiver got %q, want every line once", got)
		}
	})
}

// EXE-E1 (D17): with a healthy receiver, `notify --url U < file` exits by
// itself, without any signal, once every line has been delivered, with
// status 0 and a summary that counts every line delivered.
func TestSubprocess_NaturalCompletionExit0(t *testing.T) {
	const n = 50
	recv := newCollector(t)
	c := notifyUntilExit(t, recv, fromFile(writeInput(t, strings.Join(sortedLines("line", n), "\n")+"\n")))
	if got := recv.Bodies(); !slices.Equal(got, sortedLines("line", n)) {
		t.Errorf("receiver got %d messages, want all %d lines exactly once", len(got), n)
	}
	if s := c.summary(); !strings.Contains(s, fmt.Sprintf(" delivered=%d ", n)) || !strings.Contains(s, " drain=completed") {
		t.Errorf("summary %q, want delivered=%d and drain=completed", s, n)
	}
}

// EXE-X1 (D20, D21): a healthy receiver, valid input and no signal give
// exit status 0, including for empty input (zero lines).
func TestSubprocess_Exit0(t *testing.T) {
	for name, content := range map[string]string{
		"empty input":           "",
		"one line":              "only\n",
		"final line without LF": "a\nb",
		"blank lines":           "\n\n\n",
	} {
		t.Run(name, func(t *testing.T) {
			c := notifyUntilExit(t, newCollector(t), fromFile(writeInput(t, content)))
			if c.summary() == "" {
				t.Errorf("no summary on stderr:\n%s", c.stderr.String())
			}
		})
	}
}
