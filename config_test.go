package notifier_test

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

const invalidPrefix = "notifier: invalid configuration: "

func validConfig() notifier.Config {
	return notifier.Config{URL: testURL, ErrorHandler: func(notifier.Failure) {}}
}

// LIB-H1: a missing handler fails construction with an explicit
// configuration error, and no client is returned (D13).
func TestConfig_HandlerRequired(t *testing.T) {
	c, err := notifier.New(notifier.Config{URL: testURL})
	if c != nil {
		t.Errorf("New returned a client without a handler")
	}
	if !errors.Is(err, notifier.ErrInvalidConfig) {
		t.Fatalf("err = %v, want ErrInvalidConfig", err)
	}
	if want := invalidPrefix + "ErrorHandler is required"; err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}
}

// validationRow is one case of the spec §4.3 table. reason is the exact text
// after the "notifier: invalid configuration: " prefix; "" means valid.
type validationRow struct {
	name   string
	mutate func(*notifier.Config)
	reason string
}

const (
	urlReason     = "URL must be an absolute http or https URL with a non-empty host"
	productReason = "(QueueCapacity + MaxConcurrency) × MaxMessageSize must not exceed 1073741824 bytes"
)

// validationRows covers every row of spec §4.3, both sides of each boundary,
// and the first-violation order. Expected texts are copied from the spec.
var validationRows = []validationRow{
	{"1 nil handler", func(c *notifier.Config) { c.ErrorHandler = nil }, "ErrorHandler is required"},

	{"2 empty URL", func(c *notifier.Config) { c.URL = "" }, urlReason},
	{"2 unparsable URL", func(c *notifier.Config) { c.URL = "http://[::1" }, urlReason},
	{"2 unparsable URL with credentials", func(c *notifier.Config) { c.URL = "http://alice:s3cret@[::1/hooks?token=q1" }, urlReason},
	{"2 relative URL", func(c *notifier.Config) { c.URL = "/notify" }, urlReason},
	{"2 scheme ftp with credentials", func(c *notifier.Config) { c.URL = "ftp://alice:s3cret@localhost/hooks?token=q1" }, urlReason},
	{"2 scheme-less host", func(c *notifier.Config) { c.URL = "localhost:8080/x" }, urlReason},
	{"2 empty host", func(c *notifier.Config) { c.URL = "http:///notify" }, urlReason},
	{"2 port without host", func(c *notifier.Config) { c.URL = "http://:8080/notify" }, urlReason},
	{"2 https ok", func(c *notifier.Config) { c.URL = "https://receiver.example/x?q=1" }, ""},
	{"2 userinfo ok", func(c *notifier.Config) { c.URL = "http://u:p@receiver.example/x" }, ""},

	{"3 negative timeout", func(c *notifier.Config) { c.RequestTimeout = -1 }, "RequestTimeout must not be negative"},

	{"4 negative concurrency", func(c *notifier.Config) { c.MaxConcurrency = -1 }, "MaxConcurrency must be between 0 and 64 (got -1)"},
	{"4 concurrency 65", func(c *notifier.Config) { c.MaxConcurrency = 65 }, "MaxConcurrency must be between 0 and 64 (got 65)"},
	{"4 concurrency MaxInt", func(c *notifier.Config) { c.MaxConcurrency = math.MaxInt }, fmt.Sprintf("MaxConcurrency must be between 0 and 64 (got %d)", math.MaxInt)},
	{"4 concurrency 64 ok", func(c *notifier.Config) { c.MaxConcurrency = 64 }, ""},

	{"5 negative queue", func(c *notifier.Config) { c.QueueCapacity = -1 }, "QueueCapacity must be between 0 and 1048576 (got -1)"},
	{"5 queue 1048577", func(c *notifier.Config) { c.QueueCapacity = 1048577; c.MaxMessageSize = 1 }, "QueueCapacity must be between 0 and 1048576 (got 1048577)"},
	{"5 queue MaxInt", func(c *notifier.Config) { c.QueueCapacity = math.MaxInt }, fmt.Sprintf("QueueCapacity must be between 0 and 1048576 (got %d)", math.MaxInt)},
	{"5 queue 1048576 ok", func(c *notifier.Config) { c.QueueCapacity = 1048576; c.MaxMessageSize = 1 }, ""},

	{"6 negative size", func(c *notifier.Config) { c.MaxMessageSize = -1 }, "MaxMessageSize must be between 0 and 67108864 (got -1)"},
	{"6 size 64 MiB + 1", func(c *notifier.Config) { c.MaxMessageSize = 67108865 }, "MaxMessageSize must be between 0 and 67108864 (got 67108865)"},
	{"6 size MaxInt", func(c *notifier.Config) { c.MaxMessageSize = math.MaxInt }, fmt.Sprintf("MaxMessageSize must be between 0 and 67108864 (got %d)", math.MaxInt)},

	// (Q + C) × S ≤ 1 GiB; with S = 64 MiB exactly 16 messages fit.
	{"7 product at the cap ok", func(c *notifier.Config) { c.QueueCapacity, c.MaxConcurrency, c.MaxMessageSize = 1, 15, 64<<20 }, ""},
	{"7 product over the cap", func(c *notifier.Config) { c.QueueCapacity, c.MaxConcurrency, c.MaxMessageSize = 2, 15, 64<<20 }, productReason},
	{"7 defaults resolve before the product", func(c *notifier.Config) { c.MaxMessageSize = 64 << 20 }, productReason}, // Q 1024 + C 16
	{"7 every maximum together", func(c *notifier.Config) { c.QueueCapacity, c.MaxConcurrency, c.MaxMessageSize = 1048576, 64, 64<<20 }, productReason},
	{"7 default S fits 16368 + 16", func(c *notifier.Config) { c.QueueCapacity = 16368 }, ""},
	{"7 default S, one more is over", func(c *notifier.Config) { c.QueueCapacity = 16369 }, productReason},

	{"8 invalid content type", func(c *notifier.Config) { c.ContentType = "text/" }, "ContentType is not a valid media type"},
	{"8 content type ok", func(c *notifier.Config) { c.ContentType = "text/plain; charset=utf-8" }, ""},

	// First violation wins, in the table's order.
	{"order 1 before 2", func(c *notifier.Config) { c.ErrorHandler, c.URL = nil, "" }, "ErrorHandler is required"},
	{"order 2 before 3", func(c *notifier.Config) { c.URL, c.RequestTimeout = "ftp://x", -1 }, urlReason},
	{"order 3 before 4", func(c *notifier.Config) { c.RequestTimeout, c.MaxConcurrency = -1, -1 }, "RequestTimeout must not be negative"},
	{"order 4 before 5", func(c *notifier.Config) { c.MaxConcurrency, c.QueueCapacity = 65, -1 }, "MaxConcurrency must be between 0 and 64 (got 65)"},
	{"order 5 before 6", func(c *notifier.Config) { c.QueueCapacity, c.MaxMessageSize = -1, -1 }, "QueueCapacity must be between 0 and 1048576 (got -1)"},
	{"order 6 before 7", func(c *notifier.Config) { c.QueueCapacity, c.MaxMessageSize = 1048576, 67108865 }, "MaxMessageSize must be between 0 and 67108864 (got 67108865)"},
	{"order 7 before 8", func(c *notifier.Config) { c.MaxMessageSize, c.ContentType = 64<<20, "text/" }, productReason},
}

