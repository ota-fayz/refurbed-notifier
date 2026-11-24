# Handoff

Session date: 2026-11-24. Everything below was done without any git commands.
The repository is not a git repo, and no init, commit, branch or remote was
touched.

## Implementation summary

| What | Where |
|------|-------|
| Library: async HTTP notification client (`New`, `Notify`, `Close`, `Config`, errors) | `notifier.go` |
| Library tests (httptest, race, lifecycle) | `notifier_test.go` |
| CLI entry point: flags, signals, shutdown, exit codes | `cmd/notify/main.go` |
| CLI core: stdin line reader + interval-paced submission | `cmd/notify/forward.go` |
| CLI tests (fake client, deterministic stdin, real-SIGINT subprocess) | `cmd/notify/forward_test.go`, `cmd/notify/main_test.go` |
| Requirements, acceptance criteria and assumptions | `docs/requirements.md` |
| Design rationale | `docs/architecture.md` |
| User-facing docs | `README.md` |
| Module | `go.mod` (`module notifier`, `go 1.25`, no dependencies) |
| Ignore rules (PDF, binaries) | `.gitignore` (new; none existed) |

The original PDF, `CLAUDE.md` and `docs/agents/` are unchanged. `.scratch/`
did not exist and was not created.

## Architecture

```
stdin ─▶ readLines (goroutine) ─unbuffered chan─▶ forward loop ──tick──▶ client.Notify(msg)
                                                   pending ≤1024           │  nil │ ErrQueueFull (keep, retry next tick)
                                                                          ▼
                                     queue: buffered chan (1024) ─▶ 8 workers ─▶ shared http.Client ─▶ POST URL
                                                                          └─ failure ─▶ OnError(msg, err) ─▶ stderr
```

- **Library.** `Notify` does a non-blocking send to a bounded channel. A fixed
  pool of workers `range`s over it and POSTs through one shared client. Each
  failure reaches `OnError` exactly once. `Close(ctx)` closes the queue,
  drains it, and on deadline cancels with cause `ErrAborted`.
- **CLI.** A reader goroutine splits stdin into lines. The `forward` loop
  buffers them and submits the whole buffer on each tick. Lines rejected with
  `ErrQueueFull` stay at the head of the buffer. A full buffer stops the reader,
  which propagates backpressure to the stdin pipe. On EOF the CLI drains fully.
  On SIGINT it stops, then drains within `--shutdown-timeout`.

See `docs/architecture.md` for the full reasoning.

## Design decisions (trade-offs)

1. **Fixed worker pool, not a goroutine per message.** Concurrency, socket
   count and goroutine count all stay bounded, whatever the size of the spike.
   Cost: a slow `OnError` handler slows a worker. That is documented.
2. **Non-blocking `Notify` with `ErrQueueFull`, not a blocking submit.** This
   keeps "non-blocking for the caller" literally true and makes overload
   visible. Cost: callers must handle the error. The CLI shows the retry
   pattern.
3. **`OnError` callback, not a results channel or futures.** A channel the
   caller fails to drain would deadlock the workers. A callback cannot lose
   errors. Futures add per-message allocation and bookkeeping for no benefit
   here.
4. **No retries, no rate limiter, no persistence.** The PDF asks to let the
   *caller* handle failures and not to overload the service. A concurrency cap
   satisfies the latter. Delivery is at-most-once.
5. **Per-message size cap (64 KiB).** A bounded count alone does not bound
   bytes. Worst case is about (1024 + 8) × 64 KiB ≈ 65 MiB in the library, and
   the same again in the CLI's pending buffer.
6. **Transport sized to the pool** (`MaxConnsPerHost = MaxIdleConnsPerHost = Workers`).
   Each worker keeps a reusable keep-alive connection, so sockets stay bounded
   and there is no TIME_WAIT churn. Bodies are drained (up to 64 KiB) and
   closed.
7. **Redirects are not followed.** A followed 301/302/303 becomes a body-less
   GET, which would be falsely counted as delivered. Both reviewers flagged
   this.
8. **Batch-per-tick interpretation of "send new messages every interval".**
   Both analysis agents preferred it. One line per tick would make
   `notify < file` take hours and would never exercise the library's spike
   handling.
