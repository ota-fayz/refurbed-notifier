package notifier

import "errors"

// worker processes admitted messages one at a time until work is closed and
// empty (spec §4.5). scratch is this worker's fixed drain buffer.
func (c *Client) worker(scratch []byte) {
	for msg := range c.work {
		// Attempt-start boundary (AD3 §3): reading the state under mu is the
		// linearisation point between "attempt started" and "not attempted".
		c.mu.Lock()
		interrupted := c.state == interrupting
		c.mu.Unlock()

		var cause error
		if interrupted {
			cause = ErrNotAttempted
		} else {
			cause = c.attempt(msg, scratch)
		}
		if cause != nil {
			c.handler(Failure{message: msg, cause: cause}) // no recover (D14)
		}

		c.mu.Lock()
		c.unfinished--
		c.mu.Unlock()
		if c.hooks.onOutcome != nil {
			c.hooks.onOutcome(outcomeOf(cause))
		}
	}
	c.exit()
}

// exit is the worker exit path. The last worker fixes the shared result,
// closes every connection, and wakes every Close caller.
func (c *Client) exit() {
	c.mu.Lock()
	c.liveWorkers--
	last := c.liveWorkers == 0
	if last {
		if c.state == interrupting {
			c.result = &interruptedError{trigger: c.trigger}
		}
		c.state = finished
	}
	c.mu.Unlock()
	if !last {
		return
	}
	c.cancelLifetime(ErrClosed) // releases context resources; no attempt remains
	c.conns.shutdown(c.transport)
	close(c.done)
}

func outcomeOf(cause error) outcome {
	var se *HTTPStatusError
	switch {
	case cause == nil:
		return outcomeDelivered
	case errors.Is(cause, ErrNotAttempted):
		return outcomeNotAttempted
	case errors.As(cause, &se):
		return outcomeCategory1
	default:
		return outcomeCategory2
	}
}
