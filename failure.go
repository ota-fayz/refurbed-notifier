package notifier

// ErrorHandler receives delivery errors. It is called on the library's
// worker goroutines, at most C at a time, and must return promptly. It must
// not call Close on its own Client.
type ErrorHandler func(Failure)

// Failure reports one admitted message whose delivery was not confirmed, or
// that was never attempted.
type Failure struct {
	message []byte
	cause   error
}

// Message returns the library-owned snapshot of the message. The handler may
// keep or modify it.
func (f Failure) Message() []byte { return f.message }

// Cause returns a *HTTPStatusError (category 1), a *TransportError
// (category 2), or an error matching ErrNotAttempted.
func (f Failure) Cause() error { return f.cause }