// countingDial fails every dial and counts the attempts.
func countingDial(n *atomic.Int32) func(context.Context, string, string) (net.Conn, error) {
	return func(context.Context, string, string) (net.Conn, error) {
		n.Add(1)
		return nil, errors.New("no dial expected")
	}
}

// Every row of spec §4.3 (Done when): the exact reason text, and no part of
// the URL in it (§4.2, AC9). Valid rows construct and close a client.
func TestConfig_ValidationTable(t *testing.T) {
	for _, r := range validationRows {
		t.Run(r.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cfg := validConfig()
				r.mutate(&cfg)
				var dials atomic.Int32
				c, err := notifier.NewWithHooks(cfg, notifier.Hooks{DialContext: countingDial(&dials)})
				if r.reason == "" {
					if err != nil || c == nil {
						t.Fatalf("New = (%v, %v), want a client", c, err)
					}
					// Nothing was submitted, so Close drains at once and the
					// bubble then checks that every worker has exited.
					if err := c.Close(context.Background()); err != nil {
						t.Fatalf("Close: %v", err)
					}
					return
				}
				if c != nil {
					t.Errorf("New returned a client for an invalid configuration")
				}
				if !errors.Is(err, notifier.ErrInvalidConfig) {
					t.Fatalf("err = %v, want ErrInvalidConfig", err)
				}
				if want := invalidPrefix + r.reason; err.Error() != want {
					t.Errorf("err = %q\nwant  %q", err, want)
				}
				for _, piece := range []string{"alice", "s3cret", "token", "q1", "/hooks"} {
					if strings.Contains(err.Error(), piece) {
						t.Errorf("error text contains %q from the URL: %q", piece, err)
					}
				}
			})
		})
	}
}

