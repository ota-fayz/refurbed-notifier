package notifier

// Test seams for this package's own tests (spec §4.8). Compiled only into
// the test binary; external importers cannot reach them.

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
)

// Outcome is the kind of a terminal outcome, as reported to OnOutcome.
type Outcome = outcome

const (
	OutcomeDelivered    = outcomeDelivered
	OutcomeCategory1    = outcomeCategory1
	OutcomeCategory2    = outcomeCategory2
	OutcomeNotAttempted = outcomeNotAttempted
)

// Hooks mirrors the unexported hooks struct.
type Hooks struct {
	DialContext     func(ctx context.Context, network, addr string) (net.Conn, error)
	TLSClientConfig *tls.Config
	OnOutcome       func(Outcome)
}

func NewWithHooks(cfg Config, h Hooks) (*Client, error) {
	return newClient(cfg, hooks{dialContext: h.DialContext, tlsClientConfig: h.TLSClientConfig, onOutcome: h.OnOutcome})
}

const (
	ResponseDrainLimit     = responseDrainLimit
	MaxResponseHeaderBytes = maxResponseHeaderBytes
	DrainScratchSize       = drainScratchSize
)

func Drain(r io.Reader, scratch []byte, limit int64) (int64, error) { return drain(r, scratch, limit) }

func Classify(ctx context.Context, statusCode int, readErr error) error {
	return classify(ctx, statusCode, readErr)
}

func NewAttemptRequestForTest(ctx context.Context, targetURL string, msg []byte) (*http.Request, error) {
	return newAttemptRequest(ctx, targetURL, msg)
}

// AttemptForTest runs the same attempt a worker runs, with a test-owned
// scratch buffer.
func (c *Client) AttemptForTest(msg, scratch []byte) error { return c.attempt(msg, scratch) }

// Unfinished reads the admitted-but-unfinished count under mu.
func (c *Client) Unfinished() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.unfinished
}

// ReserveForTest and HandoffForTest are the two halves of Notify (SD14).
func (c *Client) ReserveForTest(size int) error { return c.reserve(size) }
func (c *Client) HandoffForTest(msg []byte)     { c.handoff(msg) }

// RegistryStats reads the connection registry under its mutex.
func (c *Client) RegistryStats() (conns, dials, tokens int) { return c.conns.stats() }