9. **Two shutdown modes in the CLI.** EOF waits for every delivery. A signal
   starts a `--shutdown-timeout` countdown, implemented with
   `context.AfterFunc`, so it applies even if the signal arrives during the
   EOF drain.
10. **Testability seams.** These are the library's public API, `forward`
    (taking a `submitter` interface and a `ticks` channel, so tests drive
    time by hand), and `run` (taking `ctx`, args, stdin and stderr; no
    globals).

## Assumptions (the PDF is silent)

These are listed in full in `docs/requirements.md` §3. In short:

- **Interval:** a batch per tick. The first send is one interval after start.
- **Empty lines** are sent as empty bodies. `\r\n` is stripped. A final line
  without a newline is sent.
- **Oversized lines** (over 64 KiB) are skipped and reported with their line
  number. They are never truncated.
- **Failure** means a transport error, a timeout (10s), or any non-2xx
  response, including 3xx.
- **Defaults:** 8 workers, queue of 1024, `Content-Type: text/plain; charset=utf-8`.
- **Ordering:** submission follows input order. Arrival order is not
  guaranteed, because delivery is concurrent.
- **SIGINT:** lines read but not yet submitted are not sent, and their count is
  reported. Accepted notifications get 10s. SIGTERM behaves the same. A second
  SIGINT kills the process.
- **Exit codes:** 0 means everything was delivered, 1 means something was not
  delivered, 2 means a usage error.
- **Language:** Go, standard library only.

## Verification

All commands were run in `/Users/ota/Desktop/refurbed` with go1.25.5 darwin/arm64.

| Command | Result |
|---------|--------|
| `go fmt ./...` | exit 0, no files changed |
| `go test ./...` | `ok notifier`, `ok notifier/cmd/notify` |
| `go test -race ./...` | `ok notifier`, `ok notifier/cmd/notify` |
| `go vet ./...` | exit 0, no findings |
| `go build ./...` | exit 0 |
| `go test -race -count=10 ./...` (twice: before and after review fixes) | both packages ok, no flakes |
| `go build -o <scratch>/notify ./cmd/notify` and manual run | `--help` printed usage and exited 0; piping 2 lines to an unreachable URL printed 2 `delivery failed` lines and exited 1 |

The suite has 38 top-level tests (plus `TestMain`) across both packages. I also ran mutation
checks, temporarily breaking the code and restoring it afterwards, to confirm
that the tests detect real defects:

- removing the non-2xx check;
- silently skipping aborted messages;
- forcing serial delivery;
- following redirects.

Each mutation made the relevant tests fail.

Process note (honest TDD account): the first library slice was red → green.
The remaining library tests were written right after the implementation, so I
validated them with the mutation checks above instead. The CLI `forward`
tests and the review-driven regressions were written first and seen failing:
`TestRunAtEOFWaitsForAllDeliveriesBeyondShutdownTimeout` failed before its fix.

## Review findings

Two independent read-only reviewers ran after implementation: engineering
quality (A) and assignment compliance (B). B judged all 11 PDF requirements
**Met**. A found no races, deadlocks, sends on a closed channel, or lost
accepted messages.

