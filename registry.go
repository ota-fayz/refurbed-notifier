package notifier

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
)

// The connection registry (spec §4.6; F1 and OQ-8) wraps the transport's
// dialer. It guarantees two things without any goroutine:
//
//   - open sockets + in-flight dials ≤ C at every instant (a slot token is
//     held from before a dial until the socket's underlying Close returns);
//   - when shutdown returns, every connection it ever tracked is closed.

type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// attemptCtxKey carries the attempt context on the request context (SD20).
type attemptCtxKey struct{}

var (
	errConnRegistryClosed = fmt.Errorf("notifier: transport shut down: %w", net.ErrClosed)
	errNilConn            = errors.New("notifier: dialer returned neither a connection nor an error")
)

type connRegistry struct {
	mu            sync.Mutex
	closing       bool          // one-way
	closingCh     chan struct{} // closed with closing = true; wakes slot waiters
	slots         chan struct{} // capacity C: one token per in-flight dial or tracked conn
	conns         map[*trackedConn]struct{}
	dials         map[*pendingDial]struct{} // underlying base dials, for cancellation
	drained       chan struct{}
	drainedClosed bool

	// activeDialCalls counts DialContext invocations accepted while the
	// registry was open and not yet returned, including those paused before
	// or waiting for a slot. shutdown waits for it to reach zero.
	activeDialCalls int

	// onDialStage is an in-package test hook (nil in production), called
	// outside mu at fixed points of an accepted invocation.
	onDialStage func(dialStage)
}

// dialStage names the points at which onDialStage is called.
type dialStage int

const (
	stageAccepted  dialStage = iota // counted, before slot acquisition
	stageReturning                  // all work done, before the count is dropped
)

type pendingDial struct{ cancel context.CancelFunc }

type trackedConn struct {
	net.Conn
	reg  *connRegistry
	once sync.Once
	err  error
}

func newConnRegistry(c int) *connRegistry {
	return &connRegistry{
		closingCh: make(chan struct{}),
		slots:     make(chan struct{}, c),
		conns:     make(map[*trackedConn]struct{}),
		dials:     make(map[*pendingDial]struct{}),
		drained:   make(chan struct{}),
	}
}

// releaseLocked returns one slot token. Called with mu held, by the holder of
// that token, only once its socket (if any) is closed.
func (r *connRegistry) releaseLocked() {
	<-r.slots
	r.checkDrained()
}

// checkDrained closes drained once nothing is tracked, in flight or held.
// Called with mu held.
func (r *connRegistry) checkDrained() {
	if r.closing && !r.drainedClosed && r.activeDialCalls == 0 &&
		len(r.conns) == 0 && len(r.dials) == 0 && len(r.slots) == 0 {
		close(r.drained)
		r.drainedClosed = true
	}
}

// dialContext returns the DialContext installed on the transport.
func (r *connRegistry) dialContext(base dialFunc) dialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		r.mu.Lock()
		if r.closing { // refused at once, and never counted
			r.mu.Unlock()
			return nil, errConnRegistryClosed
		}
		r.activeDialCalls++ // accepted, atomically with the closing check
		r.mu.Unlock()
		defer r.dialCallReturned() // exactly once, on every return path
		r.stage(stageAccepted)

		if err := r.acquire(ctx); err != nil {
			return nil, err
		}

		r.mu.Lock()
		if r.closing { // won a slot just as shutdown began: give it back
			r.releaseLocked()
			r.mu.Unlock()
			return nil, errConnRegistryClosed
		}
		dctx, cancel := context.WithCancel(ctx)
		pd := &pendingDial{cancel: cancel}
		r.dials[pd] = struct{}{}
		r.mu.Unlock()

		c, err := base(dctx, network, addr) // outside mu
		if err == nil && c == nil {
			err = errNilConn // never track a nil connection (as net/http rejects it)
		}

		r.mu.Lock()
		late := r.closing
		delete(r.dials, pd)
		if err == nil && !late { // the reservation transfers to the conn
			tc := &trackedConn{Conn: c, reg: r}
			r.conns[tc] = struct{}{}
			r.mu.Unlock()
			cancel()
			return tc, nil
		}
		// Keep the token (counted in len(slots)) until the late socket is
		// closed, so drained still implies "no socket open".
		r.mu.Unlock()
		if err == nil {
			c.Close()
		}
		cancel()
		r.mu.Lock()
		r.releaseLocked()
		r.mu.Unlock()
		if late {
			return nil, errConnRegistryClosed
		}
		return nil, err
	}
}

// dialCallReturned drops an accepted invocation from activeDialCalls.
func (r *connRegistry) dialCallReturned() {
	r.stage(stageReturning)
	r.mu.Lock()
	r.activeDialCalls--
	r.checkDrained()
	r.mu.Unlock()
}

func (r *connRegistry) stage(s dialStage) {
	if r.onDialStage != nil {
		r.onDialStage(s)
	}
}

// acquire takes one slot token, waiting until one is free, the dial context
// or the attempt context ends, or shutdown begins.
func (r *connRegistry) acquire(ctx context.Context) error {
	select {
	case r.slots <- struct{}{}:
		return nil
	default:
	}
	var attemptDone <-chan struct{}
	attempt, _ := ctx.Value(attemptCtxKey{}).(context.Context)
	if attempt != nil {
		attemptDone = attempt.Done()
	}
	select {
	case r.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-attemptDone:
		return attempt.Err()
	case <-r.closingCh:
		return errConnRegistryClosed
	}
}

// Close closes the underlying connection once, then deregisters it and
// releases its slot. Every caller gets the same result.
func (c *trackedConn) Close() error {
	c.once.Do(func() {
		c.err = c.Conn.Close()
		r := c.reg
		r.mu.Lock()
		delete(r.conns, c)
		r.releaseLocked()
		r.mu.Unlock()
	})
	return c.err
}

// shutdown runs on the last worker's exit path, closing-first (SD21).
func (r *connRegistry) shutdown(t *http.Transport) {
	r.mu.Lock()
	r.closing = true
	close(r.closingCh) // wakes and refuses every slot waiter
	cancels := make([]context.CancelFunc, 0, len(r.dials))
	for pd := range r.dials {
		cancels = append(cancels, pd.cancel)
	}
	snapshot := make([]*trackedConn, 0, len(r.conns))
	r.mu.Unlock()

	t.CloseIdleConnections() // outside mu; freed slots can no longer start a dial
	for _, cancel := range cancels {
		cancel()
	}
	for {
		r.mu.Lock()
		snapshot = snapshot[:0] // no connection can register after closing
		for tc := range r.conns {
			snapshot = append(snapshot, tc)
		}
		r.mu.Unlock()
		if len(snapshot) == 0 {
			break
		}
		for _, tc := range snapshot {
			tc.Close() // abortive for active connections
		}
	}
	r.mu.Lock()
	r.checkDrained()
	r.mu.Unlock()
	<-r.drained // nothing tracked, dialling, holding a slot, or still inside DialContext
}

// stats reports tracked connections, in-flight dials and held tokens.
func (r *connRegistry) stats() (conns, dials, tokens int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.conns), len(r.dials), len(r.slots)
}
