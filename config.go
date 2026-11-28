package notifier

import (
	"cmp"
	"fmt"
	"mime"
	"net/url"
	"time"
)

// Configurable defaults (AD4 P1, AD6 §1). A zero Config field selects the
// corresponding default.
const (
	DefaultRequestTimeout = 5 * time.Second
	DefaultMaxConcurrency = 16
	DefaultQueueCapacity  = 1024
	DefaultMaxMessageSize = 64 << 10 // 65 536 bytes
	DefaultContentType    = "application/octet-stream"
)

// Hard maximums and fixed limits (AD6). They are not configurable.
const (
	maxConcurrency         = 64
	maxQueueCapacity       = 1 << 20  // 1 048 576
	maxMessageSize         = 64 << 20 // 64 MiB
	maxRetainedPayload     = 1 << 30  // (Q + C) × S cap, 1 GiB
	responseDrainLimit     = 64 << 10 // L
	drainScratchSize       = 8 << 10
	idleConnTimeout        = 30 * time.Second
	maxResponseHeaderBytes = 64 << 10
)

// Config configures a Client. URL and ErrorHandler are required.
type Config struct {
	// URL is the receiver: an absolute http or https URL with a non-empty
	// host. Userinfo, if present, is sent as an explicit Basic
	// Authorization header and never as part of the request URL.
	URL string

	// ErrorHandler receives every delivery error. It is required, runs on
	// the library's worker goroutines, and must return promptly.
	ErrorHandler ErrorHandler

	// RequestTimeout bounds each delivery attempt. 0 selects
	// DefaultRequestTimeout; a negative value is invalid.
	RequestTimeout time.Duration

	// MaxConcurrency is C, the number of workers and the maximum number of
	// connections to the receiver. 0 selects DefaultMaxConcurrency; the
	// valid range is 0 to 64.
	MaxConcurrency int

	// QueueCapacity is Q, the number of admitted messages that may wait
	// while all C workers are busy. 0 selects DefaultQueueCapacity; the
	// valid range is 0 to 1 048 576.
	QueueCapacity int

	// MaxMessageSize is S in bytes. 0 selects DefaultMaxMessageSize; the
	// valid range is 0 to 64 MiB.
	MaxMessageSize int

	// ContentType is sent verbatim as the Content-Type header. "" selects
	// DefaultContentType; it must parse with mime.ParseMediaType.
	ContentType string
}

// resolvedConfig is a validated Config with every default applied.
type resolvedConfig struct {
	targetURL     string // the configured URL without userinfo (SD12)
	authorization string // precomputed Basic value, or ""
	timeout       time.Duration
	concurrency   int
	queueCapacity int
	maxSize       int
	contentType   string
}

func invalidConfig(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidConfig}, args...)...)
}

// validate checks cfg in the fixed order of spec §4.3 and returns the first
// violation. It creates no long-lived resource. No error echoes the URL.
func validate(cfg Config) (resolvedConfig, error) {
	var r resolvedConfig
	if cfg.ErrorHandler == nil {
		return r, invalidConfig("ErrorHandler is required")
	}
	u, err := url.Parse(cfg.URL)
	if err != nil || !u.IsAbs() || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		// The parse error is not wrapped: *url.Error contains the raw URL.
		return r, invalidConfig("URL must be an absolute http or https URL with a non-empty host")
	}
	if cfg.RequestTimeout < 0 {
		return r, invalidConfig("RequestTimeout must not be negative")
	}
	if cfg.MaxConcurrency < 0 || cfg.MaxConcurrency > maxConcurrency {
		return r, invalidConfig("MaxConcurrency must be between 0 and %d (got %d)", maxConcurrency, cfg.MaxConcurrency)
	}
	if cfg.QueueCapacity < 0 || cfg.QueueCapacity > maxQueueCapacity {
		return r, invalidConfig("QueueCapacity must be between 0 and %d (got %d)", maxQueueCapacity, cfg.QueueCapacity)
	}
	if cfg.MaxMessageSize < 0 || cfg.MaxMessageSize > maxMessageSize {
		return r, invalidConfig("MaxMessageSize must be between 0 and %d (got %d)", maxMessageSize, cfg.MaxMessageSize)
	}
	r.timeout = cmp.Or(cfg.RequestTimeout, DefaultRequestTimeout)
	r.concurrency = cmp.Or(cfg.MaxConcurrency, DefaultMaxConcurrency)
	r.queueCapacity = cmp.Or(cfg.QueueCapacity, DefaultQueueCapacity)
	r.maxSize = cmp.Or(cfg.MaxMessageSize, DefaultMaxMessageSize)
	// Each factor is bounded above, so the product cannot overflow int64.
	if int64(r.queueCapacity+r.concurrency)*int64(r.maxSize) > maxRetainedPayload {
		return r, invalidConfig("(QueueCapacity + MaxConcurrency) × MaxMessageSize must not exceed %d bytes", maxRetainedPayload)
	}
	if cfg.ContentType != "" {
		if _, _, err := mime.ParseMediaType(cfg.ContentType); err != nil {
			return r, invalidConfig("ContentType is not a valid media type")
		}
	}
	r.contentType = cmp.Or(cfg.ContentType, DefaultContentType)
	r.targetURL, r.authorization = splitCredentials(u)
	return r, nil
}
