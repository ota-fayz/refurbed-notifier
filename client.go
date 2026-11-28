package notifier

import (
	"context"
	"net/http"
	"sync"
)

// lifecycle is the shared shutdown state (AD3 §1). It only moves forward.
type lifecycle int

const (
	open lifecycle = iota
	draining
	interrupting
	finished
)

// Client delivers messages to one receiver. Create it with New. All methods
// are safe for concurrent use.
type Client struct {
	cfg            resolvedConfig
	handler        ErrorHandler // nil only for a zero Client
	hooks          hooks
	transport      *http.Transport
	conns          *connRegistry
	work           chan []byte // capacity Q + C
	handoffsDone   chan struct{}
	done           chan struct{}
	lifetime       context.Context
	cancelLifetime context.CancelCauseFunc

	mu             sync.Mutex // the admission mutex (spec §4.4)
	state          lifecycle
	unfinished     int // admitted messages without a completed terminal outcome
	inProgress     int // reservations whose copy and send have not finished
	handoffsClosed bool
	liveWorkers    int
	trigger        error // ctx.Err() of the first interrupting participant
	result         error // written under mu before close(done)
}

// New validates cfg and starts a Client with exactly C worker goroutines.
// Every error wraps ErrInvalidConfig, and nothing is started when cfg is
// invalid.
func New(cfg Config) (*Client, error) { return newClient(cfg, hooks{}) }

func newClient(cfg Config, h hooks) (*Client, error) {
	rc, err := validate(cfg)
	if err != nil {
		return nil, err
	}
	c := &Client{
		cfg:          rc,
		handler:      cfg.ErrorHandler,
		hooks:        h,
		conns:        newConnRegistry(rc.concurrency),
		work:         make(chan []byte, rc.queueCapacity+rc.concurrency),
		handoffsDone: make(chan struct{}),
		done:         make(chan struct{}),
		liveWorkers:  rc.concurrency,
	}
	c.lifetime, c.cancelLifetime = context.WithCancelCause(context.Background())
	c.transport = newTransport(rc, h, c.conns)
	for range rc.concurrency {
		go c.worker(make([]byte, drainScratchSize))
	}
	return c, nil
}

// Notify offers one message for admission. It never blocks on the receiver.
// It returns nil once the message is admitted, or ErrMessageTooLarge,
// ErrClosed or ErrQueueFull, checked in that order. A nil message is an empty message.
// The library keeps its own copy, so the caller may reuse message at once.
func (c *Client) Notify(message []byte) error {
	if err := c.reserve(len(message)); err != nil {
		return err
	}
	c.handoff(message)
	return nil
}

// reserve is Notify steps 1–7: the admission decision under mu.
func (c *Client) reserve(size int) error {
	if c.handler == nil {
		return ErrClosed
	}
	if size > c.cfg.maxSize {
		return ErrMessageTooLarge
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state != open {
		return ErrClosed
	}
	if c.unfinished == c.cfg.queueCapacity+c.cfg.concurrency {
		return ErrQueueFull
	}
	c.unfinished++ // admission linearisation point
	c.inProgress++
	return nil
}

// handoff is Notify steps 8–11: copy after the reservation, send (never
// blocks, because the channel holds Q + C), then complete the handoff.
func (c *Client) handoff(message []byte) {
	snapshot := make([]byte, len(message))
	copy(snapshot, message)
	c.work <- snapshot
	c.mu.Lock()
	c.inProgress--
	c.maybeCloseHandoffs()
	c.mu.Unlock()
}

// maybeCloseHandoffs closes handoffsDone once no admitted message can still
// be on its way into work. Called with mu held.
func (c *Client) maybeCloseHandoffs() {
	if c.state != open && c.inProgress == 0 && !c.handoffsClosed {
		close(c.handoffsDone)
		c.handoffsClosed = true
	}
}