| Finding | From | Action |
|---------|------|--------|
| Redirects turned the POST into a GET counted as delivered | A, B | **Fixed**: `CheckRedirect` returns `ErrUseLastResponse`; `TestRedirectIsAFailureNotASilentGET` |
| `--shutdown-timeout` also applied after a normal EOF, aborting healthy-but-slow deliveries | B | **Fixed**: deadline only after a signal (`context.AfterFunc`); `TestRunAtEOFWaitsForAllDeliveriesBeyondShutdownTimeout`, `TestRunSignalDuringDrainAppliesShutdownTimeout` |
| `select` could submit a batch after cancellation | A | **Fixed**: `ctx.Err()` checked before each `select` in `forward` |
| In-flight aborts surfaced as `context.Canceled`, not `ErrAborted` | A | **Fixed**: `WithCancelCause(ErrAborted)` + wrapping in `deliver` |
| `Close` could report a deadline error even when all work had finished | A | **Fixed**: re-checks `done` before aborting |
| `Close`/`OnError` re-entrancy and blocking were undocumented | A | **Documented** on `Config.OnError` and `Close` |
| Unsent count at SIGINT can undercount lines the reader still holds | A | **Reworded** to "at least N". The exact count isn't obtainable while the reader is blocked in an uninterruptible `Read` |
| Goroutine-leak test baseline could be inflated by other tests | A | **Fixed**: baseline is sampled after the count settles |
| CLI limits matched library defaults only by coincidence | A | **Fixed**: CLI constants are passed explicitly in `Config` |
| `abbreviate` could split a UTF-8 rune | A, B | **Fixed** + test |
| Oversized message on a closed client returned `ErrMessageTooLarge` | A | **Fixed**: `ErrClosed` takes precedence + test |
| Burst test didn't assert that the queue actually filled; a timing assertion could never fail | A | **Fixed** |
| `go.mod` required exactly 1.25.5 | B | **Changed** to `go 1.25` (the tests use `sync.WaitGroup.Go`, which is new in 1.25) |
| CLI throughput is capped at about 1024 lines per tick | B | **Kept and documented** (README, architecture): the interval is the pacing knob |
| Buffered lines are dropped, not flushed, on SIGINT | B | **Kept and documented**: defensible either way; the count is reported and the exit code is 1 |
| No README | B | It was written in parallel with the review; done |
| Suggestion to remove `CLAUDE.md` / `docs/agents` before submission | B | **Not done**: you asked to keep them. Your call before submitting |

## Remaining issues / not verified

- **Not tested:** the second-SIGINT hard kill. It relies on `signal.NotifyContext`'s
  `stop()` restoring default handling. Reviewer B observed exit 130 manually.
- **Not tested:** the `readErr` path (a stdin read error other than EOF).
- **Sleep-based negative checks:** a few tests contain checks of the form
  "nothing happens within 50ms". They cannot flake, but they could
  theoretically pass when they shouldn't. Everything else uses explicit
  synchronisation (`lineFeed`, gated servers, manual ticks).
- **Possible process leak:** after SIGINT, the stdin reader goroutine may stay
  blocked in `Read`, because Go cannot interrupt it. This is harmless because
  the process exits, but `run` is not leak-free if it is embedded in a
  long-lived process.
- **Not exercised:** a caller-supplied `Config.HTTPClient` bypasses the
  library's connection cap and redirect policy. This is documented, but no
  test covers it.
- **Not done:** no load test beyond a 3000-line burst in tests. Reviewer B
  ran 5000 lines manually.

## Study guide for the developer

Every topic points into this codebase. Read the code first, then the linked test.

1. **Goroutines.** `New` starts `Workers` long-lived goroutines (`notifier.go`,
   the `for range cfg.Workers { go c.worker() }` loop) plus one goroutine that
   closes `done` once they all exit. The CLI starts one reader goroutine in
   `forward`. Note that no goroutine is created per message.
2. **Channels.** `c.queue` (`chan string`) carries work. `c.done`
   (`chan struct{}`) is closed to broadcast "all workers have exited". In
   `forward`, `lines` carries data and `stop` is closed to broadcast "give up".
   *Closing* a channel is a broadcast to all receivers, and `range` over a
   channel ends when it is closed (`Client.worker`).
3. **Buffered vs unbuffered.** `c.queue` is buffered (capacity = queue size),
   so a send succeeds without a receiver until it is full. That is the bounded
   queue. `lines` in `forward` is *unbuffered* on purpose: each send is a
   hand-off that completes only when the loop takes the line, which the
   `lineFeed` test helper relies on. A **nil** channel blocks forever. The
   loop's `recv = nil` (`forward.go`) uses this to switch a `select` case off.
4. **Worker pool.** See `New` and `Client.worker`.
   `TestConcurrentDeliveryIsBoundedByWorkers` proves exactly N concurrent
   requests: not more (bounded), not fewer (not serial).
5. **Producer-consumer.** The CLI (producer) calls `Notify`, the channel is the
   buffer, and the workers are the consumers. The CLI itself is a second
   producer-consumer pair: `readLines` (producer) feeds the `forward` loop
   (consumer).
