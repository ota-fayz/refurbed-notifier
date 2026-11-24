// Package notifier implements an asynchronous HTTP notification client.
//
// A Client is configured with a destination URL. Notify enqueues a message and
// returns immediately; a fixed pool of worker goroutines delivers queued
// messages as HTTP POST requests whose body is the message content.
//
// Resource usage is bounded: at most Config.Workers requests are in flight at
// once, at most Config.QueueSize messages wait in memory, and each message is
// at most Config.MaxMessageSize bytes. When the queue is full Notify rejects
// the message with ErrQueueFull instead of blocking or dropping it, so the
// caller decides how to react to overload.
//
// Delivery failures are reported asynchronously, one call per failed message,
// to Config.OnError.
package notifier

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Default configuration values used when the corresponding Config field is zero.
const (
	DefaultWorkers        = 8
	DefaultQueueSize      = 1024
	DefaultRequestTimeout = 10 * time.Second
	DefaultMaxMessageSize = 64 << 10 // 64 KiB
)

// Errors returned synchronously by Notify.
var (
	// ErrQueueFull means the message was rejected because the bounded queue is
	// at capacity. The message was not accepted; the caller may retry later.
	ErrQueueFull = errors.New("notifier: queue full")
	// ErrClosed means the client has been closed and accepts no new messages.
	ErrClosed = errors.New("notifier: client closed")
	// ErrMessageTooLarge means the message exceeds Config.MaxMessageSize.
	ErrMessageTooLarge = errors.New("notifier: message too large")
)

// ErrAborted is reported to OnError for accepted messages that were not
// delivered because Close's context expired: queued messages get ErrAborted
// itself, in-flight requests get an error wrapping both ErrAborted and the
// transport's cancellation error.
var ErrAborted = errors.New("notifier: delivery aborted by shutdown")

// StatusError is reported to OnError when the server answers with a non-2xx
// status code.
type StatusError struct {
	StatusCode int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("notifier: unexpected response status %d %s",
		e.StatusCode, http.StatusText(e.StatusCode))
}

// Config configures a Client. Only URL is required.
type Config struct {
	// URL is the destination of the POST requests. Required; must be an
	// absolute http or https URL.
	URL string

	// Workers is the number of concurrent deliveries (and therefore the
	// maximum number of simultaneous HTTP requests and connections).
	// Default: DefaultWorkers.
	Workers int

	// QueueSize is the number of accepted messages that may wait for a free
	// worker. Default: DefaultQueueSize.
	QueueSize int

	// RequestTimeout bounds each individual delivery attempt, including
	// reading the response. Default: DefaultRequestTimeout.
	RequestTimeout time.Duration

	// MaxMessageSize is the largest accepted message in bytes.
	// Default: DefaultMaxMessageSize.
	MaxMessageSize int

	// OnError is called once for every accepted message that could not be
	// delivered: transport errors, timeouts, non-2xx responses (*StatusError)
	// and messages abandoned at shutdown (ErrAborted). It is called from
	// worker goroutines, possibly concurrently, so it must be safe for
	// concurrent use. A slow handler occupies a worker and therefore slows
	// delivery down; it never causes errors to be lost. Close waits for
	// handlers to return (even after its deadline), and OnError must not call
	// Close itself, which would deadlock.
	// Default: log the failure with the standard logger.
	OnError func(msg string, err error)

	// HTTPClient overrides the HTTP client. When nil, the Client creates its
	// own client whose transport allows at most Workers connections to the
	// destination host and which does not follow redirects (a 3xx is a
	// *StatusError, because following 301/302/303 would turn the POST into a
	// body-less GET). A custom client should apply the same CheckRedirect.
	HTTPClient *http.Client
}

// Client delivers notifications asynchronously. It is safe for concurrent use.
// A Client must be closed with Close to release its goroutines.
type Client struct {
	url            string
	httpClient     *http.Client
	ownsTransport  bool
	requestTimeout time.Duration
	maxMessageSize int
	onError        func(msg string, err error)

	// mu guards closed and the send/close on queue so that Notify never sends
	// on a closed channel.
	mu     sync.RWMutex
	closed bool
	queue  chan string

	// ctx is the parent of every request context; cancel aborts in-flight
	// requests when Close's deadline expires.
	ctx    context.Context
	cancel context.CancelCauseFunc

	workers sync.WaitGroup
	done    chan struct{} // closed when all workers have exited
}

