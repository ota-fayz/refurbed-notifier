# Architecture

```
            stdin
              │  (blocking reads)
              ▼
 ┌─────────────────────────┐   unbuffered    ┌──────────────────────────────┐
 │ readLines goroutine     │ ── chan ──────▶ │ forward loop (CLI)           │
 │ split lines, size check │   string        │ pending []string (≤1024)     │
 └─────────────────────────┘                 │ on tick: Notify each pending │
                                             └──────────────┬───────────────┘
                                                            │ Notify(msg) — never blocks
                                                            ▼    nil / ErrQueueFull / ErrClosed
                                       ┌──────────────────────────────────────┐
                                       │ notifier.Client                      │
                                       │ queue: chan string (cap QueueSize)   │
                                       │ ┌────────┐┌────────┐     ┌────────┐  │
                                       │ │worker 1││worker 2│ ... │worker N│  │
                                       │ └───┬────┘└───┬────┘     └───┬────┘  │
                                       │     └── shared http.Client ──┘       │
                                       │        (≤ N connections to host)     │
                                       └──────────────┬───────────────────────┘
                                                      │ POST body=msg
                                                      ▼            failures ──▶ OnError(msg, err)
                                               destination URL                    (CLI: stderr)
```

## Library (`notifier.go`)

### Concurrency: a fixed worker pool

`New` starts `Workers` goroutines (default 8). Each runs `worker`, a
`for msg := range c.queue` loop that delivers one message at a time. So:

- **Entry:** `Notify` puts the message on `c.queue`, a buffered channel.
- **Distribution:** whichever idle worker receives first gets it. The Go
  runtime does the load balancing.
- **Concurrency limit:** at most `Workers` requests are in flight, because
  there are exactly `Workers` goroutines that send requests. The transport is
  also capped with `MaxConnsPerHost = Workers`, so each worker can reuse one
  keep-alive connection and the number of open sockets stays bounded.
- **Termination:** `Close` closes the channel. Each `range` loop ends after the
  remaining messages have been drained, and a `sync.WaitGroup` closes `c.done`
  when the last worker returns.

The alternative, one goroutine per message (optionally gated by a semaphore),
was rejected. A spike of 1M messages would create 1M goroutines, each holding
its message. Bounding concurrency would not bound memory.

### Bounded queue

An unbounded queue turns a slow or dead destination into unbounded memory
growth and eventually an OOM crash. It also only delays the failure. Here
the queue is a `chan string` with capacity `QueueSize` (default 1024). It
absorbs short spikes. Once it is full, further submissions are rejected
(see below). Worst-case retained memory is roughly
`(QueueSize + Workers) × MaxMessageSize` = (1024 + 8) × 64 KiB ≈ 65 MiB.
A per-message size limit is needed because a count limit alone does not bound
bytes.

### Backpressure: explicit rejection

`Notify` performs a non-blocking send (`select { case q <- m: default: }`).
When the queue is full it returns `ErrQueueFull` immediately. The message has
**not** been accepted, so the caller still owns it and decides what to do:
retry later, slow its producer down, or shed load. Blocking instead would
violate R4. Silently dropping would hide data loss.

The four related concepts are:

| Concept | What it bounds | Here |
|---------|----------------|------|
| Queue capacity | how much accepted work may wait | `QueueSize` |
| Worker concurrency | how many requests run at once | `Workers` |
| Rate limiting | requests per unit of time | **not implemented**: the PDF asks not to *overload* the service, which a concurrency cap already ensures. A rate is a policy decision for the caller (the CLI's interval is one). |
| Backpressure | signalling "slow down" to the producer | `ErrQueueFull`, plus the CLI's pending buffer stopping stdin reads |

### HTTP client

- A single `http.Client` and transport per `Client`, created once in `New`.
  The transport is cloned from `http.DefaultTransport` (proxy, dial and TLS
  timeouts) with `MaxConnsPerHost`, `MaxIdleConnsPerHost` and `MaxIdleConns`
  set to `Workers`. The default `MaxIdleConnsPerHost` of 2 would make 6 of 8
  workers reconnect on every request.
- Each request gets `context.WithTimeout(c.ctx, RequestTimeout)` (default 10s).
  This covers connecting, sending and reading the response. Because the context
  derives from `c.ctx`, `Close` can cancel it.
- The response body is always drained (at most 64 KiB) and closed, so the
  connection goes back to the pool.
- Any status outside 2xx produces a `*StatusError{StatusCode}` failure.
- Redirects are not followed (`CheckRedirect` returns `http.ErrUseLastResponse`).
  For a 301/302/303, Go's client would re-issue the POST as a body-less GET,
  and a 200 from that GET would be miscounted as a delivered notification.
- `Config.HTTPClient` lets callers supply their own client, for example for
  TLS settings. The client's connection limits are then the caller's
  responsibility.

### Error propagation

There are two separate channels for errors:

1. **Synchronous (`Notify`'s return value):** "was it accepted?" Possible
   results are `nil`, `ErrQueueFull`, `ErrClosed` or `ErrMessageTooLarge`.
   `nil` means *queued*, not *delivered*.
2. **Asynchronous (`Config.OnError(msg, err)`):** "did delivery fail?" It is
   called exactly once for every accepted message that is not delivered. The
   error is a transport error, a `context.DeadlineExceeded` (timeout), a
   `*StatusError` (non-2xx or 3xx), or an error matching `ErrAborted`
   (queued or in flight when shutdown's deadline hit).

The callback was chosen over a results channel. With a channel, a caller who
stops reading blocks every worker (deadlock), unless the library drops results
or buffers without bound. With a callback, the effect of a slow consumer is
explicit and safe. It runs on the worker's goroutine, so a slow handler
reduces throughput and never loses an error. A per-message future/handle was
also rejected: it would allocate per message and make the caller track handles
for a fire-and-forget API.

Invariant: every accepted message ends with exactly one outcome, either a 2xx
response or one `OnError` call. `TestConcurrentNotifyAndClose` checks
`accepted == delivered + failed`.

### Lifecycle and shutdown (`Close(ctx)`)

1. **Stop new submissions:** under the write lock, set `closed = true` and
   `close(queue)`. `Notify` checks `closed` and sends while holding the
   *read* lock, so a send can never race with the `close`. That rules out the
   classic "send on closed channel" panic. Because the send never blocks,
   holding the read lock never stalls `Close`.
2. **Handle accepted work:** workers keep draining the closed channel.
3. **Wait:** `Close` waits for `c.done`, or until `ctx` expires.
4. **Deadline:** if `ctx` expires first, `Close` cancels `c.ctx` with
   `ErrAborted` as the cancellation *cause* (`context.WithCancelCause`).
   In-flight requests fail, and `deliver` wraps their error with `ErrAborted`.
   Queued messages fail fast with `ErrAborted` without any network I/O. All of them reach `OnError`. `Close`
   then waits for the workers, which is quick because each remaining delivery
   fails immediately. It returns `ctx.Err()`.
5. **Release:** idle keep-alive connections are closed.

`Close` is idempotent and safe to call concurrently. Each caller waits for
completion. After it returns, no library goroutine is left running
(`TestCloseLeavesNoGoroutinesBehind`).

## CLI (`cmd/notify`)

- **`main`** wires `signal.NotifyContext(SIGINT, SIGTERM)` and calls `run`.
  After the first signal it calls `stop()` to restore default signal handling,
  so a second Ctrl-C kills the process immediately.
- **`run`** parses flags (`--url`, `-i`/`--interval` with a 5s default, and
  `--shutdown-timeout`), creates the library client with an `OnError` that
  logs to stderr and counts failures, runs `forward`, then calls
  `client.Close`. After a normal EOF, `Close` waits for every delivery.
  The `--shutdown-timeout` countdown starts only when a signal arrives, via
  `context.AfterFunc(ctx, …)`, which fires immediately if the signal came
  earlier. The drain context derives from `context.Background()`, *not* from
  the signal context, which is already cancelled after SIGINT.
- **`readLines`** (goroutine) uses `bufio.Reader.ReadSlice` with a buffer of
  `maxLine+2` bytes. A line that does not fit is oversized by construction.
  Its remainder is discarded, it is reported, and reading continues. It sends
  lines over an **unbuffered** channel.
- **`forward`** (the loop) collects lines into `pending` and on each tick
  submits all of them in order. On `ErrQueueFull` it keeps the rest at the head
  of `pending` for the next tick, so it pauses without losing or reordering
  anything. When `pending` reaches 1024 the loop stops receiving (it selects on
  a nil channel). The reader then blocks, and eventually the OS pipe feeding
  stdin fills up and its writer blocks. That is backpressure all the way back
  to the producer. The interval only paces *submission*. Delivery concurrency
  is the library's business.
- **Throughput** is deliberately paced. A tick submits at most the free queue
  space, so a huge file at a 5s interval takes about 5s per 1024 lines. The
  interval is the user's pacing knob.
- **Shutdown:** `forward` checks `ctx.Err()` before every `select`. Go picks
  randomly among ready cases, so a tick that arrives at the same moment as
  SIGINT would otherwise still submit a batch. On cancellation `forward` returns immediately, even if the
  reader is blocked in an uninterruptible `Read` on stdin. Lines still pending
  are reported as unsent. `run` then drains the library.
