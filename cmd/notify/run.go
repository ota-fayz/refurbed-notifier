package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	notifier "github.com/ota-fayz/refurbed-notifier"
	"github.com/ota-fayz/refurbed-notifier/cmd/notify/internal/app"
	"github.com/ota-fayz/refurbed-notifier/cmd/notify/internal/cli"
	"github.com/ota-fayz/refurbed-notifier/cmd/notify/internal/report"
)

// subprocessHooks are test-only hooks (spec §4.9, OQ-6). They are nil in
// production; only TestMain's child branch sets them.
var subprocessHooks struct {
	runPhase func()                   // the run phase has begun
	onCommit func(totalCommitted int) // a line was committed
}

// run is the whole program: it returns the exit status.
func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	opts, err := cli.Parse(args)
	if errors.Is(err, cli.ErrHelp) {
		cli.WriteUsage(stdout)
		return 0
	}
	if err != nil {
		return usageFailure(stderr, err)
	}
	rep := report.New(stderr)
	cfg := opts.Library
	cfg.ErrorHandler = rep.Handle
	client, err := notifier.New(cfg)
	if err != nil {
		return usageFailure(stderr, err) // the library's text never contains the URL
	}
	maxLine := effectiveSize(cfg.MaxMessageSize)

	// The run phase: from here, SIGINT and SIGTERM shut down gracefully
	// (AD9 §1). The channel is never stopped.
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	rep.Start()
	if subprocessHooks.runPhase != nil {
		subprocessHooks.runPhase()
	}
	res := app.Run(app.Deps{
		Notifier: client, Diagnostics: rep, Input: stdin, Signals: sig,
		Interval: opts.Interval, Grace: opts.Grace, MaxLine: maxLine, OnCommit: subprocessHooks.onCommit,
	})
	rep.Finalize(res.Snapshot)
	return res.ExitCode
}

// effectiveSize is the maximum message size S: the configured value, or the
// library default when it is 0.
func effectiveSize(configured int) int {
	if configured == 0 {
		return notifier.DefaultMaxMessageSize
	}
	return configured
}

func usageFailure(stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "notify: %v\n", err)
	cli.WriteUsage(stderr)
	return 2
}