// New validates cfg, applies defaults and starts the worker pool.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("notifier: invalid URL: %w", err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("notifier: invalid URL %q: must be an absolute http(s) URL", cfg.URL)
	}
	if cfg.Workers < 0 || cfg.QueueSize < 0 || cfg.RequestTimeout < 0 || cfg.MaxMessageSize < 0 {
		return nil, errors.New("notifier: negative configuration value")
	}
	if cfg.Workers == 0 {
		cfg.Workers = DefaultWorkers
	}
	if cfg.QueueSize == 0 {
		cfg.QueueSize = DefaultQueueSize
	}
	if cfg.RequestTimeout == 0 {
		cfg.RequestTimeout = DefaultRequestTimeout
	}
	if cfg.MaxMessageSize == 0 {
		cfg.MaxMessageSize = DefaultMaxMessageSize
	}
	if cfg.OnError == nil {
		cfg.OnError = func(msg string, err error) {
			log.Printf("notifier: delivery failed (%d-byte message): %v", len(msg), err)
		}
	}

	c := &Client{
		url:            u.String(),
		requestTimeout: cfg.RequestTimeout,
		maxMessageSize: cfg.MaxMessageSize,
		onError:        cfg.OnError,
		queue:          make(chan string, cfg.QueueSize),
		done:           make(chan struct{}),
	}
	if cfg.HTTPClient != nil {
		c.httpClient = cfg.HTTPClient
	} else {
		c.httpClient = &http.Client{
			Transport: newTransport(cfg.Workers),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		c.ownsTransport = true
	}
	c.ctx, c.cancel = context.WithCancelCause(context.Background())

	c.workers.Add(cfg.Workers)
	for range cfg.Workers {
		go c.worker()
	}
	go func() {
		c.workers.Wait()
		close(c.done)
	}()
	return c, nil
}

// newTransport returns a transport sized for the worker pool: one pooled
// connection per worker, and never more than that to the destination host.
func newTransport(workers int) *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.MaxConnsPerHost = workers
	t.MaxIdleConnsPerHost = workers
	t.MaxIdleConns = workers
	return t
}

// Notify enqueues msg for delivery and returns without waiting for the HTTP
// request. A nil error means the message was accepted, not that it was
// delivered; delivery failures are reported to Config.OnError.
//
// Notify returns ErrMessageTooLarge, ErrClosed or ErrQueueFull when the
// message is rejected. A rejected message is never reported to OnError.
func (c *Client) Notify(msg string) error {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.closed {
		return ErrClosed
	}
	if len(msg) > c.maxMessageSize {
		return ErrMessageTooLarge
	}
	select {
	case c.queue <- msg:
		return nil
	default:
		return ErrQueueFull
	}
}

// Close stops accepting new messages and waits until every accepted message
// has been delivered or reported to OnError.
//
// If ctx expires first, Close cancels in-flight requests, reports every
// message that was not delivered to OnError with an error matching
// ErrAborted, waits for the workers (and their OnError calls) to finish and
// returns ctx.Err(). Close is safe to call concurrently and more than once.
func (c *Client) Close(ctx context.Context) error {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		close(c.queue) // workers drain the remaining messages, then exit
	}
	c.mu.Unlock()

	var err error
	select {
	case <-c.done:
	case <-ctx.Done():
		select {
		case <-c.done: // finished at the same moment: not an abort
		default:
			err = ctx.Err()
			c.cancel(ErrAborted) // abort in-flight requests and the rest of the queue
			<-c.done             // bounded: every remaining delivery now fails fast
		}
	}
	c.cancel(ErrClosed) // release the context; no-op if already aborted
	if c.ownsTransport {
		c.httpClient.CloseIdleConnections()
	}
	return err
}

func (c *Client) worker() {
	defer c.workers.Done()
	for msg := range c.queue {
		if err := c.deliver(msg); err != nil {
			c.onError(msg, err)
		}
	}
}

// maxDrain bounds how much of a response body is read so the connection can
// be reused; larger bodies are abandoned and the connection is closed.
const maxDrain = 64 << 10

func (c *Client) deliver(msg string) error {
	if c.ctx.Err() != nil {
		return ErrAborted
	}
	ctx, cancel := context.WithTimeout(c.ctx, c.requestTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, strings.NewReader(msg))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(context.Cause(c.ctx), ErrAborted) {
			return fmt.Errorf("%w: %w", ErrAborted, err)
		}
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDrain))

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return &StatusError{StatusCode: resp.StatusCode}
	}
	return nil
}
