// Command notify reads messages from standard input, one per line, and
// sends each to an HTTP receiver through the notifier library.
package main

import (
	"os"
	"os/signal"
	"syscall"
)

func main() {
	installSIGPIPESink()
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// installSIGPIPESink registers SIGPIPE on a channel that is never read and
// never stopped, before any write to stdout or stderr. A write to a broken
// stdout or stderr pipe then fails with EPIPE instead of killing the
// process (AD10 DR7, D19).
func installSIGPIPESink() {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
}
