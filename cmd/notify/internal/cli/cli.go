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
}

// ErrHelp is returned for -h and --help.
var ErrHelp = fmt.Errorf("cli: %w", flag.ErrHelp)

// UsageError is an invalid command line. Its text never contains the --url
// value.
type UsageError struct{ msg string }

func (e *UsageError) Error() string { return e.msg }

// DefaultInterval is the tick interval when -i/--interval is not given.
const DefaultInterval = 5 * time.Second

// Parse parses args (without the program name).
func Parse(args []string) (Options, error) {
	fs := flag.NewFlagSet("notify", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // cli controls all text
	var o Options
	fs.StringVar(&o.Library.URL, "url", "", "")
	fs.DurationVar(&o.Interval, "interval", DefaultInterval, "")
	fs.DurationVar(&o.Interval, "i", DefaultInterval, "")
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
	}
	o.Library.ContentType = "text/plain; charset=utf-8"
	return o, nil
}

// WriteUsage writes the usage text to w, ignoring write errors.
func WriteUsage(w io.Writer) {
	fmt.Fprintf(w, `usage: notify --url URL [-i INTERVAL] < input

Reads messages from standard input, one per line, and sends each to URL.

  --url URL              receiver URL (required)
  -i, --interval DUR     tick interval (default %v)

Exit status: 0 all delivered, 1 some failed, 2 usage error.
`, DefaultInterval)
}
