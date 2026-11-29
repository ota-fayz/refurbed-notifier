// Package cli parses the executable's command line (spec §4.10).
package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// Options is a parsed command line.
type Options struct {
	Library  notifier.Config // ErrorHandler is set by the caller
	Interval time.Duration
	Grace    time.Duration
}

// ErrHelp is returned for -h and --help.
var ErrHelp = fmt.Errorf("cli: %w", flag.ErrHelp)

// UsageError is an invalid command line. Its text never contains the --url
// value.
type UsageError struct{ msg string }

func (e *UsageError) Error() string { return e.msg }

// Defaults of the flags whose default is not 0 (the library default).
const (
	DefaultInterval    = 5 * time.Second // -i/--interval
	DefaultGracePeriod = 8 * time.Second // --grace-period
)

// Parse parses args (without the program name).
func Parse(args []string) (Options, error) {
	fs := flag.NewFlagSet("notify", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // cli controls all text
	var o Options
	fs.StringVar(&o.Library.URL, "url", "", "")
	fs.DurationVar(&o.Interval, "interval", DefaultInterval, "")
	fs.DurationVar(&o.Interval, "i", DefaultInterval, "")
	fs.DurationVar(&o.Grace, "grace-period", DefaultGracePeriod, "")
	// The tuning flags are passed to the library as given; 0 selects its
	// default, and the library validates them (D23 C5).
	fs.DurationVar(&o.Library.RequestTimeout, "timeout", 0, "")
	fs.IntVar(&o.Library.MaxConcurrency, "concurrency", 0, "")
	fs.IntVar(&o.Library.QueueCapacity, "queue-capacity", 0, "")
	fs.IntVar(&o.Library.MaxMessageSize, "max-message-size", 0, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return Options{}, ErrHelp
		}
		return Options{}, &UsageError{err.Error()}
	}
	switch {
	case fs.NArg() > 0:
		return Options{}, &UsageError{"unexpected positional argument(s); input is read from stdin only"}
	case o.Library.URL == "":
		return Options{}, &UsageError{"--url is required"}
	case o.Interval <= 0:
		return Options{}, &UsageError{"--interval must be greater than 0"}
	case o.Grace < 0:
		return Options{}, &UsageError{"--grace-period must not be negative"}
	}
	o.Library.ContentType = "text/plain; charset=utf-8"
	return o, nil
}

// WriteUsage writes the usage text to w, ignoring write errors.
func WriteUsage(w io.Writer) {
	fmt.Fprintf(w, `usage: notify --url URL [flags] < input

Reads messages from standard input, one per line, and sends each to URL.

  --url URL                 receiver URL, http or https (required); userinfo
                            (https://user:password@host/path) is sent as Basic
                            auth, which is not encrypted by itself: use https
  -i, --interval DUR        tick interval, > 0 (default %v)
  --grace-period DUR        time to finish delivering after the first SIGINT
                            or SIGTERM, >= 0 (default %v)
  --timeout DUR             per-notification timeout
                            (default 0: library default %v)
  --concurrency N           notifications in flight at once
                            (default 0: library default %d)
  --queue-capacity N        messages queued in the library
                            (default 0: library default %d)
  --max-message-size BYTES  longest message in bytes; longer lines are skipped
                            (default 0: library default %d)
  -h, --help                print this help to stdout and exit 0

For the four tuning flags, 0 selects the library default.

Exit status: 0 all delivered, 1 some failed, 2 usage error,
130 or 143 after SIGINT or SIGTERM.
`, DefaultInterval, DefaultGracePeriod, notifier.DefaultRequestTimeout, notifier.DefaultMaxConcurrency, notifier.DefaultQueueCapacity, notifier.DefaultMaxMessageSize)
}
