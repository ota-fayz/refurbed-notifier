// Package notifier delivers messages to one configured HTTP receiver, with
// bounded memory, bounded concurrency and a caller-driven shutdown.
//
// # Usage
//
// Create a Client with New, hand it messages with Notify, and shut it down
// with Close:
//
//	c, err := notifier.New(notifier.Config{
//		URL:          "https://receiver.example/notify",
//		ErrorHandler: func(f notifier.Failure) { /* record f.Message(), f.Cause() */ },
//	})
//	if err != nil { /* errors.Is(err, notifier.ErrInvalidConfig) */ }
//	if err := c.Notify([]byte("hello")); err != nil { /* not admitted */ }
//	err = c.Close(ctx) // waits for every admitted message, bounded by ctx
//
// Each message is sent as one POST request whose body is exactly the
// message bytes, with the configured Content-Type. An empty or nil message is
// delivered with an empty body (zero message bytes); Content-Length: 0 is
// not promised, because HTTP/1 may use chunked framing.
//
// # Configuration, defaults and maximums
//
// A zero Config field selects its default. New rejects an invalid Config
// with an error matching ErrInvalidConfig.
//
//   - RequestTimeout: default 5 s (DefaultRequestTimeout); negative is invalid.
//   - MaxConcurrency (C): default 16; at most 64.
//   - QueueCapacity (Q): default 1 024; at most 1 048 576.
//   - MaxMessageSize (S): default 65 536 bytes; at most 64 MiB.
//   - ContentType: default "application/octet-stream"; must parse as a media type.
//   - The product (Q + C) × S may not exceed 1 GiB.
//
// At most L = 64 KiB of each response body is read, and idle connections
// are closed after 30 s. Neither is configurable.
//
// # Admission
//
// Notify never blocks on the network. It copies the message only after
// admitting it, and returns at once. For a Client made by New it checks, in
// this order:
//
//  1. ErrMessageTooLarge if len(message) > S, whatever the shutdown state;
//  2. ErrClosed once Close has started;
//  3. ErrQueueFull when the admission budget is used up: Q + C admitted
//     messages are unfinished. A message is unfinished until its outcome is
//     complete, including the return of its handler call; with C delivery
//     attempts running, Q more can wait;
//  4. otherwise nil: the message is admitted.
//
// A zero Client, not made by New, returns ErrClosed.
//
// A refused call allocates nothing, and the caller keeps its buffer. The
// library retains at most (Q + C) × S bytes of messages.
//
// # Outcomes and error categories
//
// Every admitted message reaches exactly one outcome: delivered, delivery
// failed, or not attempted. Delivered is silent; the other two call the
// ErrorHandler once with a Failure.
//
//   - Delivered: the receiver answered with a 2xx status, which means
//     HTTP-level success only.
//   - Category 1 (*HTTPStatusError): a response arrived with a non-2xx status.
//   - Category 2 (*TransportError): no valid response arrived: a network
//     error, a timeout, an interruption, a response with headers above
//     64 KiB, or a body read failure before L bytes. The outcome at the
//     receiver may be unknown: a category-2 error does not mean the message
//     was not processed, so resubmitting it may duplicate it.
//   - Not attempted (ErrNotAttempted): shutdown was interrupted before the
//     message's delivery attempt started.
//
// The library never retries a message, and stores nothing durably. The
// request body is one-shot, so the transport never resends a request after
// any body byte was read; only net/http's safe connection retries before a
// request is sent remain. A failure on a reused connection before the
// request was written is category 2. Delivery is at most once per Notify
// call at the library level, but this is not exactly-once delivery.
//
// Dispatch, arrival at the receiver, completion and handler calls happen in
// no specified order: no ordering is guaranteed between messages.
//
// # The ErrorHandler
//
// The handler runs on the library's worker goroutines, concurrently with
// itself (up to C calls at once). It must return promptly: while it runs,
// its worker delivers nothing and its message keeps its place in the
// admission budget. It
// must not call Close on its own Client. A panic in the handler is not
// recovered: it terminates the process with Go's usual panic output.
//
// # HTTP behaviour
//
//   - Basic auth: userinfo in the URL (https://user:pass@host/path) is sent
//     as an explicit Authorization header and removed from the request URL.
//     Use HTTPS, or the credentials travel in clear text.
//   - Redirects are never followed: the client uses the transport directly
//     (RoundTrip), so every 3xx response is category 1 with its exact status
//     code, whatever its Location header says.
//   - Response headers are limited to 64 KiB per response; larger headers
//     are category 2.
//   - HTTP/2 is negotiated over TLS; proxies come from the environment
//     (HTTP_PROXY, HTTPS_PROXY, NO_PROXY).
//   - Connections: at most C sockets to the receiver are open at any
//     instant (sockets plus dials in progress), on HTTP/1, HTTP/2 and
//     through proxies. A connection the transport has retired keeps its slot
//     until its socket closes: on Go 1.26 that can be up to the 30 s idle
//     timeout after an idle HTTP/2 GOAWAY. During that time fewer new
//     connections can open, and affected attempts fail at their deadline as
//     category 2.
//   - A receiver with a low effective HTTP/2 concurrent-stream limit may
//     refuse requests before processing them. Such refusals may surface as
//     category 2, are not retried, and leave delivery unconfirmed. Where the
//     receiver's effective stream limit is known, configure MaxConcurrency no
//     higher than it where practical; this is guidance, not a guarantee.
//
// # Shutdown
//
// Close(ctx) stops admission at once (later Notify calls return ErrClosed)
// and waits until every admitted message has its outcome and every handler
// has returned. While ctx is live, admitted messages are delivered. When ctx
// ends first, in-flight attempts are interrupted (category 2, matching
// ErrInterrupted), queued messages are reported as not attempted, and Close
// returns an error matching both ErrInterrupted and the error of the context
// that triggered the interrupt (the first Close call whose context ended).
//
// Close is shared: concurrent and later calls join the same shutdown and
// return the same result. A later call with an earlier deadline escalates
// the shutdown, so the earliest deadline wins whatever the call order. After
// any Close(ctx) with a non-nil ctx returns, no handler is running and none
// will start, and every connection is closed (active ones abortively, with
// no TLS close_notify). A blocked handler delays Close beyond its deadline.
//
// Close(nil) returns an ordinary error at once. It does not start or join a
// shutdown, so none of these guarantees follow from it.
//
// # Silence
//
// The library writes nothing to standard output or standard error, does not
// log, and never modifies the global logger. net/http itself may log in rare
// cases (for example, unsolicited bytes on an idle connection); that output
// goes to the global logger, which the library leaves as the caller set it.
package notifier
