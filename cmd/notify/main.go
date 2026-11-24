// Command notify reads messages from stdin, one per line, and sends them as
// HTTP notifications using the notifier library. Every interval, all lines
// read since the previous tick are submitted.
//
//	usage: notify --url=URL [<flags>]
//
// At EOF, notify waits until every line has been delivered or reported.
// SIGINT (or SIGTERM) triggers a graceful shutdown: reading stops, accepted
// notifications get --shutdown-timeout to be delivered, and anything not
// delivered is reported on stderr. A second SIGINT terminates immediately.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"notifier"
)

// Exit codes.
const (
	exitOK         = 0
	exitIncomplete = 1 // at least one input line was not delivered
	exitUsage      = 2
)

const (
	defaultInterval        = 5 * time.Second
	defaultShutdownTimeout = 10 * time.Second

	maxLineBytes = notifier.DefaultMaxMessageSize // longer lines are skipped
	queueSize    = notifier.DefaultQueueSize      // library queue
	maxPending   = queueSize                      // lines buffered between ticks
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop() // restore default handling: a second SIGINT kills the process
	}()
	code := run(ctx, os.Args[1:], os.Stdin, os.Stderr)
	stop()
	os.Exit(code)
}

type options struct {
	url             string
	interval        time.Duration
	shutdownTimeout time.Duration
}

func parseArgs(args []string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("notify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.url, "url", "", "destination URL for notifications (required)")
	fs.DurationVar(&o.interval, "interval", defaultInterval, "notification interval")
	fs.DurationVar(&o.interval, "i", defaultInterval, "shorthand for --interval")
	fs.DurationVar(&o.shutdownTimeout, "shutdown-timeout", defaultShutdownTimeout,
		"how long to wait for accepted notifications on shutdown")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: notify --url=URL [<flags>]\n\nReads stdin; each line is sent as one notification.\n\nFlags:")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	switch {
	case fs.NArg() > 0:
		return o, fmt.Errorf("unexpected arguments: %q", fs.Args())
	case o.url == "":
		return o, errors.New("--url is required")
	case o.interval <= 0:
		return o, errors.New("--interval must be positive")
	case o.shutdownTimeout <= 0:
		return o, errors.New("--shutdown-timeout must be positive")
	}
	return o, nil
}

// run is main without process globals, so tests can drive it.
func run(ctx context.Context, args []string, stdin io.Reader, stderr io.Writer) int {
	opts, err := parseArgs(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return exitOK
	}
	if err != nil {
		fmt.Fprintf(stderr, "notify: %v\n", err)
		return exitUsage
	}
	logger := log.New(stderr, "notify: ", 0) // *log.Logger is safe for concurrent use

	var failed atomic.Int64
	client, err := notifier.New(notifier.Config{
		URL:            opts.url,
		MaxMessageSize: maxLineBytes,
		QueueSize:      queueSize,
		OnError: func(msg string, err error) {
			failed.Add(1)
			logger.Printf("delivery failed: %v (message: %q)", err, abbreviate(msg))
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "notify: %v\n", err)
		return exitUsage
	}

	ticker := time.NewTicker(opts.interval)
	defer ticker.Stop()
	res := forward(ctx, client, stdin, ticker.C, maxLineBytes, maxPending, logger)
	ticker.Stop()

	if res.unsent > 0 {
		logger.Printf("interrupted: at least %d line(s) read but not submitted", res.unsent)
	}

	// Drain the library. After a normal EOF this waits for every accepted
	// notification (each request is bounded by the library's request
	// timeout). The --shutdown-timeout deadline starts only once a signal
	// arrives — immediately if it already has. It must not simply derive
	// from ctx: after SIGINT that is already cancelled, which would turn a
	// graceful shutdown into an abort.
	drainCtx, cancelDrain := context.WithCancel(context.Background())
	defer cancelDrain()
	stopWatch := context.AfterFunc(ctx, func() {
		logger.Printf("shutting down: waiting up to %v for accepted notifications (Ctrl-C again to quit now)", opts.shutdownTimeout)
		time.AfterFunc(opts.shutdownTimeout, cancelDrain)
	})
	defer stopWatch()
	if err := client.Close(drainCtx); err != nil {
		logger.Printf("shutdown deadline exceeded; undelivered notifications were reported above")
	}

	if failed.Load() > 0 || res != (forwardResult{}) {
		return exitIncomplete
	}
	return exitOK
}

// abbreviate shortens long messages for log output without splitting a
// UTF-8 sequence.
func abbreviate(msg string) string {
	const limit = 80
	if len(msg) <= limit {
		return msg
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut] + "…"
}
