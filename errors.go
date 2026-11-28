package notifier

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
)

// Admission errors, returned by Notify (AD4 P3).
var (
	ErrQueueFull       = errors.New("notifier: queue full")
	ErrClosed          = errors.New("notifier: client closed")
	ErrMessageTooLarge = errors.New("notifier: message too large")
)

// Other sentinels.
var (
	// ErrNotAttempted is the Failure cause of an admitted message that was
	// never sent because shutdown was interrupted first.
	ErrNotAttempted = errors.New("notifier: not attempted")
	// ErrInterrupted is matched by Close's error after an interrupted
	// shutdown, and by the causes of attempts that shutdown interrupted.
	ErrInterrupted = errors.New("notifier: shutdown interrupted")
	// ErrInvalidConfig is wrapped by every error New returns.
	ErrInvalidConfig = errors.New("notifier: invalid configuration")
)

var (
	errNilContext = errors.New("notifier: Close requires a non-nil context")
	errZeroClient = errors.New("notifier: Client was not created by New")
	errNoResponse = errors.New("transport returned neither a response nor an error")
)

// HTTPStatusError is a category-1 delivery error: a response arrived with a
// status outside 2xx. Its text holds only the code and standard status text.
type HTTPStatusError struct {
	StatusCode int
}

func (e *HTTPStatusError) Error() string {
	s := "notifier: non-2xx response: " + strconv.Itoa(e.StatusCode)
	if text := http.StatusText(e.StatusCode); text != "" {
		s += " " + text
	}
	return s
}

// TransportError is a category-2 delivery error: no valid response arrived
// (network failure, timeout, interruption, or a body read failure before
// the drain limit). Its causes are reachable through errors.Is and
// errors.As.
type TransportError struct {
	cause    error // the safe underlying cause; never a *url.Error
	ctxCause error // context.Cause of the attempt context, if it had ended
}

func (e *TransportError) Error() string {
	s := "notifier: no valid response: " + e.cause.Error()
	if e.ctxCause != nil && !errors.Is(e.cause, e.ctxCause) {
		s += " (" + e.ctxCause.Error() + ")"
	}
	return s
}

func (e *TransportError) Unwrap() []error {
	if e.ctxCause == nil {
		return []error{e.cause}
	}
	return []error{e.cause, e.ctxCause}
}

// newTransportError builds a category-2 error from err, dropping every
// *url.Error layer (they carry the URL; AD5 H6) and adding the attempt
// context's cause if that context has ended.
func newTransportError(attemptCtx context.Context, err error) *TransportError {
	safe := err
	for {
		ue, ok := safe.(*url.Error)
		if !ok {
			break
		}
		safe = ue.Err
	}
	if safe == nil {
		safe = errNoResponse
	}
	te := &TransportError{cause: safe}
	if attemptCtx.Err() != nil {
		te.ctxCause = context.Cause(attemptCtx)
	}
	return te
}

// interruptedError is Close's result after an interrupted shutdown.
type interruptedError struct {
	trigger error // ctx.Err() of the participant whose context ended first
}

func (e *interruptedError) Error() string {
	return "notifier: shutdown interrupted: " + e.trigger.Error()
}

func (e *interruptedError) Unwrap() []error { return []error{ErrInterrupted, e.trigger} }
