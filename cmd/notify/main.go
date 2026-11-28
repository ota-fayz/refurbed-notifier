// Command notify reads messages from standard input, one per line, and
// sends each to an HTTP receiver through the notifier library.
package main

import "os"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
