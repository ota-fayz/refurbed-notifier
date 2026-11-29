package cli

import (
	"errors"
	"strings"
	"testing"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// testURL is a valid receiver URL; cli only checks that one is given.
const testURL = "http://receiver.example/notify"

// parse parses args with --url testURL first.
func parse(t *testing.T, args ...string) (Options, error) {
	t.Helper()
	return Parse(append([]string{"--url", testURL}, args...))
}

// EXE-F5 (D23 C3): -i/--interval takes Go duration syntax, defaults to 5s,
// and must be strictly positive.
func TestCLI_Interval(t *testing.T) {
	for _, c := range []struct {
		args []string
		want time.Duration
	}{
		{nil, 5 * time.Second},
		{[]string{"-i", "1ns"}, time.Nanosecond},
		{[]string{"--interval", "500ms"}, 500 * time.Millisecond},
		{[]string{"-interval", "1m"}, time.Minute},
		{[]string{"--i", "2s"}, 2 * time.Second},
	} {
		o, err := parse(t, c.args...)
		if err != nil || o.Interval != c.want {
			t.Errorf("%q: interval %v, err %v; want %v", c.args, o.Interval, err, c.want)
		}
	}
	for _, v := range []string{"0", "-1s", "abc", ""} {
		_, err := parse(t, "--interval", v)
		var ue *UsageError
		if !errors.As(err, &ue) {
			t.Errorf("--interval %q: err %v, want a UsageError", v, err)
		}
	}
}

// EXE-C4 (D23 C5, D26): the four tuning flags reach the library's Config
// unchanged; omitted or 0 leaves 0, the library default. cli does not
// validate them: the library is the one source of truth.
func TestCLI_TuningPassThrough(t *testing.T) {
	o, err := parse(t, "--timeout", "250ms", "--concurrency", "3", "--queue-capacity", "7", "--max-message-size", "4096")
	if err != nil {
		t.Fatal(err)
	}
	want := notifier.Config{URL: testURL, ContentType: "text/plain; charset=utf-8", RequestTimeout: 250 * time.Millisecond, MaxConcurrency: 3, QueueCapacity: 7, MaxMessageSize: 4096}
	if o.Library.URL != want.URL || o.Library.ContentType != want.ContentType || o.Library.RequestTimeout != want.RequestTimeout ||
		o.Library.MaxConcurrency != want.MaxConcurrency || o.Library.QueueCapacity != want.QueueCapacity || o.Library.MaxMessageSize != want.MaxMessageSize {
		t.Errorf("library config %+v, want %+v", o.Library, want)
	}

	for name, args := range map[string][]string{
		"omitted":     nil,
		"explicit 0s": {"--timeout", "0", "--concurrency", "0", "--queue-capacity", "0", "--max-message-size", "0"},
	} {
		o, err := parse(t, args...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if l := o.Library; l.RequestTimeout != 0 || l.MaxConcurrency != 0 || l.QueueCapacity != 0 || l.MaxMessageSize != 0 {
			t.Errorf("%s: library config %+v, want every tuning value 0 (the library default)", name, l)
		}
	}

	// Values the library will reject are still passed through as given.
	o, err = parse(t, "--timeout", "-1s", "--concurrency", "-1", "--queue-capacity", "-2", "--max-message-size", "-3")
	if err != nil {
		t.Fatalf("negative tuning values: %v, want them passed to the library", err)
	}
	if l := o.Library; l.RequestTimeout != -time.Second || l.MaxConcurrency != -1 || l.QueueCapacity != -2 || l.MaxMessageSize != -3 {
		t.Errorf("library config %+v, want the negative values unchanged", l)
	}
}

// EXE-X3 (D23 C4): --grace-period takes a duration, defaults to 8s,
// accepts 0, and rejects negatives. Only the parsing: EXE-C3's behaviour,
// and its TestCLI_GracePeriod, are ticket 16's.
func TestCLI_GracePeriodParsing(t *testing.T) {
	for _, c := range []struct {
		args []string
		want time.Duration
	}{
		{nil, 8 * time.Second},
		{[]string{"--grace-period", "0"}, 0},
		{[]string{"--grace-period", "250ms"}, 250 * time.Millisecond},
	} {
		o, err := parse(t, c.args...)
		if err != nil || o.Grace != c.want {
			t.Errorf("%q: grace %v, err %v; want %v", c.args, o.Grace, err, c.want)
		}
	}
	for _, v := range []string{"-1s", "soon"} {
		var ue *UsageError
		if _, err := parse(t, "--grace-period", v); !errors.As(err, &ue) {
			t.Errorf("--grace-period %q: err %v, want a UsageError", v, err)
		}
	}
}

// Spec §4.10: the checks run in a fixed order: flag errors, positional
// arguments, --url presence, interval, then grace period. Each case breaks
// two rules and must report the earlier one.
func TestCLI_CheckOrder(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--colour", "extra"}, "flag provided but not defined: -colour"},
		{[]string{"-i", "0", "extra"}, "unexpected positional argument(s)"},
		{[]string{"-i", "0"}, "--url is required"},
		{[]string{"--url", testURL, "-i", "0", "--grace-period", "-1s"}, "--interval must be greater than 0"},
	} {
		_, err := Parse(c.args)
		var ue *UsageError
		if !errors.As(err, &ue) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: err %v, want the UsageError %q", c.args, err, c.want)
		}
	}
}
