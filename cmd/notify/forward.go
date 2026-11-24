package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"time"

	"notifier"
)

// submitter is the part of *notifier.Client that forward needs. It exists so
// the pacing logic can be tested with a fake that saturates on demand.
type submitter interface {
	Notify(msg string) error
}

// forwardResult counts input lines that were not handed to the client.
type forwardResult struct {
	oversized int  // lines longer than maxLine, skipped and reported
	unsent    int  // lines read but not submitted when ctx was cancelled (a lower bound: the reader may hold more)
	rejected  int  // lines the client refused for a reason other than overload
	readErr   bool // stdin failed with an error other than EOF
}

// forward reads lines from in and submits them to c in input order.
//
// Lines are buffered (at most maxPending) and, on every tick, all buffered
// lines are submitted. A line rejected with notifier.ErrQueueFull stays at the
// head of the buffer and is retried on the next tick, so overload never loses
// or reorders input. While the buffer is full, forward stops taking lines from
// the reader, which then stops reading in: backpressure reaches the producer
// of stdin.
//
// forward returns when in is exhausted and every line has been submitted, or
// when ctx is cancelled; in the latter case lines still buffered are counted
// as unsent and nothing further is submitted (cancellation takes priority over
// a tick that is ready at the same moment).
func forward(ctx context.Context, c submitter, in io.Reader, ticks <-chan time.Time,
	maxLine, maxPending int, logger *log.Logger) forwardResult {
	stop := make(chan struct{})
	defer close(stop) // releases the reader if it is waiting to hand over a line

	lines := make(chan string)
	readRes := make(chan forwardResult, 1)
	go func() { readRes <- readLines(in, maxLine, lines, stop, logger) }()

	var res forwardResult
	var pending []string
	queueFullLogged := false
	for open := true; open || len(pending) > 0; {
		// Checked before every select because select picks randomly among
		// ready cases: a tick or line that is ready at the same moment as
		// cancellation must not be processed.
		if ctx.Err() != nil {
			res.unsent = len(pending)
			return collectRead(res, readRes, !open)
		}
		recv := lines
		if !open || len(pending) >= maxPending {
			recv = nil // a nil channel is never ready: stop consuming input
		}
		select {
		case <-ctx.Done():
			// handled at the top of the loop
		case l, ok := <-recv:
			if !ok {
				open = false
				continue
			}
			pending = append(pending, l)
		case <-ticks:
			var full bool
			pending, full = submitBatch(c, pending, &res, logger)
			if full && !queueFullLogged {
				logger.Printf("notifier queue full; %d line(s) will be retried on the next tick", len(pending))
			}
			queueFullLogged = full
		}
	}
	return collectRead(res, readRes, true)
}

// collectRead merges the reader's counts into res. When the reader has
// finished (wait is true) it waits for them; otherwise the reader may be
// blocked in a Read on stdin that cannot be interrupted, so its counts are
// taken only if already available.
func collectRead(res forwardResult, readRes <-chan forwardResult, wait bool) forwardResult {
	var r forwardResult
	if wait {
		r = <-readRes
	} else {
		select {
		case r = <-readRes:
		default:
		}
	}
	res.oversized, res.readErr = r.oversized, r.readErr
	return res
}

// submitBatch submits pending lines in order until the client reports a full
// queue. It returns the lines still to be submitted and whether the queue was
// full.
func submitBatch(c submitter, pending []string, res *forwardResult, logger *log.Logger) ([]string, bool) {
	for i, msg := range pending {
		err := c.Notify(msg)
		switch {
		case err == nil:
		case errors.Is(err, notifier.ErrQueueFull):
			n := copy(pending, pending[i:])
			clear(pending[n:]) // drop references for the garbage collector
			return pending[:n], true
		default:
			// Not expected: lines are size-checked by readLines and the
			// client is only closed after forward returns.
			res.rejected++
			logger.Printf("line not submitted: %v", err)
		}
	}
	clear(pending)
	return pending[:0], false
}

// readLines splits in into lines and sends them on out until EOF or until stop
// is closed. Line terminators ("\n" or "\r\n") are removed; empty lines are
// kept; a final line without a terminator is kept. Lines longer than maxLine
// bytes are skipped and reported. Closing out signals the end of input.
func readLines(in io.Reader, maxLine int, out chan<- string, stop <-chan struct{}, logger *log.Logger) forwardResult {
	defer close(out)
	var res forwardResult
	// The buffer holds a maximal line plus "\r\n"; anything that does not
	// fit is oversized by construction.
	br := bufio.NewReaderSize(in, maxLine+2)
	for lineNo := 1; ; lineNo++ {
		b, err := br.ReadSlice('\n')
		oversized := false
		if errors.Is(err, bufio.ErrBufferFull) {
			oversized = true
			for errors.Is(err, bufio.ErrBufferFull) { // discard the rest of the line
				_, err = br.ReadSlice('\n')
			}
		}
		if err != nil && !errors.Is(err, io.EOF) {
			logger.Printf("reading stdin: %v", err)
			res.readErr = true
			return res
		}
		atEOF := err != nil
		b = bytes.TrimSuffix(b, []byte("\n"))
		b = bytes.TrimSuffix(b, []byte("\r"))

		switch {
		case oversized || len(b) > maxLine:
			res.oversized++
			logger.Printf("line %d skipped: longer than %d bytes", lineNo, maxLine)
		case atEOF && len(b) == 0:
			// Input ended with "\n" (or was empty): there is no further line.
		default:
			select {
			case out <- string(b): // string() copies; b is reused by br
			case <-stop:
				return res
			}
		}
		if atEOF {
			return res
		}
	}
}
