package notifier

import "context"

// Close shuts the client down (spec §4.7). New Notify calls fail with
// ErrClosed at once. Close waits until every admitted message has a terminal
// outcome and every handler has returned, then closes every connection.
//
// While ctx is live, admitted messages are delivered (drain). When ctx ends
// first, in-flight attempts are interrupted and queued messages are reported
// as not attempted; the result then matches ErrInterrupted and ctx.Err().
// Concurrent and later Close calls join the same shutdown and return the same
// result. A blocked handler delays Close beyond its deadline.
func (c *Client) Close(ctx context.Context) error {
	if ctx == nil {
		return errNilContext
	}
	if c.handler == nil {
		return errZeroClient
	}

	c.mu.Lock()
	first := c.state == open
	if first {
		c.state = draining
		c.maybeCloseHandoffs()
	}
	c.mu.Unlock()

	if first {
		// The first caller closes work once every admitted message is in it,
		// observing its own context the whole time.
		if ctx.Err() == nil {
			select {
			case <-c.handoffsDone:
			case <-ctx.Done():
			}
		}
		if ctx.Err() != nil {
			c.interrupt(ctx.Err())
		}
		<-c.handoffsDone // bounded: a pending handoff only copies and sends
		close(c.work)
	}

	if ctx.Err() != nil {
		c.interrupt(ctx.Err())
	}
	select {
	case <-c.done:
	case <-ctx.Done():
		c.interrupt(ctx.Err())
		<-c.done
	}
	return c.result
}

// interrupt moves draining → interrupting once, recording the trigger and
// cancelling every attempt. It is a no-op in any other state.
func (c *Client) interrupt(trigger error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == draining {
		c.state = interrupting
		c.trigger = trigger
		c.cancelLifetime(ErrInterrupted)
	}
}