6. **Backpressure.** In the library, `Notify` uses
   `select { case c.queue <- msg: … default: return ErrQueueFull }`. In the CLI,
   `submitBatch` keeps rejected lines, and `recv = nil` stops reading so the OS
   pipe fills up. Tests: `TestNotifyReturnsErrQueueFullWhenSaturated`,
   `TestForwardRetriesQueueFullLinesOnNextTickWithoutLosingOrder`,
   `TestForwardStopsReadingWhenPendingIsFull`, `TestRunDeliversBurstLargerThanQueue`.
7. **Bounded queues.** These are `Config.QueueSize` and the `maxPending` limit
   in the CLI, together with `MaxMessageSize`, which bounds the bytes behind
   each slot. The worst-case memory calculation is in `docs/architecture.md`.
8. **Rate limiting vs concurrency limits.** The library limits *concurrency*
   (how many requests are in flight at once: `Workers`). It deliberately does
   not limit the *rate* (requests per second). The CLI's `--interval` is a
   pacing mechanism (`time.NewTicker` in `run`). It is closer to a rate, but it
   controls when lines are *submitted*, not how fast they are delivered.
9. **HTTP connection pooling.** `newTransport` sets `MaxConnsPerHost` and
   `MaxIdleConnsPerHost`. `deliver` drains the body with
   `io.Copy(io.Discard, io.LimitReader(...))` and closes it. An undrained body
   prevents the connection from being reused and leaks file descriptors under
   load. Close itself calls `CloseIdleConnections`.
10. **Context cancellation.** `deliver` uses `context.WithTimeout(c.ctx, RequestTimeout)`,
    which gives a per-request deadline, child of the client's lifetime context.
    `Close` calls `c.cancel(ErrAborted)` (`WithCancelCause`), and
    `context.Cause` lets `deliver` tell "aborted by shutdown" apart from other
    errors. The CLI uses `signal.NotifyContext` in `main` and `context.AfterFunc`
    in `run`. Tests: `TestRequestTimeoutIsReported`,
    `TestCloseDeadlineAbortsAndReportsEveryUndeliveredMessage`.
11. **Graceful shutdown.** The ordering in `Client.Close` matters: stop intake,
    then let workers drain, wait for them or the deadline, cancel, and wait
    again. On the CLI side, `run`'s drain context is deliberately *not* derived
    from the already-cancelled signal context. Tests:
    `TestCloseDeliversAllAcceptedMessages`,
    `TestRunCancelWaitsForInFlightDeliveryThenExits`,
    `TestSIGINTShutsDownGracefully` (re-executes the test binary as `notify`
    via `TestMain` and sends a real SIGINT).
12. **Mutexes and race conditions.** `Client.mu` is a `sync.RWMutex`. `Notify`
    holds the *read* lock while checking `closed` and sending, and `Close`
    holds the *write* lock while setting `closed` and calling `close(queue)`.
    Without it, a `Notify` could pass the `closed` check, then `Close` could
    close the channel, and the send would panic. Because the send never blocks,
    holding the read lock never delays `Close`. Test:
    `TestConcurrentNotifyAndClose`, which checks `accepted == delivered + failed`.
    The tests also use `atomic.Int32/Int64` and a mutex-protected
    `syncBuffer`, because `bytes.Buffer` is not safe for concurrent writes.
13. **Error propagation in async systems.** There are two channels for errors:
    the synchronous result of `Notify` ("accepted?") and the asynchronous
    `OnError` ("delivered?"). Errors are typed so they can be inspected:
    sentinels for `errors.Is` and `*StatusError` for `errors.As`. `deliver`
    wraps with `fmt.Errorf("%w: %w", ErrAborted, err)` (multi-`%w`, Go 1.20+).
    The design question to be ready for in an interview is why not a results
    channel (see Decision 3).
14. **Go testing and the race detector.**
    - `httptest.NewServer` provides real HTTP endpoints. The `blockingServer`
      and `gate` helpers hold requests open, so tests control concurrency
      deterministically.
    - `t.Cleanup` handles teardown.
    - Fakes stand in at the `submitter` interface.
    - Ticks are injected through a channel instead of sleeping.
    - The subprocess pattern in `TestMain` tests real signals.
    - Run `go test -race -count=10 ./...`. The race detector instruments memory
      accesses at run time, so it only finds races on paths the tests actually
      execute. That is why the concurrent tests matter.