// LIB-H3: an invalid configuration starts nothing (AC5): no goroutine, no
// connection, no dial. Each invalid row runs inside its own synctest bubble;
// any goroutine New had started (a worker blocks on its channel forever)
// would fail the bubble with "blocked goroutines remain".
func TestConfig_InvalidLeavesNothing(t *testing.T) {
	for _, r := range validationRows {
		if r.reason == "" {
			continue
		}
		t.Run(r.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cfg := validConfig()
				r.mutate(&cfg)
				var dials atomic.Int32
				c, err := notifier.NewWithHooks(cfg, notifier.Hooks{DialContext: countingDial(&dials)})
				if c != nil || !errors.Is(err, notifier.ErrInvalidConfig) {
					t.Fatalf("New = (%v, %v), want (nil, ErrInvalidConfig)", c, err)
				}
				synctest.Wait()
				if n := dials.Load(); n != 0 {
					t.Errorf("%d dials after an invalid New", n)
				}
			})
		})
	}
}

// LIB-F6i: RequestTimeout 0 selects the 5 s default, a positive value is
// used as given, and a negative value is rejected at construction (D5).
func TestConfig_RequestTimeoutRule(t *testing.T) {
	for _, tc := range []struct {
		configured, want time.Duration
	}{
		{0, 5 * time.Second},
		{1500 * time.Millisecond, 1500 * time.Millisecond},
		{30 * time.Second, 30 * time.Second},
	} {
		t.Run(fmt.Sprint(tc.configured), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// A receiver that never answers: the attempt ends at T.
				hang := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
					<-r.Context().Done()
					panic(http.ErrAbortHandler) // harness rule 5
				}}
				var (
					mu       sync.Mutex
					causes   []error
					failedAt time.Duration
				)
				start := time.Now()
				handler := func(f notifier.Failure) {
					mu.Lock()
					defer mu.Unlock()
					causes = append(causes, f.Cause())
					failedAt = time.Since(start)
				}
				e := newEnv(t, notifier.Config{RequestTimeout: tc.configured, ErrorHandler: handler}, hang)
				mustNotify(t, e.client, []byte("m"))
				e.closeClient(t)

				mu.Lock()
				defer mu.Unlock()
				if len(causes) != 1 || !errors.Is(causes[0], context.DeadlineExceeded) {
					t.Fatalf("handler causes %v, want one matching context.DeadlineExceeded", causes)
				}
				if failedAt != tc.want {
					t.Errorf("attempt failed after %v, want %v", failedAt, tc.want)
				}
			})
		})
	}
	t.Run("negative", func(t *testing.T) {
		cfg := validConfig()
		cfg.RequestTimeout = -time.Nanosecond
		c, err := notifier.New(cfg)
		if c != nil {
			t.Errorf("New returned a client for a negative RequestTimeout")
		}
		if want := invalidPrefix + "RequestTimeout must not be negative"; err == nil || err.Error() != want || !errors.Is(err, notifier.ErrInvalidConfig) {
			t.Errorf("err = %v, want %q wrapping ErrInvalidConfig", err, want)
		}
	})
}

// LIB-H2: an explicit no-op handler is a valid handler (D13).
func TestConfig_ExplicitNoopHandler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, notifier.Config{ErrorHandler: func(notifier.Failure) {}}, &receiver{})
		mustNotify(t, e.client, []byte("m"))
		e.closeClient(t)
		if n := len(e.recv.Requests()); n != 1 {
			t.Errorf("receiver saw %d requests, want 1", n)
		}
		if got := e.outcomes.Count(notifier.OutcomeDelivered); got != 1 {
			t.Errorf("delivered = %d, want 1", got)
		}
	})
}
