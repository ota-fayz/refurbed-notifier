# Requirements

Source of truth: `refurbed_-_Backend_take_home_assignment.pdf` ("Backend test task
'notifier' (back01)", one page). This file separates what the PDF says from what
this implementation decided.

## 1. Original requirements (verbatim)

### The Library

| ID | Text |
|----|------|
| R1 | "Write a library that implements an HTTP notification client." |
| R2 | "A client is configured with a URL to which notifications are sent." |
| R3 | "It implements a function that takes messages and notifies about them by sending HTTP POST requests to the configured URL with the message content in the request body." |
| R4 | "This operation should be non-blocking for the caller." |
| R5 | "A great number of messages might arrive at once, so make sure to handle spikes in notification activity and don't overload the event-handling service or exhaust your file descriptors." |
| R6 | "But be efficient and don't just send requests serially." |
| R7 | "Allow the caller to handle notification failures in case any requests should fail." |

### The Executable

| ID | Text |
|----|------|
| R8 | "Write a small program that uses the library above." |
| R9 | "It should read stdin and send new messages every *interval* (should be configurable)." |
| R10 | "Each line should be interpreted as a new message that needs to be notified about." |
| R11 | "The program should implement graceful shutdown on *SIGINT*." |
| R12 | Informative only ("the solution doesn't have to reproduce this output"): `usage: notify --url=URL [<flags>]`, `--help`, `-i, --interval=5s Notification interval`. |
| R13 | Informative example: `$ notify --url http://localhost:8080/notify < messages.txt` |

## 2. Acceptance criteria and where they are met

| Criterion | Req | Where |
|-----------|-----|-------|
| Library is a separate importable package; CLI imports it | R1, R8 | `notifier.go`, `cmd/notify/main.go` (`run`) |
| Client is built with a destination URL (validated) | R2 | `notifier.New` |
| One POST per message; body is exactly the message | R3 | `Client.deliver` |
| `Notify` returns without waiting for HTTP | R4 | `Client.Notify` (non-blocking channel send) |
| Bounded in-flight requests and connections; bounded memory | R5 | fixed worker pool, `newTransport`, bounded queue, `MaxMessageSize` |
| Requests are sent concurrently | R6 | `Config.Workers` workers (default 8) |
| Caller can observe every individual failure | R7 | `Config.OnError`, `*StatusError`, `ErrAborted` |
| `--url` required; `-i`/`--interval` configurable, default 5s | R9, R12 | `parseArgs` |
| Each stdin line becomes one message | R10 | `readLines` |
| Messages are sent on an interval | R9 | `forward` (ticker-driven) |
| SIGINT → graceful shutdown | R11 | `main`, `run`, `Client.Close` |
| `notify --url … < file` sends everything and exits | R13 | `forward` ends at EOF once all lines are submitted |

## 3. Behaviour the PDF does not specify

Each item below is a **decision/assumption**, not a PDF requirement.

1. **Meaning of "send new messages every interval".** Interpreted as: *on every
   tick, submit all lines read since the previous tick* (a batch per tick, one
   POST per line). Rationale: "messages" is plural; the alternative (one line
   per tick) would make `notify < messages.txt` take hours and would never
   exercise the library's spike handling (R5/R6).
2. **First send.** Happens on the first tick, i.e. one interval after start
   (standard `time.Ticker` semantics). Nothing is sent at t=0.
3. **Empty lines** are messages with an empty body ("each line" is a message).
4. **Line endings.** `\n` and `\r\n` are stripped. A final line without a
   newline is sent.
5. **Maximum message size.** 64 KiB (`notifier.DefaultMaxMessageSize`). The
   library rejects larger messages with `ErrMessageTooLarge`; the CLI skips
   oversized lines, reports them with their line number on stderr and exits
   with status 1. Nothing is silently truncated.
6. **What counts as failure.** Transport errors, timeouts and any non-2xx
   status. Redirects are not followed (a 3xx is a failure).
7. **Request timeout.** 10s per request (`DefaultRequestTimeout`).
8. **Concurrency and queue size.** 8 workers, 1024 queued messages (defaults).
9. **Overload.** A full queue makes `Notify` return `ErrQueueFull` immediately
   (keeps R4). The CLI keeps such lines and retries them on the next tick, in
   order.
10. **Retries of failed deliveries.** None. The PDF asks to let the *caller*
    handle failures, so each failure is reported once to `OnError`.
    Delivery is at-most-once.
11. **Delivery order.** Lines are *submitted* in input order; with concurrent
    workers they may *arrive* out of order. The PDF does not require ordering
    and R6 forbids serial sending.
12. **Graceful shutdown on SIGINT.** Stop reading stdin; do not submit lines
    still waiting for a tick (their count is reported as a lower bound);
    deliver every already-accepted notification within `--shutdown-timeout`
    (default 10s); past the deadline, abort and report each undelivered
    message. A second
    SIGINT kills the process. SIGTERM is treated like SIGINT.
13. **EOF.** After EOF the program keeps ticking until every line has been
    submitted, then waits for every delivery and exits. The shutdown deadline
    applies only once a signal arrives.
14. **Exit codes.** 0 = everything read was delivered (or the run was
    interrupted cleanly with nothing lost); 1 = at least one line was not
    delivered (failure, oversized, unsent at SIGINT, read error);
    2 = usage error.
15. **Content-Type.** `text/plain; charset=utf-8`.
16. **Language / dependencies.** Go 1.25, standard library only.
