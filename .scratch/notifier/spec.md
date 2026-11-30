# Technical Specification: notifier (back01)

Status: completed (revision 3 implemented through tickets 01–18; the last completed 2026-11-29 after green CI run #30)

Date: 2026-11-27 (revision 2: technical review applied — OQ-1 to OQ-6 decided, Close/handoff race corrected, `http.Protocols` construction corrected, line-assembly capacity bounded; see §9. Followed by a documentation-only correction: `drain` error precedence, revision metadata, error-redaction wording). **Revision 3 (2026-11-28):** toolchain-spike decisions F1 (connection registry) and F2 (non-replayable request bodies) applied; see "Revision 3 scope" below.
Binding inputs: `docs/requirements.md` (D1–D29, 117 acceptance criteria, AC1–AC12), `docs/architecture.md` (AD1–AD13), `docs/adr/0001`–`0011`, `GLOSSARY.md`, the assignment PDF.
**Revision 2 scope** (updated in the documentation-only correction of revision 2):
- **OQ-1 to OQ-6 were resolved** in the approved technical review (§9.1). No open question remained after revision 2. Revision 3 adds OQ-7 and OQ-8 (§9.2).
- **Requirements clarifications T1 and T2** are recorded in `docs/requirements.md` (§3.3, with dated inline notes on D17 point 3, EXE-E4, and LIB-L8). No decision text was rewritten.
- **ADR-0003** (clarification: the first close observes its context while handoffs finish), **ADR-0005** (amendment: `Transport.RoundTrip` without `http.Client`, explicit Basic auth, `MaxResponseHeaderBytes`), and **ADR-0006** (amendment: transport-level header bound) record the corresponding changes. They are mirrored in `docs/architecture.md` (R-A7 to R-A9).
- **No acceptance criteria were added, removed, or weakened.** All 117 remain, each mapped exactly once (§6).
- This revision makes **no further architectural decisions** beyond those approved. The remaining choices in §4.16 are spec-level implementation decisions within the ADRs.

**Revision 3 scope (2026-11-28; owner decisions F1 and F2 from ticket 02):**
- **F2: every request body is one-shot and non-replayable** (§4.6 step 2), empty messages included.
  - D3 gets a dated clarification (requirements §3.4), and ADR-0005 amendment 2 records the change.
  - `Content-Length: 0` is no longer promised for empty messages. LIB-NIL2 is unchanged, because it already allows "an equivalent empty body".
- **F1: a transport-owned connection registry** (§4.6 "Connection registry"; new file `registry.go`) closes every connection before `Close` returns.
  - AD5 H7 and LIB-T1 are kept exactly, and no goroutine is added.
  - Recorded in ADR-0005 amendment 2 and ADR-0006 (resource accounting).
- **Mirrored in `docs/architecture.md`** as R-A10 and R-A11.
- **New spec-level decisions** SD15–SD19 (§4.16). New tests are in §5.11. The LIB-F6e, LIB-T1, LIB-NIL2 and LIB-N4 rows in §6 have new or reworded tests.
- **Two questions** from the 2026-11-28 measurements:
  - **OQ-7 (decided 2026-11-28, §9.1):** HTTP/2 stream-limit refusals are category 2. There is no retry, and generic category 2 is not "safe to resubmit". New test `TestHTTP2StreamLimit_UnconfirmedNeverDuplicated` (§5.11).
  - **OQ-8 (decided 2026-11-28, §9.1, evidence in §9.3):** a context-aware slot semaphore of capacity exactly C inside the connection registry enforces open sockets + in-flight dials ≤ C by construction (§4.6). The registry's shutdown is **closing-first** (SD21). Slot retention by retiring HTTP/2 connections (up to 30 s on Go 1.26.11) is a recorded transport trade-off. 2C is not documented as a bound.
- **All 117 acceptance criteria are unchanged** and still mapped exactly once. The public API is unchanged, and no runtime dependency was added.

> **Note on the template.** The `/to-spec` template asks for no file paths and no code. The requester explicitly asked for "responsibilities of individual source files" and "Go type and function signatures", so both are included. File placement follows ADR-0011 and should not go stale. The spec contains signatures and step lists, not function bodies.

Vocabulary follows `GLOSSARY.md`: *caller, receiver, message, notification, admission, admission error, admission budget, delivery attempt, delivery error, delivered, delivery failed, not attempted, shutdown, drain, grace period, interrupted shutdown, line, pending line, stopping input, tick, not submitted, too large, invalid encoding*.

---

## Contents

1. Problem Statement
2. Solution
3. User Stories
4. Implementation Decisions
   - 4.1 Module and package structure (objectives 2, 8)
   - 4.2 Public Go API (objective 1)
   - 4.3 Configuration validation and resource limits (objective 13)
   - 4.4 Admission ledger, Q + C accounting, linearisation points (objectives 3, 4)
   - 4.5 Worker pool and HTTP attempt execution (objective 5)
   - 4.6 HTTP transport, response drain, error classification (objective 6)
   - 4.7 Shared shutdown state machine and Close (objective 7)
   - 4.8 Library test seams
   - 4.9 Executable: entry points `main` and `run`
   - 4.10 Executable: `cli`
   - 4.11 Executable: `input`, the bounded parser and read-credit reader (objective 9)
   - 4.12 Executable: `schedule`, the anchored ticks (objective 10)
   - 4.13 Executable: `app`, the event loop, signals, shutdown (objectives 9, 11)
   - 4.14 Executable: `report`, diagnostics, counters, summary (objective 12)
   - 4.15 Documentation deliverables
   - 4.16 Spec-level implementation decisions (SD1–SD19)
5. Testing Decisions (objective 14)
6. Traceability: all 117 acceptance criteria
7. Out of Scope
8. Further Notes
9. Decisions on Former Open Questions, and Remaining Questions
10. Proposed Implementation Order

---

## 1. Problem Statement

A team needs to send notifications about events to one HTTP service (the **receiver**) from Go programs, and from the command line by piping lines of text.

From the **caller's** point of view:

- Handing over a message must never stall the caller, even when the receiver is slow, hanging, or down.
- Bursts of messages must not overwhelm the receiver, exhaust file descriptors, or grow memory without bound. Sending must still run in parallel.
- When a notification can't be confirmed, the caller must find out, once, with enough detail to act on.
- Shutdown must be predictable. Admitted work is drained, a deadline can cut the drain short, and every message ends with exactly one known outcome.

From the **operator's** point of view (the `notify` command):

- Stdin lines should go out on a fixed, configurable interval, with nothing lost and nothing duplicated when the library pushes back.
- Ctrl-C or SIGTERM should shut down gracefully within a bounded grace period, with a truthful summary and a meaningful exit status.
- Credentials in the URL must never leak into output.

## 2. Solution

The deliverable is **one Go module**, `github.com/ota-fayz/refurbed-notifier` (Go ≥ 1.26, standard library only at runtime). It contains:

1. **The `notifier` library**, at the module root. `New(Config)` validates everything, then starts exactly `C` workers. `Notify([]byte)` is non-blocking: it either admits a message into a bounded **admission budget** of `Q + C`, or returns one of three admission errors. Workers POST each admitted message exactly once through a library-owned, connection-bounded HTTP transport. They classify the outcome (2xx delivered; category 1 non-2xx; category 2 no valid response) and report failures to a mandatory caller-supplied `ErrorHandler` on the worker goroutine. `Close(ctx)` is one shared, escalatable shutdown. It drains, or, if any participant's context ends, reports in-flight work as category 2 and queued work as *not attempted*. It returns the same result to every caller, and no handler runs after any `Close` returns.

2. **The `notify` executable**, at `cmd/notify`. One reader goroutine parses stdin into lines under a byte-bounded read-credit protocol. A single-owner event loop commits lines to a pending buffer, submits each tick's snapshot on an anchored schedule, applies backpressure on queue-full, handles SIGINT/SIGTERM with a grace period and escalation, and drives exactly one library `Close`. A bounded, non-blocking diagnostic reporter writes escaped details and a final summary to stderr. The exit status is 0, 1, 2, 130, or 143.

---

## 3. User Stories

Actors: **library caller** (a Go developer embedding the library), **operator** (someone running `notify`), **receiver owner**, **supervisor** (a container or service manager), **maintainer** (whoever reviews, tests, or extends the code).

### Library: sending

1. As a library caller, I want to construct a client with just a URL and an error handler, so that I get safe defaults without tuning anything.
2. As a library caller, I want `Notify` to return immediately even when the receiver hangs and the client is full, so that my request path never stalls.
3. As a library caller, I want to tell "queue full", "client closed", and "message too large" apart with `errors.Is`, so that I can retry later, stop, or drop the message accordingly.
4. As a library caller, I want an oversized message to be refused as too large even on a closed client, so that a permanent error is never disguised as a transient one.
5. As a library caller, I want the request body to be exactly my bytes (binary, CRLF, NUL, empty), so that the library never alters my content.
6. As a library caller, I want to reuse or overwrite my slice as soon as `Notify` returns, so that I don't have to manage buffer lifetimes.
7. As a library caller, I want a nil message to behave exactly like an empty one, so that I don't need a special case.
8. As a library caller, I want every request to be a POST to exactly my configured URL, never redirected, so that the notification goes where I said.
9. As a library caller, I want to choose the Content-Type and have invalid media types rejected at construction, so that the header my receiver sees is never malformed.
10. As a library caller, I want messages sent in parallel, so that throughput scales with concurrency and not with latency × count.
11. As a library caller, I want a configurable bound on simultaneous requests, so that I don't overload the receiver.
12. As a library caller, I want the number of TCP connections (active and idle) bounded, so that bursts never exhaust file descriptors.
13. As a library caller, I want retained memory bounded by `(Q + C) × S`, so that I can size my process.
14. As a library caller, I want refused `Notify` calls to allocate nothing, so that a storm of refusals doesn't create garbage.

### Library: failures

15. As a library caller, I want the handler called exactly once per failed admitted message, with the payload snapshot and a cause, so that I can log, persist, or resubmit it.
16. As a library caller, I want a non-2xx response to give me the exact status code, so that I can treat 429 differently from 500.
17. As a library caller, I want "no valid response" (refused, reset, timeout, truncated body) to be a distinct category, so that I know the outcome may be unknown.
18. As a library caller, I want each attempt bounded by a configurable timeout, so that a silent receiver can't hold capacity forever.
19. As a library caller, I want the library never to retry by itself, so that I control duplicates and receiver load.
20. As a library caller, I want admission errors never to reach my handler, and delivery errors never to come back from `Notify`, so that each failure has exactly one reporting path.
21. As a library caller, I want at most `C` handler invocations to run at once, with no goroutine per failure, so that a failure storm can't explode goroutines.
22. As a library caller, I want my handler's panics to crash the process visibly rather than be swallowed, so that bugs surface.
23. As a library caller, I want response bodies never to appear in errors, so that receiver content doesn't leak into my logs.
24. As a library caller, I want error text never to contain my URL or credentials, so that I can log causes safely.

### Library: lifecycle

25. As a library caller, I want `Close(ctx)` to deliver everything already admitted when the receiver is healthy, so that a clean shutdown loses nothing.
26. As a library caller, I want an expiring context to cut the drain short, with in-flight messages reported as delivery failed and queued messages as not attempted, so that shutdown is bounded and every message is accounted for.
27. As a library caller, I want "not attempted" to be distinguishable from delivery failures, so that I know those messages are safe to resubmit elsewhere.
28. As a library caller, I want every `Close` call to join one shared shutdown, where any participant can interrupt it, so that `defer Close` plus an explicit `Close` just works and a second Ctrl-C escalates.
29. As a library caller, I want all `Close` callers to get the same result, and late calls to return it immediately, so that the result is unambiguous.
30. As a library caller, I want a guarantee that no handler runs after any `Close` has returned, so that I can tear down handler state safely.
31. As a library caller, I want `Close(nil)` to return an error instead of panicking, so that a mistake doesn't crash me.
32. As a library caller, I want no idle pooled connection left after `Close`, so that the client releases its file descriptors.
33. As a library caller, I want invalid configuration to fail with an error wrapping `ErrInvalidConfig`, leaving no goroutines or connections behind, so that failed construction needs no cleanup.
34. As a library caller, I want the library never to print or log anything, or touch the global logger, so that my output stays mine.

### Executable: input

35. As an operator, I want each stdin line sent as one message, from a redirected file or an interactive pipe, so that `notify --url U < file` just works.
36. As an operator, I want LF and CRLF endings handled the same way, with everything else (including lone CR and whitespace) kept, so that content is preserved.
37. As an operator, I want an overlong line reported as too large and skipped, without stopping, splitting, or using unbounded memory, so that one bad line doesn't kill a run.
38. As an operator, I want invalid UTF-8 lines reported and skipped, so that the `text/plain; charset=utf-8` header is never a lie.
39. As an operator, I want stdin read continuously but paused when the pending buffer is full, so that my upstream producer gets backpressure instead of unbounded buffering.

### Executable: timing

40. As an operator, I want lines submitted only at ticks of `start + k·I`, never at startup, so that the interval means what it says.
41. As an operator, I want a slow tick to coalesce the missed ticks into one, with no catch-up storm, so that the schedule stays sane under load.
42. As an operator, I want lines that arrive during a tick to wait for a later tick, behind any lines refused for queue-full, so that tick batches are finite and order is preserved.
43. As an operator, I want the program to exit by itself after EOF once everything is delivered, without waiting for an extra tick, so that scripted runs finish promptly.
44. As an operator, I want queue-full refusals retried on later ticks from the refused line, never busy-looped, so that nothing is lost or duplicated.

### Executable: shutdown

45. As an operator, I want the first Ctrl-C to stop taking input, report how many pending lines were not submitted, and drain admitted messages for a grace period, so that shutdown is graceful but bounded.
46. As an operator, I want a second Ctrl-C (or SIGTERM) to interrupt the drain immediately, so that I am never stuck waiting.
47. As a supervisor, I want SIGTERM to behave like SIGINT, with exit status 143, so that container stops are graceful and identifiable.
48. As an operator, I want shutdown never to wait for a blocked stdin read, so that an idle pipe can't hang the exit.
49. As an operator, I want a grace period of 0 to mean "interrupt immediately", so that I can opt out of draining.
50. As an operator, I want SIGQUIT, SIGHUP, and other signals left at their defaults, so that standard debugging still works.
51. As an operator, I want a broken stdout or stderr pipe not to kill the process, so that `notify ... 2>&1 | head` still delivers correctly.

### Executable: reporting

52. As an operator, I want each failure reported on stderr with a short, escaped excerpt and the cause, never the full payload, so that I can diagnose problems without flooding or leaking.
53. As an operator, I want a final summary on stderr (delivered, failed by category, not attempted, too large, invalid encoding, not submitted, read errors, details suppressed), even on full success, so that I know exactly what happened.
54. As an operator, I want a slow or broken stderr never to slow delivery or change outcomes or exit status, so that diagnostics are strictly best effort.
55. As an operator, I want exit status 0 only when every line was delivered, 1 for any failure, 2 for bad invocation, and 130/143 for signal-initiated shutdown, so that scripts can branch on the result.
56. As an operator, I want stdout to stay empty except for `--help`, so that piping stdout is safe.

### Executable: CLI

57. As an operator, I want `--url` validated (absolute http/https with a host) before any input is read, so that typos fail fast with exit 2.
58. As an operator, I want `-i/--interval` in Go duration syntax, defaulting to 5s, so that the PDF's example works unchanged.
59. As an operator, I want flags for grace period, timeout, concurrency, queue capacity, and maximum message size, with 0 meaning the library default, so that I can tune without learning two sets of rules.
60. As an operator, I want positional arguments rejected, so that `notify --url U file.txt` doesn't silently ignore the file.
61. As an operator, I want URL credentials used for Basic auth but never shown in any output, so that secrets stay secret.

### Maintainer

62. As a maintainer, I want the runtime to depend only on the standard library, enforced in CI, so that importers inherit no dependencies.
63. As a maintainer, I want CI on Ubuntu and macOS × Go 1.26.x and 1.27.x, with vet, gofmt, tests, and race tests, so that toolchain drift is caught.
64. As a maintainer, I want concurrency and timing tests to be deterministic (`testing/synctest`), so that they never flake.
65. As a maintainer, I want real signals, exit codes, and pipe behaviour verified in subprocesses, so that tests reflect production.
66. As a maintainer, I want every acceptance criterion mapped to a named test, so that coverage is auditable.

---

## 4. Implementation Decisions

### 4.1 Module and package structure (objectives 2, 8)

**Module.** `go.mod` declares module `github.com/ota-fayz/refurbed-notifier` and `go 1.26`, with **no `require` directives** (§5.9: no third-party test dependencies are planned). The `go 1.26` directive also turns on Go ≥ 1.23 timer semantics: `Stop`/`Reset` never deliver stale values. The scheduler relies on this.

**Library: root package `notifier`, one package, split by file (ADR-0011 PK2/PK3).**

| File | Responsibility |
| --- | --- |
| `doc.go` | Package documentation (AD13): defaults, maximums, Notify precedence, handler obligations, delivery semantics, no ordering, panic policy, Basic auth/HTTPS, D29 caveat, resource and lifecycle guarantees. |
| `config.go` | `Config`, exported defaults, unexported maximums and fixed limits, `resolvedConfig`, `validate(Config) (resolvedConfig, error)`. No goroutines, no long-lived allocations. |
| `errors.go` | The sentinels, `HTTPStatusError`, `TransportError`, unexported `interruptedError`, `newTransportError`, `errNilContext`. |
| `failure.go` | `ErrorHandler`, `Failure` and its accessors. |
| `client.go` | The `lifecycle` state type, the `Client` struct, `New`, unexported `newClient(cfg, hooks)`, `Notify` (the admission ledger), built from two unexported steps: `reserve` (under `mu`) and `handoff` (copy, send, release). |
| `worker.go` | Worker loop, attempt-start boundary, terminal-outcome accounting, and the worker exit path `exit` (last-worker finalisation: fix the result, `finished`, `cancelLifetime`, registry `shutdown`, `close(done)`). |
| `transport.go` | `newTransport(resolvedConfig, hooks, *connRegistry)` (the owned `*http.Transport`; **no `http.Client`**; its `DialContext` is the registry wrapper), the precomputed credential-free target URL and Basic `Authorization` value, `newAttemptRequest` (one-shot body, SD19), `attempt`, `drain`, classification. |
| `registry.go` | _(Revision 3, F1 and OQ-8.)_ `connRegistry` (including the C-slot semaphore), `trackedConn`, `pendingDial`, `attemptCtxKey`, the wrapping `dialContext`, and `shutdown` (the closing-first closure sequence, §4.6). No goroutines. |
| `shutdown.go` | `Close` and `interrupt`. |
| `hooks.go` | Unexported `hooks` struct (test seams, §4.8). Zero value means production behaviour. |
| `export_test.go` | Exposes seams to the package's own tests only. |

**Executable: `cmd/notify` (ADR-0011 PK4).**

| Path | Responsibility |
| --- | --- |
| `cmd/notify/main.go` | `main`: install the SIGPIPE sink, call `run`, `os.Exit`. Nothing else. |
| `cmd/notify/run.go` | `run(args, stdin, stdout, stderr) int`: parse → construct reporter and client → register signals → `app.Run` → `report.Finalize` → exit code. Also the unexported subprocess hook variable (§4.9). |
| `cmd/notify/internal/cli` | `Parse`, `Options`, `ErrHelp`, `UsageError`, `WriteUsage`. Imports `notifier` for `Config` and defaults only. |
| `cmd/notify/internal/input` | `LineReader` (pure D21 parser over an `io.Reader`), `Event`, `Run` (the credit-driven reader goroutine body). Does **not** import `notifier`. |
| `cmd/notify/internal/schedule` | `FirstBoundaryAfter` (pure), `Scheduler` (one `time.Timer`). Does **not** import `notifier`. |
| `cmd/notify/internal/report` | `Record`, `Reporter` (handler, offer, writer goroutine, finalisation), rendering and escaping, summary. Imports `notifier` (public `Failure` and error types). |
| `cmd/notify/internal/app` | The event loop: the `Notifier` and `Diagnostics` consumer interfaces, `Deps`, `Run`, `Result`, `ExitCode`. Imports `input`, `schedule`, `report` (types), and `notifier` (**sentinel errors only**: `ErrQueueFull`, `ErrClosed`, `ErrMessageTooLarge`, `ErrInterrupted`). |

**Dependency direction (acyclic; Go's `internal` rule prevents any reverse edge into `cmd/notify/...`):**

```
cmd/notify (main, run) ──▶ cli, input, schedule, report, app, notifier
app      ──▶ input, schedule, report, notifier (sentinels: ErrQueueFull, ErrClosed, ErrMessageTooLarge, ErrInterrupted)
report   ──▶ notifier (Failure, HTTPStatusError, TransportError, ErrNotAttempted)
cli      ──▶ notifier (Config, Default* constants)
input    ──▶ (standard library only)
schedule ──▶ (standard library only)
notifier ──▶ (standard library only)
```

*Clarification of AD11 PK4:* the architecture diagram shows `app` depending only on the consumer-defined interface. `app` must also import public sentinel values, for two purposes:
- to classify `Notify` results: `ErrQueueFull`, `ErrClosed` and `ErrMessageTooLarge` (§4.13 `runTick`);
- to classify the result of `Close`, that is, whether the shutdown drain was interrupted: `ErrInterrupted` (§4.13 `finish`, step 3).

That is still public API only (EXE-F1). `ErrInterrupted` is already part of the approved API (§4.2), so the API doesn't change.

The package-boundary rule stays strict:
- `app` may reference exactly these four `notifier` identifiers and nothing else;
- `app` never names `*notifier.Client`;
- no other executable package gains any `notifier` identifier through this clarification.

`TestImports_PublicAPIOnly` enforces the dependency table above. `ErrInterrupted` is first used in ticket 16, which adds it to the test's `app` rule and verifies the use through the `app` shutdown tests.

### 4.2 Public Go API (objective 1)

All identifiers below are the complete exported surface of package `notifier`. Nothing else is exported from non-test files.

```go
// Exported defaults (AD4 P1, AD6 §1).
const (
    DefaultRequestTimeout = 5 * time.Second
    DefaultMaxConcurrency = 16
    DefaultQueueCapacity  = 1024
    DefaultMaxMessageSize = 64 << 10 // 65 536 bytes
    DefaultContentType    = "application/octet-stream"
)

type Config struct {
    URL            string        // required; absolute http/https URL with a non-empty host; userinfo → explicit Basic Authorization header, never sent in the URL
    ErrorHandler   ErrorHandler  // required (D13); called on worker goroutines
    RequestTimeout time.Duration // 0 → DefaultRequestTimeout; < 0 → invalid
    MaxConcurrency int           // C. 0 → default; < 0 or > 64 → invalid
    QueueCapacity  int           // Q. 0 → default; < 0 or > 1 048 576 → invalid
    MaxMessageSize int           // S in bytes. 0 → default; < 0 or > 64 MiB → invalid
    ContentType    string        // "" → DefaultContentType; must parse with mime.ParseMediaType; sent verbatim
}

type ErrorHandler func(Failure)

type Failure struct{ /* unexported: message []byte; cause error */ }
func (f Failure) Message() []byte // library-owned snapshot; the handler may keep or modify it
func (f Failure) Cause() error    // *HTTPStatusError | *TransportError | ErrNotAttempted

func New(cfg Config) (*Client, error)
type Client struct{ /* unexported */ }
func (c *Client) Notify(message []byte) error
func (c *Client) Close(ctx context.Context) error

// Admission errors (AD4 P3).
var ErrQueueFull, ErrClosed, ErrMessageTooLarge error
// Other sentinels.
var ErrNotAttempted  error // Failure cause for not-attempted messages (D6.4)
var ErrInterrupted   error // matched by Close's error and by causes of interrupted attempts
var ErrInvalidConfig error // wrapped by every construction error

type HTTPStatusError struct{ StatusCode int }       // category 1
func (e *HTTPStatusError) Error() string
type TransportError struct{ /* unexported */ }      // category 2
func (e *TransportError) Error() string
func (e *TransportError) Unwrap() []error
```

**Error text (normative; AC9, AD5 H6).** No error text produced or retained by the library, including every `Failure` cause, `Close` result, and construction error, may expose any of the following:
- the **configured URL as a whole** (its string form, redacted or not);
- URL **userinfo or credentials** (username, password, or the `Authorization` header value);
- the URL **path or query**;
- **request headers**, or request or response **body content**.

**Permitted:** a safe underlying network cause kept inside `TransportError` may name the **remote host name or IP:port** being dialled or read from, for example `dial tcp 127.0.0.1:8080: connect: connection refused` or `lookup receiver.example: no such host`. This is consistent with AD5 H6 ("its safe inner cause is kept") and with §4.6 ("What a 'safe' cause may contain"). A host or address is not the URL: it carries no scheme, userinfo, path, or query. The library's own texts below never add even the host.

| Value | `Error()` |
| --- | --- |
| `ErrQueueFull` | `notifier: queue full` |
| `ErrClosed` | `notifier: client closed` |
| `ErrMessageTooLarge` | `notifier: message too large` |
| `ErrNotAttempted` | `notifier: not attempted` |
| `ErrInterrupted` | `notifier: shutdown interrupted` |
| `ErrInvalidConfig` | `notifier: invalid configuration` |
| `*HTTPStatusError` | `notifier: non-2xx response: 503 Service Unavailable` (the code plus `http.StatusText(code)`; just the code when the text is empty). The receiver's own reason phrase is **never** used. |
| `*TransportError` | `notifier: no valid response: <safe cause>`, with ` (<ctx cause>)` appended when a context cause is present and not already matched by the safe cause. |
| `interruptedError` (from `Close`) | `notifier: shutdown interrupted: <context error>` |
| construction errors | `notifier: invalid configuration: <field-specific reason>` (§4.3). Never echoes the URL. |
| `errNilContext` | `notifier: Close requires a non-nil context` (wraps nothing) |

**Matching contract:**

- `errors.As(cause, new(*HTTPStatusError))` means category 1. `errors.As(cause, new(*TransportError))` means category 2. `errors.Is(cause, ErrNotAttempted)` means not attempted. Exactly one of the three holds for every `Failure`.
- A `TransportError` from a per-attempt timeout matches `context.DeadlineExceeded` and **not** `ErrInterrupted`.
- A `TransportError` from a shutdown interrupt matches `ErrInterrupted` (and usually `context.Canceled`), and **not** `context.DeadlineExceeded`.
- A `TransportError` from a network failure matches the underlying `net`/`syscall` error (e.g. `syscall.ECONNREFUSED`, `io.ErrUnexpectedEOF`) through `Unwrap() []error`.
- `Close`'s interrupted error matches `ErrInterrupted` **and** the `ctx.Err()` (`context.Canceled` or `context.DeadlineExceeded`) of the participant whose context ended first. Every caller receives the same stored value.

**Zero `Client` value.** A `Client` not obtained from `New` (e.g. `var c notifier.Client`) is unsupported. To honour D14 anyway: `Notify` on it returns `ErrClosed`, and `Close` on it returns an ordinary non-nil error. It never panics. Detection: the unexported handler field is nil (only `New` sets it). A nil `*Client` receiver is a programming error and may panic, as usual in Go.

### 4.3 Configuration validation and resource limits (objective 13)

`validate` runs entirely before any long-lived resource is created (AC5, AD6 §2). It returns the **first** violation, checked in this fixed order:

| # | Check | Reason text after `notifier: invalid configuration: ` |
| --- | --- | --- |
| 1 | `ErrorHandler == nil` | `ErrorHandler is required` |
| 2 | `url.Parse(URL)` fails; or `!u.IsAbs()`; or scheme ∉ {`http`, `https`}; or `u.Hostname() == ""` | `URL must be an absolute http or https URL with a non-empty host` (the parse error is **not** wrapped, because `*url.Error` contains the raw URL) |
| 3 | `RequestTimeout < 0` | `RequestTimeout must not be negative` |
| 4 | `MaxConcurrency < 0 \|\| > 64` | `MaxConcurrency must be between 0 and 64 (got N)` |
| 5 | `QueueCapacity < 0 \|\| > 1 048 576` | `QueueCapacity must be between 0 and 1048576 (got N)` |
| 6 | `MaxMessageSize < 0 \|\| > 67 108 864` | `MaxMessageSize must be between 0 and 67108864 (got N)` |
| 7 | after resolving zeros: `int64(Q + C) × int64(S) > 1 << 30` | `(QueueCapacity + MaxConcurrency) × MaxMessageSize must not exceed 1073741824 bytes` |
| 8 | `ContentType != ""` and `mime.ParseMediaType` returns any error | `ContentType is not a valid media type` |

- Arithmetic: checks 4–6 bound each factor first, so check 7 cannot overflow in `int64` on any platform.
- Every error is `fmt.Errorf("%w: …", ErrInvalidConfig)`.

**Unexported constants (documented in `doc.go`):**

| Constant | Value |
| --- | --- |
| `maxConcurrency` | 64 |
| `maxQueueCapacity` | 1 048 576 |
| `maxMessageSize` | 64 MiB |
| `maxRetainedPayload` | 1 GiB |
| `responseDrainLimit` (L) | 64 KiB |
| `drainScratchSize` | 8 KiB |
| `idleConnTimeout` | 30 s |
| `maxResponseHeaderBytes` | 64 KiB (`64 << 10`); set as `Transport.MaxResponseHeaderBytes` (OQ-4, ADR-0005 amendment) |

**Resolved defaults:** C = 16, Q = 1 024, S = 65 536, T = 5 s, Content-Type `application/octet-stream`. The executable overrides Content-Type with `text/plain; charset=utf-8` (D10, D23 C6).

**Resource bounds held by notifier-owned code** (AD6 §7, unchanged):

| Bound | Value |
| --- | --- |
| Retained payload snapshots | ≤ (Q + C) × S (65 MiB default, 1 GiB cap) |
| Work channel | Q + C slots |
| Drain scratch | C × 8 KiB |
| Sockets | ≤ C |
| Application goroutines | exactly C |
| Executable, pending input | P = max(1 MiB, S + 64) |
| Executable, line assembly | `cap(acc)` ≤ S + 1 bytes; the terminator is never stored (within AD6's ≤ S + 2 B bound) |
| Executable, read-ahead | R = 64 KiB |
| Executable, diagnostic queue | D = 2 048 records of ≤ 1 KiB each |
| Executable, render buffer | ≤ 1 KiB |

The executable's line-assembly bound is a **capacity** bound: `cap(acc) ≤ S + 1` (§4.11). It is not merely a length bound.

**Transport-level bounds (not notifier-owned buffers; shown separately and not added to the AD6 §7 total):**

| Bound | Per in-flight attempt | Defaults (C = 16) | Hard maximum (C = 64) |
| --- | --- | --- | --- |
| Response header bytes the transport will read (`MaxResponseHeaderBytes`) | 64 KiB for HTTP/1; 64 KiB + 320 for HTTP/2 (Go pads the HTTP/2 header-list limit by 10 × 32 B) | ≈ 1 MiB | ≈ 4 MiB |

Without this setting, Go's default is 10 MiB per response (≈ 640 MiB at C = 64). A response whose headers exceed the limit is a category-2 delivery error.

### 4.4 Admission ledger, Q + C accounting, linearisation points (objectives 3, 4)

**Owned state (all in `Client`).**

| Field | Kind | Guarded by | Meaning |
| --- | --- | --- | --- |
| `cfg` | immutable | none | resolved configuration |
| `work` | `chan []byte`, cap Q + C | channel semantics | snapshots awaiting a worker |
| `inProgress` | `int` | `mu` | Notify reservations whose copy and send are not finished (AD2's `inProgress`) |
| `handoffsDone` | `chan struct{}`, unbuffered, created in `New` | closed exactly once, under `mu` | closed when `state ≠ open` **and** `inProgress == 0`: no admitted message can still be on its way into `work` |
| `handoffsClosed` | `bool` | `mu` | guards the single `close(handoffsDone)` |
| `mu` | `sync.Mutex` | none | the admission mutex (ledger, lifecycle, attempt start, handoff completion) |
| `state` | `lifecycle` (`open`, `draining`, `interrupting`, `finished`) | `mu` | the shared shutdown state |
| `unfinished` | `int` | `mu` | admitted messages without a completed terminal outcome |
| `liveWorkers` | `int` | `mu` | workers not yet exited. **Decision:** a counter under `mu`, not a WaitGroup, because the last decrement also fixes the result. |
| `trigger` | `error` | `mu` | `ctx.Err()` of the first interrupting participant |
| `result` | `error` | written under `mu` before `close(done)`; read after `<-done` | nil or `*interruptedError` |
| `done` | `chan struct{}` | closed once by the last worker | wakes every `Close` caller |
| `lifetime` / `cancelLifetime` | `context.WithCancelCause(context.Background())` | none | parent of every attempt context |

**`Notify(message)` sequence** (AD2 §3, AD4 P8; precedence verified by LIB-F3a). `Notify` is `reserve` followed by `handoff`. The split exists so in-package tests can pause a Notify between the two steps (§4.8, §5.3). Production code always runs them back to back.

```go
func (c *Client) reserve(size int) error // steps 1–7
func (c *Client) handoff(message []byte) // steps 8–11
```

1. If `c.handler == nil` (zero `Client`), return `ErrClosed`.
2. If `len(message) > c.cfg.maxSize`, return `ErrMessageTooLarge`. No lock, no allocation. `len(nil) == 0`, so nil is never too large (D25).
3. `mu.Lock()`.
4. If `state != open`, unlock and return `ErrClosed`.
5. If `unfinished == Q + C`, unlock and return `ErrQueueFull`.
6. `unfinished++`, `inProgress++`. **This is the admission linearisation point.**
7. `mu.Unlock()`.
8. `snapshot := make([]byte, len(message)); copy(snapshot, message)`. Allocation happens **only after** the reservation (AC1). A zero-length snapshot allocates nothing.
9. `c.work <- snapshot`. This never blocks: (buffered + reserved-not-sent) ≤ `unfinished` ≤ Q + C = capacity (AD2 proof).
10. **Handoff completion:** `mu.Lock(); inProgress--`. If `state != open && inProgress == 0 && !handoffsClosed`, then `close(handoffsDone)` and set `handoffsClosed = true`. `mu.Unlock()`.
11. Return nil.

- Steps 2, 4 and 5 return package-level sentinels, so a refused call allocates **0 bytes** (LIB-P4, verified with `testing.AllocsPerRun`).
- `mu` is never held across the copy, the send, I/O, a handler call, or any wait (invariant 6). Step 10 is O(1). An admitted `Notify` takes `mu` twice; LIB-N1 is unaffected.

**Handoff-completion rule.** `handoffsDone` is closed exactly once, under `mu`, by whichever party first observes `state ≠ open ∧ inProgress == 0`:
- the first `Close`, at its admission boundary, if no reservation is in progress (§4.7 step 2); or
- the last in-progress `Notify`, at step 10.

No reservation can start after `state ≠ open`, so `inProgress` only decreases from then on, and the condition becomes true exactly once. The wait on `handoffsDone` is bounded: a pending reservation only has to copy at most S bytes, make a send that never blocks, and take `mu` for O(1) work. The wait never depends on the receiver, the workers, or handlers. **Decision (SD1, revised):** a mutex-guarded counter plus a close-once channel, not a `sync.WaitGroup`. A WaitGroup can't be selected together with a context, and §4.7 must observe `ctx.Done()` while handoffs are still in progress.

**Linearisation points (complete list):**

| Operation | Linearisation point |
| --- | --- |
| `Notify` → `ErrMessageTooLarge` | the length check (step 2). State-independent, because S is immutable. |
| `Notify` → `ErrClosed` / `ErrQueueFull` / admitted | the state and budget read under `mu` (steps 4–6) |
| Close admission boundary | the first `Close` sets `open → draining` under `mu` |
| All admitted messages handed off | `close(handoffsDone)` under `mu` (by the first `Close` or the last in-progress `Notify`) |
| Work channel closed | the first `Close` calls `close(work)` after `<-handoffsDone`; never before |
| Interrupt | `draining → interrupting` under `mu`, in the same critical section as `cancelLifetime(ErrInterrupted)`. It can happen **before** `handoffsDone` is closed (§4.7). |
| Attempt start | the worker reads `state` under `mu` (§4.5 step 2) |
| Terminal outcome complete | `unfinished--` under `mu`, after the handler returns |
| Shutdown result | the last worker sets `finished` and `result` under `mu` |
| `Close` return | after `<-done`, which happens after `CloseIdleConnections` **and** the connection registry's closure (§4.6; revision 3) |

**Sequence: Notify racing Close.**

```mermaid
sequenceDiagram
    autonumber
    participant N as Notify (goroutine A)
    participant M as mu (ledger)
    participant W as work chan (cap Q+C)
    participant C as first Close (goroutine B)
    N->>N: len(m) > S ? → ErrMessageTooLarge (no lock)
    N->>M: Lock
    alt state ≠ open
        M-->>N: Unlock, return ErrClosed
    else unfinished == Q+C
        M-->>N: Unlock, return ErrQueueFull
    else admit (LP)
        N->>M: unfinished++, inProgress++, Unlock
    end
    C->>M: Lock, state open→draining (LP admission boundary), inProgress=1 → handoffsDone stays open, Unlock
    Note over C: every later Notify sees state≠open → ErrClosed
    C->>C: select { handoffsDone | ctx.Done } (ctx observed while A is mid-handoff)
    N->>N: snapshot := copy(m)
    N->>W: send snapshot (never blocks)
    N->>M: Lock, inProgress-- → 0, state≠open → close(handoffsDone), Unlock
    N->>N: return nil
    C->>C: <-handoffsDone
    C->>W: close(work) — no send can follow
```

### 4.5 Worker pool and HTTP attempt execution (objective 5)

**Lifecycle.** `New` starts exactly C goroutines running `worker(scratch)`. Each worker gets its own `make([]byte, 8<<10)` drain scratch. Workers never start on demand and never exit early.

**`worker` loop**, for each `msg` received from `work` until the channel is closed and empty:

1. Receive `msg`. Ownership moves from the channel to this worker.
2. **Attempt-start boundary (AD3 §3):** `mu.Lock()`; `interrupted := state == interrupting`; `mu.Unlock()`. No marker is needed: the ordered read under `mu` *is* the mark.
   - Reading `open` or `draining` means the attempt **has started**. Any later interrupt cancels `lifetime`, which also cancels an attempt context derived afterwards. The outcome is then category 2, even if no byte reached the network.
   - Reading `interrupting` means **not attempted**. No request is constructed.
3. `cause := ErrNotAttempted` if interrupted, otherwise `cause := c.attempt(msg, scratch)` (§4.6). The attempt context is cancelled before `attempt` returns.
4. If `cause != nil`, call `c.handler(Failure{message: msg, cause: cause})` **synchronously on this goroutine**. No `recover` and no `defer` (D14). A handler panic terminates the process.
5. `mu.Lock(); unfinished--; mu.Unlock()`. Then, if the test hook is set, call `hooks.onOutcome(kind)` (§4.8). It is called **exactly once per terminal outcome** (delivered, category 1, category 2, not attempted), **outside `mu`**, after the handler has returned, and before this worker takes its next message or exits. Every outcome is therefore observed before `done` is closed.
6. Loop.

**Exit path** (after `range work` ends):

1. `mu.Lock(); liveWorkers--`.
2. If this was the last worker: set `result` (`&interruptedError{trigger}` if `state == interrupting`, otherwise nil), then `state = finished`.
3. `mu.Unlock()`.
4. If last: `cancelLifetime(ErrClosed)` (releases context resources; no attempts remain), then `c.conns.shutdown(c.transport)`, then `close(done)`.
   - `shutdown` is closing-first (SD21). It sets the registry to closing, which wakes and refuses slot waiters, then calls `transport.CloseIdleConnections()` outside the registry mutex, cancels in-flight dials, closes the remaining connections, and waits until connections, dials and slot tokens are all zero (§4.6 "Connection registry"; revision 3, F1 and OQ-8).
   - It runs on this goroutine, so no goroutine is added.

**Invariants:**

- At most C attempts or handler invocations at once (one per worker).
- Exactly C application goroutines. The connection registry adds none (§4.6).
- `unfinished` is decremented only after the outcome is complete, including the handler's return. This is what makes LIB-Q2's "exactly one more admission" exact.
- During an interrupted shutdown, queued messages are reported as not attempted by these same C workers.

**Sequence: attempt start vs. interrupt.**

```mermaid
sequenceDiagram
    autonumber
    participant Wk as Worker
    participant M as mu
    participant X as Close caller whose ctx ended
    Wk->>Wk: msg := <-work
    alt worker acquires mu first
        Wk->>M: Lock, read state=draining → started, Unlock
        X->>M: Lock, draining→interrupting, trigger=ctx.Err(), cancelLifetime(ErrInterrupted), Unlock
        Wk->>Wk: attemptCtx (child of lifetime) is/gets cancelled
        Wk->>Wk: TransportError{…, Is ErrInterrupted} → category 2
    else interrupt acquires mu first
        X->>M: Lock, draining→interrupting, cancel, Unlock
        Wk->>M: Lock, read state=interrupting → not attempted, Unlock
        Note over Wk: no HTTP request is built or sent
    end
    Wk->>Wk: handler(Failure{msg, cause}) on this goroutine
    Wk->>M: Lock, unfinished--, Unlock
```

### 4.6 HTTP transport, response drain, error classification (objective 6)

**Construction** (`newTransport`, called in `New` after validation; it starts no goroutines). The library owns **only an `*http.Transport`** and calls `Transport.RoundTrip` directly. **No `http.Client` is constructed** (OQ-1 option A; ADR-0005 amended 2026-11-27).

| Setting | Value | Source |
| --- | --- | --- |
| `Proxy` | `http.ProxyFromEnvironment` | AD5 H3 |
| `DialContext` | `c.conns.dialContext(base)`, where `base` is `hooks.dialContext` if set, otherwise `(&net.Dialer{}).DialContext`. The connection registry wraps **whichever dialer is in effect**, so in-memory tests exercise it too (revision 3, F1). | AD5 H2, H7 (amended 2026-11-28) |
| `TLSClientConfig` | `hooks.tlsClientConfig.Clone()` if the hook is set, otherwise nil. The transport never receives, or mutates, the test's own `*tls.Config` value. | test seam (§4.8) |
| `MaxConnsPerHost`, `MaxIdleConnsPerHost`, `MaxIdleConns` | C | AD5 H3 |
| `IdleConnTimeout` | 30 s | AD6 |
| `Protocols` | `protocols := new(http.Protocols); protocols.SetHTTP1(true); protocols.SetHTTP2(true); transport.Protocols = protocols`. HTTP/2 is negotiated over TLS only (h2c is not enabled). **Decision SD2** (closes the AD5 H3 review item): `Transport.Protocols` rather than `ForceAttemptHTTP2`, because it states the protocol set explicitly and Go 1.26's `Transport.protocols()` returns it unchanged whatever the dialer or TLS config. | AD5 H3 |
| `DisableCompression` | `true`. **Decision SD3:** L then bounds bytes as received, and the transport never decompresses a body we discard. | spec |
| `MaxResponseHeaderBytes` | `64 << 10`. Larger response headers fail the attempt (category 2). HTTP/2 applies 64 KiB + 320 (Go's per-field padding). | OQ-4; ADR-0005/0006 amended |
| `ResponseHeaderTimeout`, `TLSHandshakeTimeout`, `ExpectContinueTimeout` | unset (0). The attempt context is the only deadline (AD5 H4). | AD5 H4 |
| Redirects | `Transport.RoundTrip` has no redirect logic: it returns every 3xx as a response and never parses `Location`. No `CheckRedirect`, no `http.ErrUseLastResponse`. | OQ-1 |

**Precomputed in `New` (immutable):**
- `targetURL string`: the parsed URL with `User` set to nil, re-serialised. The request URL therefore **never contains userinfo**, so no transport, proxy, or error path can see credentials through the URL.
- `authorization string`: if the parsed URL had userinfo, `"Basic " + base64(username + ":" + password)`, where `password` is `""` when absent. This matches `http.Client`'s rule `u.User != nil`, which `RoundTrip` alone would not apply (Go 1.26.11 `Transport` reads userinfo only from a *proxy* URL). Otherwise empty. This value is never formatted into any error or output.

**`attempt(msg, scratch) error`:**

1. `ctx, cancel := context.WithTimeout(c.lifetime, c.cfg.timeout)`; `defer cancel()`. _(Revision 3, OQ-8, SD20:)_ then `ctx = context.WithValue(ctx, attemptCtxKey{}, ctx)`, so the connection registry's slot wait can observe this attempt's deadline and interrupt. net/http's dial context drops cancellation but keeps values.
2. `req, err := newAttemptRequest(ctx, c.targetURL, msg)` (revision 3, F2; SD19). This is a pure helper, exposed to tests as `NewAttemptRequestForTest`:

   ```go
   func newAttemptRequest(ctx context.Context, targetURL string, msg []byte) (*http.Request, error) {
       body := io.NopCloser(bytes.NewReader(msg))
       req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, body)
       if err != nil {
           return nil, err
       }
       req.ContentLength = int64(len(msg))
       req.GetBody = nil
       return req, nil
   }
   ```

   - **One-shot for every message, empty ones included.** `http.NoBody` is never used.
     - `NewRequestWithContext` sets `ContentLength` and `GetBody` only for `*bytes.Buffer`, `*bytes.Reader` and `*strings.Reader` bodies, never for the `io.NopCloser` wrapper. Both fields are therefore set explicitly, which makes the intent visible.
     - The body stays non-replayable after it has been consumed. A second read returns `(0, io.EOF)`, and nothing can produce the bytes again.
   - **Effect on transport retries (D3 clarification, 2026-11-28).** Once any body byte has been read, neither HTTP/1 (`rewindBody` → `errCannotRewind`) nor HTTP/2 ("cannot retry … after Request.Body was written") can send the request again. See the D3 transport-retry note below.
   - **Empty message.** The body is non-nil and non-replayable, with `ContentLength == 0`. Go treats a zero `ContentLength` with a non-nil body as **unknown length**:
     - HTTP/1 may frame the request as `Transfer-Encoding: chunked` with an empty body (measured on 1.26.11 and 1.27.4: it does);
     - HTTP/2 sends an empty request body.
     - Either way the receiver observes **exactly zero payload bytes** (LIB-NIL2's "equivalent empty body"). **No claim is made that an empty message is sent as `Content-Length: 0`.**
   - A construction error cannot happen for a validated URL. If it does anyway, it is classified via `newTransportError`.
3. `req.Header.Set("Content-Type", c.cfg.contentType)`. If `c.authorization != ""`, also `req.Header.Set("Authorization", c.authorization)`. No other headers. Never `Idempotency-Key` (D3 note).
4. `resp, err := c.transport.RoundTrip(req)`.
   - `err != nil`: if `resp != nil` (defensive), close its body; then return `newTransportError(ctx, err)`.
   - `err == nil && resp == nil` (defensive, against the `RoundTripper` contract): return `newTransportError(ctx, errNoResponse)`, where `errNoResponse` is an unexported constant error.
5. `_, readErr := drain(resp.Body, scratch, responseDrainLimit)`, then `resp.Body.Close()` (always, including for 3xx). `attempt` has no use for the drained byte count; `drain` still returns it for its unit tests (§5.10).
6. `clear(scratch)`: the **whole** scratch buffer, unconditionally, on every attempt that reached step 5. The clearing length is never derived from the drained byte count. That count is cumulative across Reads rather than the extent of bytes left in the buffer, and the worker reuses the same scratch across attempts. A prefix clear would therefore leave bytes from an earlier, longer response in the rest of the buffer, and an empty response would clear nothing. Clearing everything guarantees that no response bytes remain in worker memory after classification (LIB-B8, SD4). The cost is one 8 KiB clear per attempt.
7. Return `classify(ctx, resp.StatusCode, readErr)`, using the pure helper `classify(ctx context.Context, statusCode int, readErr error) error`, which is unit-testable and exposed to tests as `Classify`:
   - `readErr != nil` → `newTransportError(ctx, readErr)` (category 2, takes precedence over the status code). By `drain`'s ordering, `readErr` is non-nil only when the read failed with `total < L`.
   - `200 <= statusCode && statusCode <= 299` → nil (delivered).
   - otherwise → `&HTTPStatusError{StatusCode: statusCode}` (category 1). This includes 1xx such as 101, 3xx, 4xx, 5xx, and codes 600–999.

**`drain(r io.Reader, scratch []byte, limit int64) (int64, error)`** is a pure, unit-testable function:

Precondition (always true for the fixed L = 64 KiB and the 8 KiB scratch): `limit > 0` and `len(scratch) > 0`. State: `var total int64`.

Loop body, with typed intermediates so that every expression is valid Go 1.26 (`Read` returns `n int`; `total` and `limit` are `int64`; slice bounds are `int`):

- (a) `remaining := limit - total`. This is an `int64` and is always `> 0` here, because precedence step 2 below returns as soon as `total == limit`.
- (b) `want := int(min(int64(len(scratch)), remaining))`. Both `min` operands are `int64`. The result is in `[1, len(scratch)]`, so the conversion to `int` cannot overflow or truncate.
- (c) `n, err := r.Read(scratch[:want])`.

A Read may legally return `n > 0` **together with** a non-EOF error (the `io.Reader` contract), so the bytes are always accounted for before the error is looked at. After **each** Read, apply these steps in this exact order:

1. `total += int64(n)`.
2. If `total == limit`, return `(total, nil)`. The bounded drain is complete, **even if the same Read also returned a non-EOF error**: the drain limit `L` was reached, which is one of the two completion conditions (EOF or L) of AD5 H5.
3. If `err == io.EOF`, return `(total, nil)`.
4. If `err != nil`, return `(total, err)`. This is a read failure before EOF or L (`total < limit`), so category 2.
5. Otherwise, continue the loop. A `(0, nil)` Read is retried, as the `io.Reader` contract allows.

So at most `limit` bytes are requested at application level (LIB-B3), and memory stays at the fixed scratch. `io.Copy` and `io.Discard` are not used (AD5 H5). `drain` never calls Read again after step 2. Each request size `want` is at most `remaining = limit - total`, and the `io.Reader` contract guarantees `0 <= n <= want`, so `total` can't exceed `limit`.

**`newTransportError(attemptCtx, err) *TransportError`:**

1. `safe := err`. While `safe` is a `*url.Error`, set `safe = safe.Err`. This drops every layer that carries the URL (AD5 H6). `Transport.RoundTrip` doesn't wrap its errors in `*url.Error` (only `http.Client` does), so this step is now defensive. It stays, because a future Go version or a proxy path could introduce one. None of the error texts in Go 1.26.11's `Transport.roundTrip` include the request URL, and the request URL has no userinfo anyway.
2. If `attemptCtx.Err() != nil`, set `ctxCause = context.Cause(attemptCtx)`. That yields `context.DeadlineExceeded` for a per-attempt timeout, or `ErrInterrupted` when the lifetime context was cancelled by an interrupt (its cause propagates to children).
3. `Unwrap()` returns the non-nil elements of `[]error{safe, ctxCause}`.

**What a "safe" cause may contain.** Inner causes such as `*net.OpError`, `*net.DNSError`, `*tls.CertificateVerificationError`, `io.ErrUnexpectedEOF`, and HTTP/2 stream errors may include the remote **host name or IP:port**. They never include userinfo, path, or query. The architecture treats them as safe (AD5 H6: "its safe inner cause is kept"), and this spec does not tighten that. EXE-C2 tests assert the stronger property that matters: username and password never appear.

**Classification table** (normative; LIB-F6f, LIB-F6g, LIB-B1–B8):

| Event | Outcome |
| --- | --- |
| dial refused, DNS failure, TLS failure, malformed status line, reset before headers | category 2 |
| response headers larger than `MaxResponseHeaderBytes` (HTTP/1: `net/http: server response headers exceeded … bytes; aborted`; HTTP/2: header-list limit exceeded) | category 2 |
| attempt context deadline at any stage (dial, write, headers, body) | category 2; `Is(DeadlineExceeded)` |
| interrupt while in flight | category 2; `Is(ErrInterrupted)` |
| headers received, body read to EOF or to L (including a Read that reaches exactly L **and** returns a non-EOF error in the same call) | 2xx → delivered; otherwise category 1 with the exact code |
| headers received, body read fails before EOF or L (`total < L` when the non-EOF error is returned, including an error returned with `n > 0`) | category 2 |
| 3xx (any code, including 300/304/305/306), with a valid, **malformed**, relative, or absent `Location` | category 1 with the exact code. No follow-up request, and `Location` is never parsed. |
| _(revision 3)_ The transport refuses to resend a one-shot body: `http2: Transport: cannot retry err [… REFUSED_STREAM / PROTOCOL_ERROR / GOAWAY …] after Request.Body was written`, or `net/http: cannot rewind body after connection loss`. Also stream errors (`REFUSED_STREAM`, `PROTOCOL_ERROR`) and an HTTP/1 reused connection that failed before writing. | category 2. These texts carry stream IDs and error codes only, never the URL. Whether the receiver processed the request is not promised (D3, D4). `REFUSED_STREAM` means it did not, but the cause's concrete type differs between Go versions and is not asserted. _OQ-7 decision (2026-11-28):_ HTTP/2 stream-limit refusals are accepted as category 2, with no retry and delivery reported as unconfirmed. Generic category 2 is not "safe to resubmit", because it can follow processing. |

**Transport lifecycle.**

- After the last worker exits, `c.conns.shutdown(transport)` runs (revision 3; "Connection registry" below).
  - After setting the registry to closing (closing-first, SD21), it calls `CloseIdleConnections()`. That closes pooled connections and sets the transport's `closeIdle` flag (verified in Go 1.26.11 `transport.go`), so a connection that becomes idle later is closed too.
  - `CloseIdleConnections()` also cancels dials in progress that no request is waiting for (1.26.11 and 1.27.4).
- _Revision 3 (F1):_ `CloseIdleConnections` alone is not enough on HTTP/2. A connection whose stream was just cancelled stays open until `IdleConnTimeout` (ticket 02, F1). The registry closes it, and every other remaining connection, before `Close` returns.
- Go 1.27's asynchronous post-close body drain (≤ 256 KiB, ≤ 50 ms; verified in S2) no longer outlives `Close`, because the registry closes a draining connection directly. LIB-T1's bounded wait is therefore **0** in its tests (§6). The criterion text, which still allows a bounded wait, is unchanged.

**Connection registry** (revision 3; owner decisions F1 and OQ-8; AD5 H2/H3/H7 as amended 2026-11-28; ADR-0005 amendment 2; ADR-0006; `registry.go`)

**Purpose.**
1. When `Close` returns, no connection opened through the transport's `DialContext` is still open (F1, LIB-T1). This holds on HTTP/1, TLS, HTTP/2 and every proxy path, with no post-`Close` cleanup window.
2. At every instant, **open sockets + in-flight dials ≤ C**, by construction (OQ-8, LIB-N4).

Neither adds a goroutine (AD1).

**Why both are needed:**
- `CloseIdleConnections` alone leaves an HTTP/2 connection with a just-cancelled stream open until `IdleConnTimeout` (ticket 02, F1).
- `MaxConnsPerHost = C` alone is not a strict socket bound. Go frees a connection's per-host slot **before** its socket closes: just before `conn.Close()` on HTTP/1, and on retirement on HTTP/2, where the HTTP/2 connection closes its socket itself, later. Measured: up to 2C open sockets without the slot semaphore (ticket 02, F4). That is an observation, not a bound.

**Types and signatures:**

```go
type dialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

type connRegistry struct {
    mu            sync.Mutex
    closing       bool                      // one-way: false (open) → true (closing); never reset
    closingCh     chan struct{}             // closed together with closing = true; wakes slot waiters
    slots         chan struct{}             // capacity exactly C: one token per reservation or tracked conn
    conns         map[*trackedConn]struct{} // tracked live connections
    dials         map[*pendingDial]struct{} // in-flight underlying base dials (each holds a token), for cancellation
    drained       chan struct{}             // closed once, under mu, when closing && activeDialCalls, conns, dials, tokens == 0
    drainedClosed bool

    activeDialCalls int             // DialContext invocations accepted while open and not yet returned
    onDialStage     func(dialStage) // in-package test hook, nil in production (stageAccepted, stageReturning)
}

type pendingDial struct{ cancel context.CancelFunc } // registry-owned cancel for one in-flight dial

type trackedConn struct {
    net.Conn                // the connection returned by the base dialer
    reg  *connRegistry
    once sync.Once
    err  error              // result of the single underlying Close
}

type attemptCtxKey struct{} // the request context carries the attempt context under this key (SD20)

var errConnRegistryClosed = fmt.Errorf("notifier: transport shut down: %w", net.ErrClosed) // SD18

func newConnRegistry(c int) *connRegistry                   // in New, after validation (AC5)
func (r *connRegistry) dialContext(base dialFunc) dialFunc  // installed as Transport.DialContext
func (c *trackedConn) Close() error
func (r *connRegistry) shutdown(t *http.Transport)          // last worker's exit path (§4.5)
func (r *connRegistry) stats() (conns, dials, tokens int)   // under mu; tests only (RegistryStats)
```

**Attempt context (SD20).**
- §4.6 step 1 builds the request context as `context.WithValue(attemptCtx, attemptCtxKey{}, attemptCtx)`.
- net/http derives its dial context with `context.WithoutCancel(req.Context())` (1.26.11 and 1.27.4), so the dial context never ends with the attempt, but it keeps values.
- The slot wait therefore looks up the attempt context by value and selects on its `Done()`. This is internal; the public API is unchanged.

**The wrapped dial**, `dialContext(base)(ctx, network, addr)`:

1. **Refuse or accept.** `mu.Lock()`.
   - If `closing`: `mu.Unlock()` and return `nil, errConnRegistryClosed` without calling `base`. A refused call is **never counted**.
   - Otherwise `activeDialCalls++`, atomically with the closing check, then `mu.Unlock()`.
   - From here on, **every return path decrements `activeDialCalls` exactly once**, under `mu`, and then calls `checkDrained()`. It is implemented as one deferred call.
   - This closes the window in which an invocation that passed the closing check, but had not yet reserved a slot, was invisible to `shutdown` (correction 2026-11-28).
2. **Acquire a slot.**
   - Fast path: a non-blocking send on `slots`.
   - Otherwise wait in `select` on:
     - `slots <- struct{}{}`;
     - `ctx.Done()` (net/http cancelled the dial);
     - the attempt context's `Done()` (its deadline or an interrupt);
     - `closingCh`.
   - Any case except the slot returns at once with that context's error, or with `errConnRegistryClosed`, **without dialing and without holding a token**.
   - No lock is held while waiting.
3. **Re-check closing.** `mu.Lock()`. If `closing` (a token was won just as shutdown began): receive one token back from `slots`, check `drained`, `mu.Unlock()`, and return `nil, errConnRegistryClosed`.
4. **Reserve.** `dctx, cancel := context.WithCancel(ctx)`. Insert `pd := &pendingDial{cancel}` into `dials`. `mu.Unlock()`.
   - `ctx` is net/http's standard-library context, so this adds no goroutine.
   - The token is now this dial's **reservation**.
5. `c, err := base(dctx, network, addr)`, **outside `mu`**.
6. `mu.Lock()`. `late := closing`. Remove `pd` from `dials`.
   - **Success, not late:** insert `tc := &trackedConn{Conn: c, reg: r}` into `conns`. The reservation **transfers** to `tc`; the token is not released. `mu.Unlock()`, `cancel()`, then return `tc, nil`.
     - Leaving `dials` and entering `conns` happen in one critical section.
     - A connected `net.Conn` is unaffected by its dial context ending.
   - **Failure, or late:**
     1. `mu.Unlock()`.
     2. If `err == nil` (late), call `c.Close()` **outside `mu`**. The connection never reaches the transport.
     3. `cancel()`.
     4. `mu.Lock()`: release the token (receive from `slots`) and check `drained`. `mu.Unlock()`.
     5. Return `errConnRegistryClosed` if late; otherwise return the base error unchanged, so dial-error classification is unchanged.

**`trackedConn.Close()`:** `c.once.Do(func() { c.err = c.Conn.Close(); c.reg.mu.Lock(); delete(c.reg.conns, c); <-c.reg.slots; c.reg.checkDrained(); c.reg.mu.Unlock() })`, then return `c.err`.
- **The slot is released only after the underlying `Close` has returned** (SD16). Concurrent callers wait inside `once.Do`, so when any `Close` returns, the socket is closed and its token is back.
- **Idempotent:** the underlying `Close` runs once, and the token is released once. Every caller gets the same error.
- **Lock order:** `once`, then `reg.mu`. Nothing waits on `once` or calls `Close` while holding `reg.mu`.
- **Methods and optional interfaces:** they belong to the embedded connection. The wrapper hides `io.ReaderFrom` and `CloseWrite`, which has no functional effect (ADR-0005 amendment 2).

**`shutdown(t)`**, **closing-first** (SD21). It runs on the last worker's exit path (§4.5), after every worker and handler has completed and after `cancelLifetime`:

1. **Begin closing.** `mu.Lock()`. Set `closing = true` (one-way) and `close(closingCh)`. Collect every `pd.cancel` from `dials`. `mu.Unlock()`.
2. **Waiting and new dials are refused:**
   - every slot waiter wakes on `closingCh` and returns `errConnRegistryClosed` without dialing;
   - a waiter that wins a token at the same moment gives it back at dial step 3;
   - a new dial is refused at dial step 1.
3. **`t.CloseIdleConnections()`, outside `mu`.** net/http closes idle pooled connections gracefully, with TLS `close_notify`, through `trackedConn.Close`, which deregisters them and frees their slots.
   - Because `closing` is already set, a freed slot can't start a new dial. That is why closing comes first.
   - It also sets HTTP/1's sticky `closeIdle`, and cancels the transport's own unwanted dials.
4. **Cancel in-flight dials:** call each collected `cancel` outside `mu`. Each such dial settles itself: a late success closes its socket, then releases its token.
5. **Close every remaining tracked connection, outside `mu`.** Loop:
   1. `mu.Lock()`, snapshot the keys of `conns`, `mu.Unlock()`;
   2. if the snapshot is empty, stop;
   3. otherwise call `tc.Close()` on each.

   Active connections close **abortively**: a raw socket close, with no TLS `close_notify`.
6. **Wait until accepted `DialContext` invocations, tracked connections, in-flight dials and tokens are all zero.** `mu.Lock()`, `checkDrained()`, `mu.Unlock()`, then `<-drained`.
   - Bounded: the production `net.Dialer` returns promptly once its context is cancelled, and TLS and proxy handshakes run on tracked connections, which step 5 closes.
   - A test hook that ignores its context delays this step until it returns.
7. **Only then return.** §4.5 then closes `done`.

`checkDrained()`, called with `mu` held: if `closing && !drainedClosed && activeDialCalls == 0 && len(conns) == 0 && len(dials) == 0 && len(slots) == 0`, then `close(drained)` and set `drainedClosed = true`. It is called wherever one of those counts can reach zero: a token release, a connection's removal, an invocation's return, and shutdown step 6.

**Why the bound is strict (OQ-8):**
- **Tokens:** a buffered channel of capacity C never holds more than C tokens.
- **Every socket comes from `DialContext`.** The transport has no `DialTLSContext`, and HTTP forward, `CONNECT` and SOCKS5 proxies all dial through `DialContext`.
- **One token per socket:**
  - an underlying dial starts only while its caller holds a token;
  - a socket exists from that dial's return until its underlying `Close` returns;
  - its token is released only after that `Close` returns, or after a failed dial that produced no socket.
- Hence **open sockets + in-flight dials ≤ tokens ≤ C** at every instant, whatever net/http's per-host accounting does.

**Liveness and deadlines.**
- A slot wait ends when one of these happens:
  - a token is released by an underlying `Close`;
  - the attempt context ends, which is ≤ T after the attempt started;
  - net/http cancels the dial;
  - shutdown begins.
- So **no request waits past its own attempt deadline**, and no slot wait outlives shutdown.
- `mu` is never held across a wait, a dial, a `cancel` or a `Close`, so no lock cycle is possible.

**Transport trade-off: slot retention by retiring HTTP/2 connections** (measured 2026-11-28, ticket 02, F7; `IdleConnTimeout` and T unchanged):
- **What it is:** a connection that net/http has stopped using for new requests keeps its slot until its socket actually closes.
- **Retention by retirement mode, measured on both versions:**
  - **`GOAWAY` while the connection is idle:**
    - Go 1.26.11 keeps the socket until `IdleConnTimeout`, 30 s after the connection's last activity. The slot is held for **30 s**.
    - Go 1.27.4 closes it immediately.
  - **`GOAWAY` with an active stream:** the socket closes when that stream ends, at the latest at that attempt's deadline. Measured: 5 s.
  - **Stream-limit rejection** and **cancellation of the final active stream:** the connection isn't retired at all. net/http keeps reusing it.
- **Effect.** While k of the C slots are held by retiring connections, only C − k new connections can be opened.
  - Measured, Go 1.26.11, C = 1, idle-`GOAWAY`: **11 consecutive requests** that needed a new connection (at 1.5 s, then one every 2 s from 7 s to 25 s) each waited until their own 5 s deadline and failed as category 2. They were never sent, so the receiver didn't process them. The first request to find the slot free (at 27 s) waited 3 s and succeeded once the old socket closed at 30 s.
  - At C = 2 and C = 4, the same scenario caused no failures.
  - `IdleConnTimeout` does close retired connections.
  - No request exceeded its attempt deadline, and no slot was released before its underlying `Close` returned (480 runs).
- **Accepted** as part of the strict-C decision. Mitigation is the OQ-7 guidance on C, and choosing C > 1 where a receiver drains with idle `GOAWAY` on Go 1.26.

**Linearisation points:**

| Event | Point |
| --- | --- |
| A `DialContext` invocation is accepted | `activeDialCalls++` under `mu`, in the critical section that read `closing == false` (dial step 1) |
| An accepted invocation has returned | `activeDialCalls--` under `mu`, its last action |
| A dial is refused | `closing` read as true under `mu` (dial step 1 or step 3), or `closingCh` selected (step 2) |
| A slot is reserved | the token send at dial step 2, confirmed at step 3 under `mu` |
| Closing begins | `closing = true` under `mu` (shutdown step 1) |
| A dial is late | `late := closing` under `mu` (dial step 6) |
| A connection becomes tracked / its reservation transfers | insertion into `conns`, in the same critical section that removes its `pendingDial` |
| A connection stops being tracked; its slot is freed | removal and token release under `mu`, after its underlying `Close` returned |
| Registry drained | `close(drained)` under `mu`, before `close(done)` |

**Invariants:**
- **R1** Every connection the transport receives is tracked from the moment it is returned until its underlying `Close` has returned.
- **R2** After closing begins, no underlying dial starts and no connection is registered. A dial already in flight has its connection closed before it releases its token.
- **R3** `drained` is closed exactly once, under `mu`, when closing has begun and no accepted invocation, connection, dial or token remains.
- **R4** `mu` is never held across a dial, a `Close`, a `cancel` call, or a wait.
- **R5** The registry starts no goroutine and uses no timer.
- **R6** When `shutdown` returns, there are no tracked connections, no in-flight dials and no tokens, every connection the registry ever tracked has had its underlying `Close` return, and **every `DialContext` invocation accepted while the registry was open has returned** (`activeDialCalls == 0`). That includes invocations paused before slot acquisition and slot waiters.
- **R7** **Open sockets + in-flight dials ≤ C** at every instant, and a token is never released before its socket's underlying `Close` has returned.

**Error behaviour (SD18).**
- `errConnRegistryClosed` reaches only net/http's dialing code, and only once closing has begun.
- A slot wait that ends on the attempt context or the dial context returns that context's error. net/http then fails the attempt as category 2, and the cause chain matches `context.DeadlineExceeded` or `ErrInterrupted` as usual (§4.6 `newTransportError`).

**Resources** (AD6 §7, ADR-0006):
- At most C entries at any instant (R7), each estimated at ≤ 256 B: `BenchmarkRegistry_DialClose` reports B/op.
- The slot channel has capacity C, with zero-size elements.
- `shutdown` allocates one snapshot slice, once.

**Proxy paths** (`ProxyFromEnvironment`, AD5 H3). Each path dials the **proxy** through the wrapped `DialContext`, and that socket holds the slot:
- **HTTP forward proxy** (`http` target): absolute-form requests on the tracked connection.
- **HTTP `CONNECT`** (`https` target): the `CONNECT` exchange, then TLS, on the tracked connection.
- **SOCKS5** (`socks5://` / `socks5h://`): the SOCKS handshake (`DialWithConn`) on the tracked connection.

Feasibility of all three in a standard-library-only `synctest` harness, with the cap, was checked on 2026-11-28 (peak proxy sockets ≤ C). Product tests are in §5.11.

**State and sequence:**

```mermaid
stateDiagram-v2
    [*] --> open: newConnRegistry(C) (in New, after validation)
    open --> closing: shutdown step 1 [under mu; close(closingCh)]
    closing --> [*]: waiters refused, CloseIdleConnections, dials cancelled and settled, conns closed, drained → close(done)
```

```mermaid
sequenceDiagram
    autonumber
    participant Wk as last worker (shutdown)
    participant T as http.Transport
    participant R as registry (mu, slots[C])
    participant W as dial waiting for a slot
    participant D as dial in progress (holds a token)
    participant B as base dialer
    W->>R: no free slot → select{slot, dialCtx, attemptCtx, closingCh}
    D->>B: base(dctx, …) (outside mu)
    Wk->>R: Lock, closing=true, close(closingCh), collect cancels, Unlock
    R-->>W: closingCh fires → errConnRegistryClosed (no dial, no token)
    Wk->>T: CloseIdleConnections (outside mu; idle conns close gracefully, free slots; no dial can use them)
    Wk->>D: cancel(dctx) (outside mu)
    alt base honours cancellation
        B-->>D: error
    else base returns a conn anyway
        B-->>D: conn
        D->>D: conn.Close() (outside mu; never registered)
    end
    D->>R: Lock, remove pd, release token, checkDrained, Unlock
    Wk->>R: Lock, snapshot conns, Unlock
    Wk->>Wk: Close each tracked conn (outside mu; abortive if active; token released after Close)
    Wk->>R: Lock, checkDrained, Unlock; <-drained (conns = dials = tokens = 0)
    Wk->>Wk: close(done) → every Close caller returns
```

**D3 transport-retry note** (revision 3, 2026-11-28; replaces the revision-2 note, which is kept below as history):
- **HTTP/1** (`shouldRetryRequest`, `isReplayable`, `rewindBody`; identical in 1.26.11 and 1.27.4). With `GetBody == nil` and a non-nil body:
  - `nothingWrittenError` is **not** retried. That retry needs `outgoingLength() == 0 || GetBody != nil`, and a non-nil body with `ContentLength == 0` has outgoing length −1.
  - `errServerClosedIdle` and `transportReadFromServerError` need `isReplayable()`, which is false.
  - Every retry passes through `rewindBody`, which fails with `errCannotRewind` once any body byte has been read.
  - The only HTTP/1-level retry left is `http2isNoCachedConnError` (the HTTP/2 pool had no usable connection, so the request wasn't sent), and only while the body is unread.
- **HTTP/2** (`http2shouldRetryRequest` in 1.26.11 `h2_bundle.go`; `shouldRetryRequest` in 1.27.4 `net/http/internal/http2`).
  - Retryable errors: `errClientConnUnusable`, `errClientConnGotGoAway`, `REFUSED_STREAM`, and, on 1.26 only, `PROTOCOL_ERROR` from the peer.
  - With `GetBody == nil` and a non-nil body, **only `errClientConnUnusable` is retried**: the connection was unusable before the stream was created, so the body is untouched.
  - Every other case returns "cannot retry … after Request.Body was written".
- **Result:** the receiver sees at most one request per admitted message from the library and its transport. Every case the transport no longer retries ends as category 2. This is **not** exactly-once delivery (D3 clarification, 2026-11-28).
- _History (revision 2 text):_ "a POST is resent only on a *reused* connection that failed with `nothingWrittenError`. That holds on 1.26.11. It still has to be re-checked on 1.27 (spike S3)." That is true for HTTP/1 with a replayable body. It missed HTTP/2 (ticket 02, S3/F2).

### 4.7 Shared shutdown state machine and Close semantics (objective 7)

```mermaid
stateDiagram-v2
    [*] --> open: New
    open --> draining: first Close(ctx≠nil) [under mu; close(handoffsDone) if inProgress==0]
    draining --> interrupting: a participant's ctx done [under mu, cancelLifetime(ErrInterrupted)]
    draining --> finished: last worker exits [result = nil]
    interrupting --> finished: last worker exits [result = interrupted(trigger)]
    finished --> [*]: registry shutdown (CloseIdleConnections, close every tracked conn), close(done)
```

The machine is one-way. `finished` is absorbing. An interrupt in `open` cannot happen, because every `Close` caller has already moved the state to `draining`. In `interrupting` or `finished`, an interrupt is a no-op.

**Independent sub-protocol: closing the work channel.** It runs alongside the state machine; `draining` and `interrupting` both allow it:

```
handoffs pending ──(last in-progress Notify finishes, or none at boundary)──▶ handoffsDone closed ──(first Close)──▶ work closed ──▶ workers drain and exit
```

The state can reach `interrupting` while handoffs are still pending. `work` is closed only after `handoffsDone`, so a send on a closed channel stays impossible by construction.

**`Close(ctx)` sequence:**

1. If `ctx == nil`, return `errNilContext`. No state change, no lock needed (AD4 P6). If `c.handler == nil` (zero `Client`), return an ordinary error.
2. `mu.Lock()`. `first := state == open`. If `first`: set `state = draining`; then, if `inProgress == 0`, `close(handoffsDone)` and set `handoffsClosed = true`. `mu.Unlock()`.
3. If `first`, this caller closes `work`, observing its context the whole time:
   1. If `ctx.Err() == nil`: `select { case <-handoffsDone: case <-ctx.Done(): }`.
   2. If `ctx.Err() != nil`: `c.interrupt(ctx.Err())`. This happens **before** the handoffs finish if the context ended first, so workers stop starting attempts on queued messages at once.
   3. `<-handoffsDone` (bounded; §4.4).
   4. `close(work)`. Exactly once, only by the first caller, only after every admitted message is in the channel.
4. If `ctx.Err() != nil`: `c.interrupt(ctx.Err())`. This deterministic priority check means an already-expired context never loses a random `select` race against `done`. It is a no-op if the state is already `interrupting` or `finished`.
5. `select`:
   - `<-done`: return `result`.
   - `<-ctx.Done()`: `c.interrupt(ctx.Err())`, then `<-done`, then return `result`.
6. `interrupt(trigger)`: under `mu`, if `state == draining`, set `state = interrupting`, set `c.trigger = trigger`, and call `cancelLifetime(ErrInterrupted)`. Otherwise do nothing.

**How the Close/handoff race is resolved** (technical review item 7): the previous revision called `handoffs.Wait()` before it looked at its context. If a `Notify` was mid-handoff when the first caller's context expired, the interrupt was delayed until that handoff finished. Meanwhile, workers in `draining` could start attempts on queued messages after the expiry. Now the first caller selects on `handoffsDone` and `ctx.Done()` together (step 3.1) and interrupts as soon as either its context is observed ended (step 3.2) or a later step sees it ended (steps 4 and 5). Only the **channel close** still waits for the handoffs (step 3.3). No goroutine is added. The wait happens in the caller's own goroutine, as before.

**Properties:**

- **Escalation (LIB-L6):** a second `Close` whose context is already cancelled interrupts at step 4. A first caller whose context is already cancelled interrupts at step 3.2.
- **Order independence (LIB-L7):** each caller observes its own context in steps 3–5, so the earliest deadline interrupts, even while handoffs are pending.
- **No handler after return (LIB-L8, for `Close` calls with a non-nil context; OQ-5):** `done` closes only after every worker has exited, and workers exit only after their last handler returns. `Close(nil)` returns at step 1 without joining the shutdown.
- **Same result for all (LIB-L9):** a late call skips step 3 and returns the stored result. In `finished`, the `interrupt` calls in steps 4 and 5 are no-ops, so the result is the same.
- **No extra goroutines:** all waiting happens in the caller's own goroutine.
- **Handler blocking:** `Close` may return after its own deadline if a handler blocks (D7 caveat).

**Sequence: shared, escalated Close.**

```mermaid
sequenceDiagram
    autonumber
    participant A as Close(ctxA: long deadline)
    participant B as Close(ctxB: already cancelled)
    participant M as mu
    participant Wk as Workers (C)
    A->>M: Lock, open→draining, inProgress==0 → close(handoffsDone), Unlock
    A->>A: select { handoffsDone, ctxA.Done } → handoffsDone; close(work)
    A->>A: select { done, ctxA.Done }
    B->>M: Lock, state=draining (not first), Unlock
    B->>B: select → ctxB.Done ready
    B->>M: interrupt: draining→interrupting, trigger=Canceled, cancelLifetime(ErrInterrupted)
    Wk->>Wk: in-flight → category 2; queued → not attempted; handlers run
    Wk->>M: last worker: result=interrupted(Canceled), finished
    Wk->>Wk: registry shutdown (CloseIdleConnections, settle dials, close tracked conns), close(done)
    A-->>A: return result (Is ErrInterrupted, Is Canceled)
    B-->>B: return same result
```

**Sequence: the first Close's context expires while a Notify is mid-handoff** (the corrected race; verified by `TestClose_InterruptsDuringPendingHandoff`).

```mermaid
sequenceDiagram
    autonumber
    participant N as Notify (reserved, not yet sent)
    participant M as mu
    participant A as first Close(ctx deadline d)
    participant Wk as Worker (busy on an in-flight message)
    N->>M: reserve: unfinished++, inProgress=1, Unlock
    A->>M: Lock, open→draining, inProgress=1 → handoffsDone stays open, Unlock
    A->>A: select { handoffsDone | ctx.Done }
    Note over A: t = d: ctx.Done fires first
    A->>M: interrupt: draining→interrupting, cancelLifetime(ErrInterrupted)
    Wk->>Wk: in-flight attempt cancelled → category 2 (Is ErrInterrupted)
    Wk->>M: next queued message: state=interrupting → not attempted (no request)
    A->>A: <-handoffsDone (bounded)
    N->>N: copy, send to work
    N->>M: Lock, inProgress=0, state≠open → close(handoffsDone), Unlock
    A->>A: close(work)
    Wk->>Wk: N's message → not attempted
    Wk->>Wk: last worker: result=interrupted(DeadlineExceeded), close(done)
    A-->>A: return result
```

### 4.8 Library test seams

These are the highest seams below the public API. All are unexported. Their zero value is production behaviour. External importers cannot reach them.

```go
type hooks struct {
    dialContext     func(ctx context.Context, network, addr string) (net.Conn, error) // AD5 H2
    tlsClientConfig *tls.Config     // test roots for in-memory HTTPS/HTTP2; cloned before use
    onOutcome       func(outcome)   // exactly once per terminal outcome: delivered, cat1, cat2, notAttempted
}
func newClient(cfg Config, h hooks) (*Client, error) // New calls newClient(cfg, hooks{})
```

All three seams were **approved** (OQ-6, 2026-11-27). Rules:

- **Unexported and inert in production.** `New` always passes `hooks{}`. Only `export_test.go`, which is compiled solely into this package's test binary, can supply non-zero hooks. A nil `dialContext` means the production dialer, a nil `tlsClientConfig` means no TLS override, and a nil `onOutcome` means it is never called.
- **`tlsClientConfig`** is passed through `(*tls.Config).Clone()` before it is assigned to `Transport.TLSClientConfig`. The transport may populate `NextProtos` on its own copy, and the test's value is never shared with or mutated by the transport.
- **`onOutcome`** is called exactly once per terminal outcome, outside `mu`, after the handler returns and before the worker takes another message or exits (§4.5 step 5). The sum over all calls equals the number of admitted messages once `Close` has returned.

`export_test.go` exposes:

- `NewWithHooks`
- an `Outcome` enum
- `Drain` (alias of `drain`) and `Classify` (alias of `classify`)
- `ResponseDrainLimit`, `MaxResponseHeaderBytes`, `DrainScratchSize`
- `(*Client).AttemptForTest(msg, scratch []byte) error`: calls the unexported `attempt` (§4.6) directly with a test-owned scratch buffer, so a test can inspect the buffer after the attempt. It is not a production hook: it is the same function a worker calls, with no change in behaviour.
- `(*Client).Unfinished()` (reads under `mu`, for invariant assertions)
- _(Revision 3.)_ `NewAttemptRequestForTest(ctx, targetURL, msg)`: an alias of `newAttemptRequest` (§4.6 step 2), so the one-shot body can be inspected (`GetBody`, `ContentLength`, behaviour after consumption).
- _(Revision 3.)_ `(*Client).RegistryStats() (conns, dials, tokens int)`: reads the connection registry under its mutex (tracked connections, in-flight dials, held slot tokens), for the "registry empty when `Close` returns" assertions (§5.11). It is a read-only probe like `Unfinished()`, not a production hook.
- The registry's own unit tests (`TestRegistry_*`, `TestTrackedConn_*`) are in-package (`package notifier`) tests. They use the unexported types directly with a scripted base dialer and need no export.
- `(*Client).ReserveForTest(size int) error` and `(*Client).HandoffForTest(msg []byte)`: the two halves of `Notify` (§4.4). With them, a test can hold an admitted Notify **between** reservation and handoff while `Close` runs, which is how the Close/handoff race is tested deterministically. They are not production hooks: they call the same unexported functions that `Notify` calls, in the same order.

Why `onOutcome` is needed: *delivered* is silent in the public API (D2), and the receiver's request count does not equal "delivered" when an interrupt races a response. LIB-L4 and LIB-C2 need an exact count that doesn't depend on the receiver.

### 4.9 Executable entry points: `main` and `run`

**`main.go`:**

```go
func main() {
    installSIGPIPESink() // signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE); never read, never stopped
    os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
```

**`run(args []string, stdin io.Reader, stdout, stderr io.Writer) int`:**

1. `opts, err := cli.Parse(args)`.
   - `errors.Is(err, cli.ErrHelp)`: `cli.WriteUsage(stdout)`, return 0. Nothing goes to stderr.
   - Any other error: write `notify: <err>\n` and the usage to stderr, return 2. Nothing goes to stdout.
2. `rep := report.New(stderr)`. Constructed only; no goroutine yet.
3. `cfg := opts.Library; cfg.ErrorHandler = rep.Handle`.
4. `client, err := notifier.New(cfg)`. On error: write `notify: <err>\n` and the usage to stderr, return 2. The library's text never contains the URL.
5. `maxLine := effectiveSize(cfg.MaxMessageSize)`: the value, or `notifier.DefaultMaxMessageSize` when it is 0.
6. `sig := make(chan os.Signal, 2); signal.Notify(sig, os.Interrupt, syscall.SIGTERM)`. Never stopped (AD9 §1).
7. `rep.Start()`.
8. `subprocessHooks.runPhase()` if set (test only, see below).
9. `res := app.Run(app.Deps{Notifier: client, Diagnostics: rep, Input: stdin, Signals: sig, Interval: opts.Interval, Grace: opts.Grace, MaxLine: maxLine, OnCommit: subprocessHooks.onCommit})`.
10. `rep.Finalize(res.Snapshot)`. This waits for the writer to finish (DR5 steps 3–7).
11. Return `res.ExitCode`.

**Pre-run vs. run phase.** Before step 6, Go's default signal action applies (AD9 §1). From step 6 on, all cleanup completes inside `run`. `main`'s `os.Exit` discards the reader goroutine if it is blocked in an OS `Read` (D28).

**Subprocess hooks** (seam approved, OQ-6). `run.go` declares:

```go
var subprocessHooks struct{ runPhase func(); onCommit func(totalCommitted int) }
```

**Isolation rules:**

- Both are nil in production. `run` checks for nil before each call, so a nil hook has no effect.
- The variable is unexported in `package main`, so only `_test.go` files of `cmd/notify` can assign it. Those files are never compiled into the production binary.
- Assignment happens **only** in `TestMain`, and only inside the child branch selected by `NOTIFY_SUBPROCESS=1`. The child branch then calls `run` and `os.Exit`, and never calls `m.Run`. The parent test process never assigns the hooks, so in-process tests cannot be affected.
- The hooks write only to fd 3. The child receives it via `exec.Cmd.ExtraFiles`. If fd 3 is not a valid descriptor, the child exits with a harness error before calling `run`.
- The child writes `READY\n` and `COMMITTED <n>\n` to an inherited pipe on fd 3.
- This is the only deterministic way to synchronise a real-signal test with run-phase entry (otherwise a signal sent too early hits Go's default action) and with commits (EXE-S6 requires exactly `k` committed lines).

### 4.10 Executable: `cli`

```go
type Options struct {
    Library  notifier.Config // URL, RequestTimeout, MaxConcurrency, QueueCapacity, MaxMessageSize as given; ContentType = "text/plain; charset=utf-8"
    Interval time.Duration
    Grace    time.Duration
}
var ErrHelp error                      // wraps flag.ErrHelp
type UsageError struct{ msg string }   // Error() returns msg; never contains the --url value
func Parse(args []string) (Options, error)
func WriteUsage(w io.Writer)           // static text; write errors ignored
```

**Flags** (Go `flag` package: `-name` and `--name` are equivalent):

| Flag | Type | Default | Validation in `cli` |
| --- | --- | --- | --- |
| `--url` | string | (required) | must be present. Syntax is validated by `notifier.New` (single source of truth, D23 C5). |
| `-i`, `--interval` | duration | `5s` | must be > 0 (D23 C3) |
| `--grace-period` | duration | `8s` | must be ≥ 0 (D23 C4) |
| `--timeout` | duration | `0` (library default 5s) | none; passed through |
| `--concurrency` | int | `0` (16) | none; passed through |
| `--queue-capacity` | int | `0` (1024) | none; passed through |
| `--max-message-size` | int (bytes) | `0` (65536) | none; passed through |
| `-h`, `--help` | — | — | prints usage to stdout |

**Parse rules:**

- `flag.NewFlagSet("notify", flag.ContinueOnError)` with output sent to `io.Discard`, so `cli` controls all text.
- `flag.ErrHelp` → `ErrHelp`.
- A flag syntax or type error → `UsageError` carrying the `flag` package's message. That message only echoes the offending non-URL flag's value; string flags such as `--url` cannot fail to parse.
- `NArg() > 0` → `UsageError("unexpected positional argument(s); input is read from stdin only")` (D23 C7).
- The order of checks is fixed: flag errors, then positional arguments, then `--url` presence, then interval, then grace period.

The usage text lists every flag, its default, and the exit codes, and states that 0 selects the library default for the four tuning flags.

### 4.11 Executable: `input`, the bounded parser and read-credit reader (objective 9)

```go
type Kind uint8
const (KindLine Kind = iota + 1; KindTooLarge; KindInvalidEncoding; KindReadError; KindEOF)

type Event struct {
    Kind          Kind
    Line          []byte // KindLine: fresh storage, ownership transfers to the receiver
    Excerpt       []byte // KindTooLarge / KindInvalidEncoding: first ≤ 64 content bytes, fresh storage
    Length        int64  // KindTooLarge: total content bytes discarded; KindInvalidEncoding: len(line)
    InvalidOffset int    // KindInvalidEncoding: offset of the first invalid byte
    Err           error  // KindReadError
    PartialLineDiscarded bool // KindReadError: an incomplete line (bytes after the last LF, including an overlong line still being discarded) was dropped (OQ-3)
}

type LineReader struct{ /* r io.Reader; buf [64<<10]byte read-ahead; head, tail int; acc []byte (cap ≤ max+1); max int; discarding bool; pendingErr error; atEOF bool */ }
func NewLineReader(r io.Reader, maxLine int) *LineReader
func (lr *LineReader) Next() Event // produces exactly one record; calls r.Read only when buffered bytes don't complete one

func Run(lr *LineReader, credits <-chan struct{}, events chan<- Event, stop <-chan struct{})
```

**`Next` algorithm** (D21 L1–L5, AC7):

- Scan the read-ahead buffer for `\n`. Copy content bytes into `acc`.
- `acc` is a reusable assembly buffer, grown lazily, whose **capacity** never exceeds S + 1 bytes: `cap(acc) ≤ S + 1` always holds, not merely `len(acc) ≤ S + 1`. S + 1 is needed because byte S + 1 may be the CR of a CRLF pair.
- **Growth strategy (SD13).** `append` is never used to grow `acc`, because append's growth policy and size-class rounding can return a capacity above the request.
  - The first allocation is `make([]byte, 0, min(4096, S+1))`.
  - When `k` more bytes must be stored and `len(acc) + k > cap(acc)` (with `len(acc) + k ≤ S + 1`), set `newCap = min(max(2·cap(acc), len(acc)+k), S+1)`, allocate `make([]byte, len(acc), newCap)`, copy the old contents, and replace `acc`.
  - Bytes are then copied into `acc[len:len+k]` through re-slicing **within** the existing capacity.
  - `make` with an explicit capacity yields exactly that capacity, so the bound holds by construction. Allocator size-class padding below that capacity is runtime overhead common to all Go allocations and is not part of `cap`.
  - `acc` is reset with `acc = acc[:0]` and keeps its capacity, still ≤ S + 1, across lines. It is never shrunk.
- If storing more bytes would push `len(acc)` past S + 1, the line is **overlong**:
  - Keep the first 64 bytes as the excerpt.
  - Enter discard mode: count but don't store bytes until `\n` or EOF.
  - Then return `KindTooLarge`. Nothing is split.
- On `\n` (not in discard mode):
  1. `line := acc`. If `line` ends with `\r`, drop exactly one byte.
  2. If `len(line) > S`, return `KindTooLarge`. This covers S + 1 bytes that don't end in CR.
  3. If `!utf8.Valid(line)`, return `KindInvalidEncoding` with the offset of the first invalid byte (found with `utf8.DecodeRune`).
  4. Otherwise return `KindLine` with `out := make([]byte, len(line)); copy(out, line)`. This is fresh storage with `cap(out) == len(out)`, so the pending-budget charge `len + 64` covers it. `bytes.Clone` is not used, because it may round the capacity up. `acc` is reset and reused.
- On EOF:
  - If `acc` is non-empty or discard mode is active, classify the final record as above, **without** CR stripping (a lone trailing CR is content, D21 L2).
  - Otherwise return `KindEOF`. EOF right after a terminator yields no extra record.
- `Read` returning `(n > 0, err)`: the n bytes are processed first. `err` is held in `pendingErr` until the buffered bytes no longer complete a record.
- A non-EOF read error, once reached (after every complete record before it has been returned): return `KindReadError` with `Err` set (OQ-3 option A, decided 2026-11-27; requirements D17 clarification T1).
  - If `acc` is non-empty or discard mode is active, the incomplete line is **discarded** and `PartialLineDiscarded = true`.
  - The discarded bytes are not a message and not any outcome: not a line, not too large, not invalid encoding, not not-submitted.
  - The read error itself is counted exactly once by the loop.
  - After `KindReadError`, `Next` is never called again (`Run` returns).
- Repeated `(0, nil)` reads are retried (the `io.Reader` contract).

**`Run` (reader goroutine body; AD7 §3):**

1. Wait for a credit or stop: `select { case <-credits: case <-stop: return }`.
2. `ev := lr.Next()`. This may block in an OS `Read`, and that is fine.
3. Hand off or stop: `select { case events <- ev: case <-stop: return }`.
4. If `ev.Kind` is `KindEOF` or `KindReadError`, return. Otherwise go to step 1.

The reader holds at most one event. It never calls `Read` without a credit, except within the one record that credit allows.

**Invariants:**

- Assembly: `cap(acc) ≤ S + 1` at all times (the terminator is consumed from the read-ahead buffer, never stored).
- Read-ahead is fixed at 64 KiB.
- Each emitted `Line` has fresh storage that the reader never touches again.
- Input order is preserved for every event kind.

### 4.12 Executable: `schedule`, the anchored ticks (objective 10)

```go
// FirstBoundaryAfter returns the smallest start + k·interval (k ≥ 1) strictly after t.
func FirstBoundaryAfter(start time.Time, interval time.Duration, t time.Time) time.Time

type Scheduler struct{ start time.Time; interval time.Duration; next time.Time; timer *time.Timer }
func NewScheduler(start time.Time, interval time.Duration) *Scheduler // next = start+I; timer armed for I
func (s *Scheduler) C() <-chan time.Time
func (s *Scheduler) Begin()                       // timer fired, tick starts: next = next + interval
func (s *Scheduler) Complete(now time.Time) bool  // tick ended
func (s *Scheduler) Stop()
```

`FirstBoundaryAfter` computes `k = (t − start) / interval + 1`, clamped to at least 1, using monotonic `time.Time` arithmetic.

**`Complete(now)`:**

- If `!now.Before(next)` (a boundary is due, **including exact equality**): set `next = FirstBoundaryAfter(start, I, now)` and return `true`. The caller runs exactly one coalesced tick immediately, then calls `Complete` again. The same rule therefore handles a coalesced tick that overruns.
- Otherwise: `timer.Reset(next.Sub(now))` and return `false`.

`Stop()` stops the timer. The origin is never reset.

```mermaid
stateDiagram-v2
    [*] --> Armed: NewScheduler (next = start+I)
    Armed --> Ticking: timer fires → Begin (next += I)
    Ticking --> Coalesced: Complete(now), now ≥ next → next = first boundary > now
    Coalesced --> Coalesced: Complete(now), now ≥ next (overrun again)
    Coalesced --> Armed: Complete(now), now < next → Reset(next−now)
    Ticking --> Armed: Complete(now), now < next → Reset(next−now)
    Armed --> [*]: Stop (stopping input or natural close)
```

Worked example for EXE-T3:

1. The timer fires at 1I. `Begin` sets next = 2I.
2. The tick ends at 4.5I. `Complete` returns true and sets next = 5I.
3. The coalesced tick ends at about 4.5I. `Complete` returns false and arms the timer for 0.5I.
4. The next tick fires at 5I.

### 4.13 Executable: `app`, the event loop, signals, shutdown (objectives 9, 11)

```go
type Notifier interface {                 // consumer-defined; *notifier.Client satisfies it
    Notify(message []byte) error
    Close(ctx context.Context) error
}
type Diagnostics interface {              // satisfied by *report.Reporter
    Offer(report.Record)                  // non-blocking
    DeliveryCounts() report.DeliveryCounts // atomic loads; final once Close has returned
}
type Deps struct {
    Notifier    Notifier
    Diagnostics Diagnostics
    Input       io.Reader
    Signals     <-chan os.Signal  // capacity 2 in production
    Interval    time.Duration
    Grace       time.Duration
    MaxLine     int               // effective S
    OnCommit    func(total int)   // optional test hook
}
type Result struct { ExitCode int; Snapshot report.Snapshot }
func Run(d Deps) Result
func ExitCode(first os.Signal, failures uint64) int // pure: SIGINT→130, SIGTERM→143, failures>0→1, else 0
```

**Loop-owned state (no other goroutine touches it; AD7 §1, AD9 §2):**

- the pending FIFO (a slice-backed deque of owned `[]byte`)
- `committed`, `reserved` (bytes against P = max(1 MiB, S + 64))
- `creditOut bool`
- `inputDone` (EOF or read error)
- `stopping` (D28)
- `firstSignal`, `escalated`
- the `Scheduler`, the grace `*time.Timer`
- `shutdownCtx`, `cancelShutdown` (`context.WithCancelCause`, created at loop start)
- `closeStarted`, `closeResult chan error` (capacity 1)
- the input counters: `admitted`, `tooLarge`, `invalidEncoding`, `notSubmitted`, `readErrors`

**Startup:**

1. `start := time.Now()`. This is the D22 start point, immediately before reading begins.
2. Create the `Scheduler`, `credits` (cap 1), `events` (unbuffered), and `stop`.
3. `go input.Run(...)`.
4. `maybeGrantCredit()`.

**`maybeGrantCredit()`:** if `!stopping && !inputDone && !creditOut && P − committed − reserved ≥ S + 64`, then `reserved = S + 64`, `credits <- struct{}{}` (never blocks: capacity 1 and at most one outstanding), and `creditOut = true`.

**Main `select`** (nil channels disable cases):

| Case | Enabled when | Handling |
| --- | --- | --- |
| `ev := <-events` | `creditOut && !stopping` | **commit point** (below) |
| `<-sched.C()` | `!stopping && !closeStarted` | `sched.Begin()`, then `runTick()`; then loop `for sched.Complete(time.Now()) { runTick() }` |
| `s := <-Signals` | always | `onSignal(s)` |
| `<-graceC` | grace timer armed | `cancelShutdown(errGraceExpired)` |
| `err := <-closeResult` | `closeStarted` | `finish(err)`, then return |

After each case: `maybeGrantCredit()`, then `maybeStartNaturalClose()`.

**Commit point (D28 / AC12).** Receiving `ev` sets `creditOut = false` and `reserved = 0`. Then:

| Event kind | Handling |
| --- | --- |
| `KindLine` | append to pending; `committed += len + 64`; call `OnCommit` |
| `KindTooLarge` | `tooLarge++`; `Offer` a too-large record |
| `KindInvalidEncoding` | `invalidEncoding++`; `Offer` an invalid-encoding record |
| `KindReadError` | `readErrors++` (exactly once per run); `Offer` a read-error record carrying `ev.PartialLineDiscarded`; `inputDone = true`. No other counter changes for discarded partial bytes. |
| `KindEOF` | `inputDone = true` |

**`runTick()`** (D16, D22, AD7 §5). `n := len(pending)` fixes the snapshot; no event can be received during the tick. For i in 0..n−1:

1. Cooperative signal check: `select { case s := <-Signals: onSignal(s) default: }`. If `stopping`, break. The remaining lines are already counted as not submitted by `onSignal`.
2. `err := Notify(pending.front())`.
3. Handle `err`:
   - nil → pop; `committed −= len + 64`; `admitted++`.
   - `ErrQueueFull` → break. The refused line stays at the front, followed by the rest. This is the last call of the tick (EXE-A2).
   - `ErrMessageTooLarge` (defensive) → pop; release; `tooLarge++`; `Offer`; continue.
   - `ErrClosed` or any other error (defensive, EXE-S5) → pop; release; `notSubmitted++`; never retried; continue.

**`maybeStartNaturalClose()`:** if `inputDone && len(pending) == 0 && !stopping && !closeStarted`, call `startClose()`. No extra tick is needed (EXE-T5).

**`startClose()`:** `closeStarted = true`; `sched.Stop()`; `go func() { closeResult <- Notifier.Close(shutdownCtx) }()`. There is exactly one `Close` per run (AD9 §3).

**`onSignal(s)`:**

- **First signal:**
  1. `firstSignal = s`.
  2. Stopping-input transition: `stopping = true`; `close(stop)`; `sched.Stop()`; `notSubmitted += len(pending)`; clear pending; `committed = reserved = 0`; `creditOut = false`.
  3. If `notSubmitted` increased, `Offer` one not-submitted record with the count.
  4. If `!closeStarted`, call `startClose()`.
  5. If `Grace == 0`, call `cancelShutdown(errGraceExpired)` now. Otherwise arm the grace timer.
- **Second signal:** `escalated = true`; `cancelShutdown(errSecondSignal)`; stop the grace timer.
- **Third and later:** ignored.

**`finish(closeErr)`** (the run-completion protocol; AD9 §2, D20 cutoff):

1. Stop the grace timer.
2. Non-blocking drain of `Signals` until empty. Each signal is processed by the rules above; once `Close` has returned, only "record the first type" has an effect.
3. **Commit:** fix `firstSignal`, the counters, `drain := completed|interrupted` (from `errors.Is(closeErr, notifier.ErrInterrupted)`), and `cause := context.Cause(shutdownCtx)` if the drain was interrupted.
4. `dc := Diagnostics.DeliveryCounts()`.
5. `failures := dc.Cat1 + dc.Cat2 + dc.NotAttempted + tooLarge + invalidEncoding + notSubmitted + readErrors`.
6. Return `Result{ExitCode(firstSignal, failures), Snapshot{…, FinalizeStart: time.Now()}}`.

The loop never waits for the reader.

**Sequence: event loop vs. reader (credits, commit, stopping input).**

```mermaid
sequenceDiagram
    autonumber
    participant L as Event loop
    participant R as Reader goroutine
    participant OS as stdin (OS)
    L->>L: reserve S+64 against P
    L->>R: credit (cap-1 chan)
    R->>OS: Read (only as needed for one record)
    OS-->>R: bytes
    R->>L: Event{Line} (unbuffered)
    Note over L: COMMIT: append, committed += len+64
    L->>L: reserve S+64, grant next credit (if budget allows)
    R->>OS: Read … (blocked, idle pipe)
    Note over L: first SIGINT processed → stopping input
    L->>L: notSubmitted += len(pending); close(stop); no more credits
    L->>L: startClose(); arm grace timer
    Note over R: still blocked in OS Read — never joined
    OS-->>R: (maybe later) bytes
    R->>R: select { events<-ev | <-stop } → stop wins → exit (event ignored, not counted)
```

**Signal escalation state (executable):**

```mermaid
stateDiagram-v2
    [*] --> Running
    Running --> NaturalDrain: EOF/read error and pending empty → Close(shutdownCtx, no deadline)
    Running --> Graceful: 1st SIGINT/SIGTERM → stopping input, Close, arm G (G=0 → Interrupted)
    NaturalDrain --> Graceful: 1st signal → arm G (same Close, same ctx)
    Graceful --> Interrupted: G expires → cancel(errGraceExpired)
    Graceful --> Interrupted: 2nd signal (any type) → cancel(errSecondSignal)
    Interrupted --> Interrupted: 3rd+ signal → ignored
    NaturalDrain --> Committed: Close returns
    Graceful --> Committed: Close returns
    Interrupted --> Committed: Close returns
    Committed --> [*]: drain queued signals, fix exit inputs, Finalize, exit
```

### 4.14 Executable: `report`, diagnostics, counters, summary (objective 12)

```go
type Kind uint8 // FailedStatus, FailedTransport, NotAttempted, TooLarge, InvalidEncoding, ReadError, NotSubmitted
type Record struct {
    Kind       Kind
    Status     int
    Length     int64      // payload or line length
    Offset     int        // invalid-encoding offset
    Count      int        // NotSubmitted
    PartialLineDiscarded bool // ReadError: an incomplete line was discarded (OQ-3)
    excerptLen uint8;  excerpt [64]byte  // raw bytes, copied; never aliases the payload
    causeLen   uint16; cause   [512]byte // raw cause text, truncated
}
func NewRecord(kind Kind, excerpt []byte, cause string) Record // copies ≤ 64 / ≤ 512 bytes
type DeliveryCounts struct{ Cat1, Cat2, NotAttempted uint64 }
type Snapshot struct {
    Admitted, TooLarge, InvalidEncoding, NotSubmitted, ReadErrors uint64
    Signal        os.Signal // nil if none
    Interrupted   bool
    Cause         string    // "", "grace period expired", "second signal"
    FinalizeStart time.Time
}
type Stats struct{ Offered, Emitted, EnqueueSuppressed, WriteSuppressed, FlushSuppressed uint64 }

type Reporter struct{ /* w io.Writer; ch chan Record (cap 2048); final chan Snapshot (cap 1); done chan struct{}; atomics; writer-owned counters */ }
func New(w io.Writer) *Reporter
func (r *Reporter) Handle(f notifier.Failure)   // the executable's ErrorHandler
func (r *Reporter) Offer(rec Record)            // non-blocking
func (r *Reporter) DeliveryCounts() DeliveryCounts
func (r *Reporter) Start()                      // starts the single writer goroutine
func (r *Reporter) Finalize(s Snapshot) Stats   // DR5 steps 3–7; returns after the summary attempt
```

**`Handle(f)`** (runs on library worker goroutines; never blocks, never writes):

1. Classify the cause:
   - `errors.Is(ErrNotAttempted)` → NotAttempted.
   - `errors.As(*HTTPStatusError)` → FailedStatus with the code.
   - Otherwise → FailedTransport. Unknown causes are treated as category 2 defensively.
2. Increment the matching atomic counter.
3. `Offer(NewRecord(kind, f.Message(), f.Cause().Error()))`. The record copies at most 64 payload bytes and 512 cause bytes, so the full payload is never retained.

**`Offer(rec)`:** `offered.Add(1)`; `select { case ch <- rec: default: enqueueSuppressed.Add(1) }`. When the channel is full, the newest record is dropped.

**Writer goroutine:**

1. For each record from `ch`:
   1. Non-blocking check of `final`. On receipt, set `deadline = s.FinalizeStart + 1s`.
   2. If a deadline is set and `!time.Now().Before(deadline)`, count the record as flush-suppressed. Otherwise render it into the reusable ≤ 1 KiB buffer and make one `w.Write`.
   3. Any error, or `n < len` (treated as `io.ErrShortWrite`), counts as write-suppressed. Otherwise count it as emitted.
2. When `ch` is closed, receive the snapshot from `final` if it hasn't been received yet (it is guaranteed to be there).
3. Write the summary in one `Write`, ignoring errors.
4. `close(done)`.

**`Finalize(s)`:**

1. `final <- s` (capacity 1, never blocks).
2. `close(ch)`. Exactly once. Safe because the handler producers stopped when `Close` returned and the loop producer stopped when `app.Run` returned (DR5).
3. `<-done`.
4. Return `Stats`.

*Clarification of DR5:* the loop's return and `run`'s call to `Finalize` happen on the **same goroutine**, in the same order as DR5 steps 2–7. The loop body is just factored into `app.Run`.

**Rendering (normative formats; every line starts with `notify: ` and ends with `\n`):**

| Kind | Format |
| --- | --- |
| FailedStatus | `delivery failed: status 503 Service Unavailable; message (len=N) "…"` |
| FailedTransport | `delivery failed: no valid response: <cause>; message (len=N) "…"` |
| NotAttempted | `not attempted (shutdown interrupted); message (len=N) "…"` |
| TooLarge | `line too large: N bytes exceeds max S; excerpt "…"` |
| InvalidEncoding | `invalid UTF-8 at byte K; excerpt "…"` |
| ReadError | `stdin read error: <cause>`, with `; incomplete final line discarded` appended when `PartialLineDiscarded` is true |
| NotSubmitted | `shutdown signal: N pending line(s) not submitted` |
| summary | `summary: delivered=N failed_status=N failed_transport=N not_attempted=N too_large=N invalid_encoding=N not_submitted=N read_errors=N details_suppressed=N shutdown=none\|SIGINT\|SIGTERM drain=completed\|interrupted[ cause="grace period expired"\|"second signal"]` |

**Escaping rules:**

- Excerpt bytes 0x20–0x7E except `"` and `\` are written literally. Every other byte becomes `\xNN`. That gives ≤ 256 characters for 64 bytes.
- A truncated excerpt is followed by `...`.
- Cause text is escaped the same way, then cut to ≤ 512 bytes at an escape boundary.
- A whole record never exceeds 1 024 bytes.
- `delivered` is `Admitted − Cat1 − Cat2 − NotAttempted`.
- `details_suppressed` is `EnqueueSuppressed + WriteSuppressed + FlushSuppressed`.

**Invariant:** `Emitted + EnqueueSuppressed + WriteSuppressed + FlushSuppressed == Offered` (EXE-R3).

**Sequence: finalisation.**

```mermaid
sequenceDiagram
    autonumber
    participant L as Event loop / run (one goroutine)
    participant Lib as notifier.Close (helper goroutine)
    participant H as Handle (worker goroutines)
    participant Wr as Writer goroutine
    H->>Wr: Offer(rec) non-blocking (until Close returns)
    Lib-->>L: closeResult (no handler runs after this, D7)
    L->>L: drain queued signals; COMMIT exit inputs (signal cutoff)
    L->>L: app.Run returns → loop producer stopped
    L->>Wr: final <- Snapshot{…, FinalizeStart}
    L->>Wr: close(ch) (exactly once)
    Wr->>Wr: drain remaining records; after FinalizeStart+F → flush-suppressed
    Wr->>Wr: write summary (last output)
    Wr-->>L: close(done)
    L->>L: return exit code → main: os.Exit
```

### 4.15 Documentation deliverables

**`doc.go`** (AD13) must state each of the following:

- the defaults and maximums, and the product cap
- `ErrInvalidConfig`
- `Notify` admission-error precedence
- the handler is concurrent, must return promptly, must not call `Close` on its own client, and runs on worker goroutines
- 2xx means HTTP-level success; categories 1 and 2; outcome may be unknown; no retries; no durability; the transport-level retry note. _(Revision 3:)_ the request body is one-shot, so the transport never resends a request after any body byte was read; only safe pre-send connection retries remain; a reused-connection failure before writing is category 2; this is not exactly-once delivery
- **dispatch, arrival, completion, and handler order are unspecified** (LIB-O1)
- handler panics terminate the process
- Basic auth via URL userinfo: the library sends it as an explicit `Authorization` header and strips userinfo from the request URL; use HTTPS
- redirects are never followed: every 3xx response is category 1 with its exact status code, whatever its `Location` header says
- response headers are limited to 64 KiB per response (larger headers are category 2)
- the D29 caveat (`net/http` may log; the global logger is never modified)
- (Q + C) × S; **at most C open sockets** to the receiver at any instant, on HTTP/1, HTTP/2 and proxies (revision 3, OQ-8); every connection is closed before `Close` returns, and active ones are closed abortively (no TLS `close_notify`)
- _(OQ-8 trade-off)_ a connection the transport has retired keeps its slot until its socket closes: up to `IdleConnTimeout` (30 s) on Go 1.26 after an idle `GOAWAY`. During that time fewer new connections can open, and affected attempts fail at their deadline as category 2
- _(Revision 3:)_ an empty message is sent with an empty body (zero payload bytes); `Content-Length: 0` is not promised (HTTP/1 may use chunked framing)
- _(OQ-7, 2026-11-28:)_
  - a receiver with a low effective HTTP/2 concurrent-stream limit may refuse requests before processing them; such refusals may surface as category 2 and are not retried; delivery is unconfirmed;
  - a category-2 error does **not** mean the message was not processed, so resubmitting may duplicate it;
  - guidance, not a guarantee: when the receiver's effective stream limit is known, configure `MaxConcurrency` no higher than it, where practical
- `Close` semantics: shared, escalation, no handler after return, may return after its deadline
- `Close(nil)`
- L = 64 KiB and the idle-connection timeout of 30 s

**`README.md`** (AD13) must cover:

- build and run instructions
- the flag table and defaults
- line semantics (D21), including the D17 clarification T1: on a stdin read error, an incomplete final line is discarded and only the read error is counted
- EOF and backpressure
- shutdown: SIGINT/SIGTERM, grace period, escalation
- **the SIGKILL limitation** (EXE-G4)
- the supervisor-window caveat (G + F is nominal)
- the exit-code table
- the summary format and stderr behaviour
- credential redaction and the HTTPS recommendation
- _(OQ-7)_ `--concurrency` guidance for HTTP/2 receivers with a known effective stream limit (no higher than that limit, where practical; guidance, not a guarantee), and that `failed_transport` counts unconfirmed deliveries that may or may not have been processed
- that ordering is unspecified for executable lines too (LIB-O1, D8.5)
- resource defaults and limitations

### 4.16 Spec-level implementation decisions (SD1–SD19)

| # | Decision | Rationale |
| --- | --- | --- |
| SD1 (revised) | In-progress reservations: an `inProgress int` under `mu` plus a close-once `handoffsDone` channel (§4.4). Worker completion: a counter under `mu`. | Closes the AD2/AD3 "WaitGroup vs Cond" item. A channel can be selected together with `ctx.Done()`, which the Close/handoff race fix needs (§4.7). The last worker decrement must fix the result under `mu`. |
| SD2 (corrected) | `protocols := new(http.Protocols); protocols.SetHTTP1(true); protocols.SetHTTP2(true); transport.Protocols = protocols` | Closes the AD5 H3 item. Uses the real `net/http` API (`Protocols` is a bit-set with setter methods, not a struct with exported fields). Explicit, and independent of dialer or TLS heuristics. |
| SD3 | `DisableCompression = true` | L bounds wire bytes; no decompression of discarded bodies. |
| SD4 (corrected) | The entire scratch is cleared after each drain: `clear(scratch)`, unconditionally, never a prefix sized by the drained count (§4.6 step 6) | Removes any reading of LIB-B8 under which residual body bytes are "kept". A prefix clear would leave bytes from an earlier attempt in the reused buffer. |
| SD5 | Interrupt cancel cause = `ErrInterrupted`; `Close` error wraps `ErrInterrupted` + the trigger's `ctx.Err()` | Satisfies AD4 P6 and AD9 §4. A per-attempt timeout never matches `ErrInterrupted`. |
| SD6 | URL syntax is validated only in `notifier.New`; `cli` checks presence | One source of truth (D23 C5); EXE-C1 is still satisfied before stdin is read. |
| SD7 | Library maximums are unexported but documented | AD6 exports only the configurable defaults. |
| SD8 | Zero `Client` → `ErrClosed` / an ordinary error | D14 spirit: no panic on misuse. |
| SD9 | Flag names: `--grace-period`, `--timeout`, `--concurrency`, `--queue-capacity`, `--max-message-size` | D23 left the names to the CLI stage. |
| SD10 | Fixed output formats (§4.14) | Testable; never includes the URL. |
| SD11 | In-process `run` tests are limited to pre-run paths (help, usage, config errors) | `run` registers SIGINT/SIGTERM permanently (AD9). Run-phase tests use subprocesses or `app.Run`. |
| SD12 | The request URL is the configured URL **without** userinfo. Credentials travel only in a precomputed `Authorization: Basic …` header. | Implements OQ-1 option A (`RoundTrip` doesn't apply userinfo) and makes AC9 structural: no request-URL-derived text can contain credentials. |
| SD13 | Line-assembly growth: explicit `make` with capacity `min(max(2·cap, need), S+1)`, never `append`-driven growth | Makes `cap(acc) ≤ S + 1` hold by construction (technical review item 9). |
| SD14 | `Notify` = unexported `reserve` + `handoff`, exposed to in-package tests via `export_test.go` | Lets the Close/handoff race be tested deterministically without a production hook. |
| SD15 _(rev. 3)_ | The registry gives every in-flight dial its own `context.WithCancel` and cancels all of them during shutdown (§4.6, step 4). | Bounds the "dials settle" wait without relying on net/http internals. `CloseIdleConnections` cancels only the dials that no request is waiting for. No goroutine is needed: the parent is a standard-library context. |
| SD16 _(rev. 3)_ | `trackedConn.Close` closes the socket first, then deregisters and releases its slot token, inside one `sync.Once`. | Makes "registry empty" imply "every tracked socket closed", and lets `shutdown` wait for a `Close` already in progress elsewhere without a second mechanism. |
| SD17 _(rev. 3)_ | Proxy paths are tested by re-executing the test binary with proxy environment variables. No proxy test seam is added. | `ProxyFromEnvironment` reads the environment once per process. The child exercises the real production `Proxy` setting (AD5 H3). |
| SD18 _(rev. 3)_ | A rejected or late dial returns the unexported `errConnRegistryClosed`, which wraps `net.ErrClosed`. | No attempt can observe it, because closing begins after every worker has exited. If one ever did, it would be classified as category 2. Wrapping `net.ErrClosed` matches how net/http treats a closed network connection. |
| SD19 _(rev. 3)_ | Request construction is the pure helper `newAttemptRequest(ctx, targetURL, msg)`, exposed to tests. | Makes the one-shot body (F2) directly unit-testable, alongside the wire-level tests. |
| SD20 _(rev. 3, OQ-8)_ | The request context carries the attempt context as an internal value (`attemptCtxKey`), and the registry's slot wait selects on its `Done()`. | net/http's dial context is `WithoutCancel(req ctx)` in 1.26.11 and 1.27.4. Without this value, a slot wait would outlive its attempt. With it, no wait passes the attempt deadline, and no goroutine is needed. |
| SD21 _(rev. 3, OQ-8)_ | Registry shutdown is **closing-first**: set closing (waking slot waiters), then `CloseIdleConnections` outside the mutex, then cancel dials, close the rest, and wait for zero. This supersedes the earlier F1 order, which called `CloseIdleConnections` first. | `CloseIdleConnections` frees slots. If closing were set later, a woken waiter could start a new dial during shutdown. |

---

## 5. Testing Decisions (objective 14)

### 5.1 What makes a good test here

- Test **external behaviour at the highest seam that can observe it**: the public API plus a receiver for the library; the process boundary or `app.Run` for the executable. Assert outcomes, counts, bytes on the wire, exit codes, and output text. Never assert private field values, except the `Unfinished()` invariant probe.
- **Deterministic first.** Timing and concurrency use `testing/synctest` (fake time, `synctest.Wait`) with in-bubble I/O (`net.Pipe`, `io.Pipe`). Real time is used only for subprocess and E2E tests, with generous tolerances and assertions that don't depend on scheduling ("about T" is checked as T ≤ elapsed < T + margin).
- **Exactness over sampling.** Counts are asserted with equality (LIB-Q2, LIB-L4, EXE-R2, EXE-R3).
- **No FIFO assumptions** (LIB-O1). Tests compare multisets, except EXE-A3, which checks the executable's own retained order.
- **Every test runs under `-race`** in CI.

### 5.2 Seams (all approved; OQ-6 decided 2026-11-27)

| Seam | Level | Status |
| --- | --- | --- |
| `notifier` public API + in-memory receiver via the `dialContext` hook | library, highest | approved (AD5 H2) |
| `tlsClientConfig` hook (test roots for in-memory HTTPS/HTTP2; cloned before use) | library | approved (OQ-6) |
| `onOutcome` hook (exact delivered count; once per outcome, outside `mu`) | library | approved (OQ-6) |
| `ReserveForTest` / `HandoffForTest` (the two halves of `Notify`) | library white-box | internal decomposition (SD14); no production hook |
| `drain` pure function | library unit | internal |
| `newAttemptRequest` (`NewAttemptRequestForTest`) | library unit | internal decomposition (SD19, rev. 3); no production hook |
| `RegistryStats()` probe; in-package registry unit tests | library white-box | read-only probe like `Unfinished()` (rev. 3); no production hook |
| Proxy child (`NOTIFIER_PROXY_CHILD`, proxy environment variables) | library process | rev. 3 (SD17); same re-exec pattern as LIB-X1; no production hook |
| Library re-exec child (LIB-X1) | library process | approved (AD12 §2) |
| `run` via subprocess (`TestMain` env marker `NOTIFY_SUBPROCESS=1`; args in `NOTIFY_ARGS` as JSON; never recursive) | executable, highest | approved (AD11 PK6) |
| `subprocessHooks` (`READY`, `COMMITTED n` on fd 3; child branch of `TestMain` only) | executable process | approved (OQ-6) |
| `LineReader.AssemblyCap()` via the `input` package's `export_test.go` | executable unit | internal (capacity assertion, SD13) |
| `app.Run(Deps)` with fake `Notifier`, fake or real `Diagnostics`, `io.Pipe` input, injected signal channel | executable unit | approved (AD9 §6, PK5) |
| `input.LineReader`, `schedule.FirstBoundaryAfter`, `report` rendering | pure units | approved (AD7 §6, AD8) |

### 5.3 Library test harness (`notifier` package tests)

- **`memnet`:**
  - `DialContext` creates a `net.Pipe` pair, hands the server end to a listener, and tracks open, peak, and total connections plus each dial address.
  - It can be scripted to refuse (return `&net.OpError{Err: syscall.ECONNREFUSED}`).
  - Receivers are either an `http.Server` serving the in-memory listener (well-behaved scenarios) or raw-connection scripts using `http.ReadRequest` (malformed status, reset mid-body, trickle, endless body, stall after headers).
  - Receivers count concurrent in-flight requests and record method, Request-URI, Host, headers, and body bytes.
- **In-memory HTTPS / HTTP/2:** the receiver wraps its `net.Pipe` end in `tls.Server` with a test certificate for `localhost` (generated per test with `crypto/x509` and `crypto/ecdsa`), advertising `h2` and `http/1.1` through `http.Server` + `TLSNextProto` defaults. The client receives a `tlsClientConfig` whose `RootCAs` holds the test CA. This setup is used for the HTTPS Basic-auth test (OQ-2 part 1) and the HTTP/2 oversized-header test (OQ-4). Its feasibility inside `synctest` is part of spike S1. If S1 shows HTTP/2 can't run in a bubble, these two tests use a real-time loopback `httptest.NewUnstartedServer` with `EnableHTTP2 = true` and `StartTLS()`, still with the cloned-roots hook.
- _(Revision 3; spike S1 verified 2026-11-27, so no real-time fallback is needed.)_ The in-memory HTTPS / HTTP/2 setup runs inside `synctest` on 1.26.11 and 1.27.4.
- **Additions for revision 3 (standard library only):**
  - **memnet failure injection and gated dials:**
    - a connection's next `Write` can be made to fail with 0 bytes written;
    - dials can be made to wait on a gate, either honouring or ignoring their context;
    - server ends can be closed on demand.
  - **Raw HTTP/2 receiver:**
    - It is `tls.Server` with ALPN `h2` over the memnet end, and implements the client preface, `SETTINGS`/ACK, `HEADERS`/`DATA`/`END_STREAM` tracking, and scripted replies: `:status 200` (HPACK static index 8, byte `0x88`), `RST_STREAM(code)`, and `GOAWAY(last-stream-ID)`.
    - It counts `HEADERS` frames per connection and dials per test.
    - Frames are hand-written with `encoding/binary`, so `golang.org/x/net` is not needed.
  - **Test proxies on memnet:**
    - an HTTP forward proxy (an `http.Server` that relays absolute-form requests);
    - an HTTP `CONNECT` proxy (an `http.Server` handler that hijacks the connection, dials the target memnet and splices the two);
    - a minimal RFC 1928 SOCKS5 server (no-auth, CONNECT command, IPv4/domain address types) that splices to the target memnet.
- **Harness rules** (ticket 02):
  1. Generate certificates **inside** the bubble, valid relative to `time.Now()`.
  2. A blocking HTTP/1 handler must consume the request body first.
  3. Call `synctest.Wait()` before asserting idle-connection closure **through the raw transport**. Since revision 3, `Close`-level assertions need no wait, because the registry closes everything synchronously.
  4. `net.Pipe` is unbuffered, so a raw receiver writes from a separate goroutine and keeps reading.
  5. A never-answering `http.Server` handler ends with `panic(http.ErrAbortHandler)` after its context ends.
- Every harness goroutine exits when the test closes the client and the receiver, as `synctest.Test` requires.
- Test URL: `http://localhost/notify`. `ProxyFromEnvironment` never proxies `localhost`, so CI proxy variables can't interfere. The proxy tests run in a child process with their own environment and the target host `receiver.test` (SD17).
- **Goroutine-profile check** (LIB-F6d): `runtime/pprof.Lookup("goroutine").WriteTo(w, 2)`. Exactly C stacks contain `(*Client).worker`, and the handler frame appears only inside those stacks.
- **Silence capture** (LIB-H4): swap `os.Stdout`/`os.Stderr` for pipes, set `log.SetOutput` to a buffer, set `slog.SetDefault` to a capturing handler, and restore all of them. Assert that `log.Flags()`, `log.Prefix()`, `log.Writer()`, and `slog.Default()` are identical before and after.
  - **Static check:** parse the non-test `.go` files with `go/parser`. Fail on imports of `log` or `log/slog`, on selectors `fmt.Print*`, `fmt.Fprint*`, `os.Stdout`, `os.Stderr`, and on the builtins `print`/`println`.
- **Child process** (LIB-X1): `TestHandlerPanic_TerminatesProcess` re-executes `os.Args[0] -test.run=^TestHandlerPanic_TerminatesProcess$` with `NOTIFIER_PANIC_CHILD=1`.
  - The child writes `NOTIFY_RETURNED` to stderr after `Notify` returns nil, then blocks.
  - The handler panics with `"notifier-panic-marker"`.
  - The parent asserts: exit status 2; stderr contains `NOTIFY_RETURNED`, `panic: notifier-panic-marker`, and a `goroutine` trace whose panicking stack includes `(*Client).worker`.

### 5.4 Executable test harness

- **`app` tests:**
  - `synctest` bubbles with `io.Pipe` stdin, a scripted fake `Notifier`, and an injected `chan os.Signal`.
  - The fake `Notifier` records each call with its fake timestamp and tick index. It can return scripted errors, sleep to simulate a slow tick, and implement `Close` (wait for a scripted drain or `ctx.Done()`, then return nil or a value matching `ErrInterrupted`).
  - `Diagnostics` is either the real `report.Reporter` writing to a buffer or a fake with scripted `DeliveryCounts`.
  - Tests close the pipe writer at the end so the reader exits.
- **`app` E2E tests** (`e2e_test.go`): the real `notifier.Client` against `httptest.Server`, real time, short intervals (10–50 ms), short timeouts (100–300 ms).
- **`report` tests:**
  - Rendering and escaping are pure tests.
  - Accounting tests use blocking, failing, short-writing, and slow `io.Writer`s.
  - Real `notifier.Failure` values come from a helper that drives a real client against `httptest` servers (500 → cat 1; closed listener → cat 2; `Close` with a cancelled context while the receiver hangs → not attempted). `Failure` can't be constructed outside the library, and no API is added for testing (AD11 PK5).
- **Subprocess tests** (`cmd/notify`):
  - Real signals via `cmd.Process.Signal`.
  - Stdin is a file or an `os.Pipe` (the writer stays open when idle).
  - stdout and stderr are captured, or deliberately closed or unread for EPIPE tests.
  - The receiver is `httptest`, with request counting.
  - The test waits for `READY` before signalling.
  - The process is killed if a test times out.

### 5.5 Synctest constraints acknowledged

- `synctest.Wait` means "durably blocked", not "exited".
- Goroutines blocked on real sockets are not durably blocked (AC10). That's why the library uses `net.Pipe` and E2E uses real time.
- The client must be **created inside the bubble**, so that transport goroutines and timers belong to it.

### 5.6 Spikes (precede dependent tickets)

| Spike | Verifies | On failure |
| --- | --- | --- |
| S1 | `net.Pipe` + `http.Transport` (HTTP/1, and TLS + HTTP/2 with test roots) + `synctest` on 1.26.x and 1.27.x: bubble exits cleanly; fake time drives the attempt deadline | Library timing tests fall back to real time with loopback `httptest` and tolerances. Exactness tests (LIB-Q*, L4) still hold using receiver-held synchronisation. |
| S2 | Go 1.27 asynchronous body cleanup after early `Body.Close` (size and time limits); the LIB-T1 bounded wait | Adjust the LIB-T1 wait bound only. |
| S3 | D3 transport retry rule (`shouldRetryRequest`) unchanged on 1.27 | Revisit the D3 note (requirements owner). |
| S4 | `MaxResponseHeaderBytes = 64 KiB` enforcement for HTTP/1 and HTTP/2 (TLS) on 1.26.x and 1.27.x: headers well above the limit fail with an error that classifies as category 2; headers well below succeed. The exact boundary isn't asserted, because HTTP/2 counts in header-list units with padding. | If one protocol doesn't enforce the limit on one Go branch, record it as a version qualification in ADR-0005 (as with H5) and skip that sub-case on that branch. |

**Results** (ticket 02, completed 2026-11-28; macOS arm64, Go 1.26.11 and 1.27.4; Linux not run). These were throwaway scratchpad spikes, not merged.
- **S1:** passes on both versions; no fallback.
- **S2:** Go 1.27 drains ≤ 256 KiB for ≤ 50 ms; Go 1.26 always discards. The registry now makes LIB-T1's wait 0.
- **S3:** HTTP/1 unchanged. HTTP/2 differs (finding F2, resolved by the one-shot body).
- **S4:** enforced on both protocols and both versions.
- **Follow-up findings:** F1 was resolved by the connection registry. The 2026-11-28 measurements raised OQ-7 and OQ-8 (§9.2).

### 5.7 Prior art

Commit `2d2a6dd` contains a superseded prototype: `notifier_test.go`, `cmd/notify/main_test.go`, and a `TestMain` subprocess pattern using the `NOTIFY_RUN_MAIN` marker. Reuse its **subprocess re-exec pattern only**. Its behaviour differs from the current requirements; for example, its `TestNotifyAfterCloseIsErrClosedEvenForOversizedMessage` contradicts LIB-F3a.

### 5.8 CI (AD12)

`.github/workflows/ci.yml` runs the matrix {ubuntu-latest, macos-latest} × {1.26.x, 1.27.x}, using `actions/setup-go` with `check-latest: true`. Each job runs these steps in order:

1. `test -z "$(gofmt -l .)"`
2. `go vet ./...`
3. `go build ./...`
4. `go test ./...`
5. `CGO_ENABLED=1 go test -race ./...`
6. LANG-1: `go list -deps -f '{{if not .Standard}}{{.ImportPath}}{{end}}' . ./cmd/notify` prints only paths with the prefix `github.com/ota-fayz/refurbed-notifier`.
7. LANG-2: `go.mod` has no `require` directives. If one is ever added, a script checks that it is imported only from `_test.go` files and that `docs/test-dependencies.md` has a justification naming an acceptance criterion.
8. LANG-3: the `go` directive is `1.26` (checked with `go mod edit -json`).

### 5.9 Test-only dependencies

**None planned.** Everything listed above uses only `testing`, `testing/synctest`, `net/http/httptest`, `testing/iotest`, `go/parser`, `runtime/pprof`, `os/exec`, `net`, `crypto/tls`, `crypto/x509`, and `crypto/ecdsa`. Revision 3 adds only `encoding/binary` and `bufio`, for the raw HTTP/2 receiver and the SOCKS5 test proxy. Still no third-party module: the HTTP/2 framing is hand-written, and `golang.org/x/net` is not used. If a ticket later finds a criterion the standard library can't reasonably meet, it must add `docs/test-dependencies.md` with a justification (LANG-2).

### 5.10 Tests added by revision 2

**`TestDrain_ErrorAtLimitCompletesDrain`** (library unit; LIB-B3, LIB-F6f):

- A scripted `io.Reader` delivers bytes in chunks no larger than the scratch size. Its **final** Read returns exactly the bytes needed to make `total == L` **together with** a non-EOF error (`errors.New("reset after L")`).
- Run with `limit = ResponseDrainLimit` and an 8 KiB scratch, and again with a small limit (e.g. 10, with the error-carrying Read returning the last 3 bytes).
- Assert that `Drain` returns `(L, nil)` and that the reader got no further Read call.
- Assert that `Classify(ctx, 200, nil)` is nil (delivered) and `Classify(ctx, 503, nil)` is `*HTTPStatusError{503}` (category 1).

**`TestDrain_ErrorBeforeLimitIsCat2`** (library unit; LIB-B4, LIB-F6g(c)):

- A scripted `io.Reader` returns `n > 0` bytes that leave `total < L`, **together with** a non-EOF error `errReset` in the same call. Variants: the first Read, and a later Read.
- Assert that `Drain` returns `(total, errReset)`, with the error preserved (`errors.Is(err, errReset)`) and `total` equal to the bytes delivered.
- Assert that `Classify(ctx, 200, err)` and `Classify(ctx, 503, err)` both return a `*TransportError` (category 2) that matches `errReset`, never `nil` and never `*HTTPStatusError`.

**`TestAttempt_ClearsEntireDrainScratch`** (library, `synctest`; LIB-B8, SD4):

- Build a client with `NewWithHooks` and the in-memory receiver (`dialContext` hook), and a test-owned `scratch := make([]byte, DrainScratchSize)`.
- **Case 1, empty body.** Fill every byte of `scratch` with `0xA5`. The receiver answers `200` with `Content-Length: 0`. Call `AttemptForTest(msg, scratch)`. Assert that the error is nil and that **every** byte of `scratch` is zero.
- **Case 2, body shorter than the scratch.** Refill every byte of `scratch` with `0xA5`. The receiver answers `200` with a body of `DrainScratchSize / 2` bytes of `'Z'`. Call `AttemptForTest` again with the same buffer. Assert that the error is nil and that every byte of `scratch` is zero, including the second half the body never reached.
- A prefix clear sized by the drained count fails both cases: case 1 clears nothing and case 2 leaves the `0xA5` tail. That makes this the regression test for SD4.
- Close the client, and check that the bubble exits with no leaked goroutines.

**`TestClose_InterruptsDuringPendingHandoff`** (library, `synctest`; LIB-L7, LIB-C2, LIB-L3):

1. C = 1, Q = 4, and a receiver that holds every request open with no response.
2. `Notify(m1)`, then `synctest.Wait()`. m1 is in flight. Then `Notify(m2)`, so m2 is queued.
3. `ReserveForTest(len(m3))` returns nil. m3 is admitted, and its handoff is pending.
4. Start `Close(ctx)` in a goroutine, where `ctx` has deadline `start + 1s`.
5. `time.Sleep(1s)`, then `synctest.Wait()`. Assert, **while m3's handoff is still pending**:
   - the handler has received m1 with a category-2 cause matching `ErrInterrupted`, at fake time exactly `start + 1s`;
   - m2 has received `ErrNotAttempted`;
   - the receiver has seen exactly one request;
   - `Close` has not returned (it is waiting on `handoffsDone`).
6. `HandoffForTest(m3)`, then `synctest.Wait()`. Assert:
   - m3 has received `ErrNotAttempted`;
   - `Close` returned an error matching `ErrInterrupted` and `context.DeadlineExceeded`;
   - `onOutcome` counted 3 outcomes;
   - the receiver still saw only one request.
7. Variant: `ctx` is already cancelled when `Close` is called, giving the same assertions at `start`.
8. Regression meaning: under the previous design, step 5 would have failed. m1 would hang until T = 5 s, and the worker would then have **started** m2's attempt.

**`TestLineReader_AssemblyCapacityBound`** (executable `input`, pure; EXE-L2, AC7):

- For S ∈ {1, 2, 63, 64, 4095, 4096, 4097, 65 535, 65 536, 100 003}, and for each reader (`iotest.OneByteReader`, `iotest.HalfReader`, a whole-chunk reader), feed these inputs:
  - lines of length S − 1, S, and S + 1;
  - S bytes + `\r\n` (valid);
  - S + 1 bytes ending in `\r` at EOF;
  - an overlong 3·S line;
  - many short lines after one maximum line.
- After **every** `Next()` call, assert `lr.AssemblyCap() ≤ S + 1`.
- Assert that every emitted `Line` has `cap == len`.

**`TestOversizedResponseHeaders`** (library; LIB-X2, OQ-4):

- HTTP/1 over `net.Pipe`, and HTTP/2 over in-memory TLS with the cloned-roots hook (§5.3).
- The receiver sends a 200 with one 128 KiB header value. Assert exactly one category-2 failure, no panic, and no `HTTPStatusError`.
- The receiver sends a 200 with 16 KiB of headers. Assert delivered.
- The receiver sends a 500 with 128 KiB of headers. Assert category 2 (no status is known).
- No boundary-exact case is asserted (§5.6 S4).

**`TestBasicAuthFromUserinfo_HTTPS`** (library; EXE-C2 part 1, OQ-2):

- `URL = "https://alice:s3cret@localhost/notify?token=q1"` over in-memory TLS.
- The receiver asserts:
  - the `Authorization` header is `Basic YWxpY2U6czNjcmV0`;
  - `r.RequestURI` is `/notify?token=q1`;
  - `r.Host` is `localhost`.
- A failing variant (the receiver resets the connection) asserts that the `Failure` cause text and `%+v` contain neither `alice`, `s3cret`, nor `token=q1`.

**`TestSubprocess_HTTPSCredentialsRedacted`** (EXE-C2 part 2):

- The receiver is `httptest.NewTLSServer`, whose certificate the child process doesn't trust.
- The child runs with `--url https://alice:s3cret@127.0.0.1:<port>/p --timeout 500ms` and 3 input lines.
- Assert: exit 1; summary `failed_transport=3`; neither `alice` nor `s3cret` in stdout or stderr.

**`TestSubprocess_HTTPAuthorizationReachesReceiver`** (EXE-C2 part 3):

- Run with `--url http://alice:s3cret@127.0.0.1:<port>/p`.
- Assert the receiver got `Authorization: Basic YWxpY2U6czNjcmV0` on every request, and that output contains no credentials.

### 5.11 Tests added by revision 3 (F1 and F2)

**Version coverage.** Every library test runs on all four CI cells (§5.8), plain and under `-race`, so "on Go 1.26 and 1.27" is met by the matrix. Tests assert the **version-independent** property only. They never assert version-specific error types or texts (ticket 02, S4 note).

**Harness additions.** These are standard-library only and listed in §5.3:
- the raw HTTP/2 receiver;
- memnet write-failure injection and gated dials;
- test proxies (forward, `CONNECT`, SOCKS5);
- the proxy child process.

**F2: request construction and no replay**

**`TestNewAttemptRequest_OneShotBody`** (U; LIB-NIL2, LIB-F6e, SD19):
- For `msg` ∈ {`nil`, `[]byte{}`, `"x"`, S bytes}, call `NewAttemptRequestForTest(ctx, url, msg)`.
- Assert all of the following:
  - the method is `POST`;
  - `req.Body` is non-nil and `!= http.NoBody`;
  - `req.GetBody == nil`;
  - `req.ContentLength == int64(len(msg))`;
  - reading the body yields exactly `msg` and then `io.EOF`;
  - a further `Read` after consumption returns `(0, io.EOF)`, so the body can't be replayed;
  - no `Idempotency-Key` or `X-Idempotency-Key` header is set.

**`TestNoReplay_HTTP2ProtocolErrorAfterBody`** (Us; LIB-F6e, D3 clarification):
- **Receiver:** the raw HTTP/2-over-TLS receiver (§5.3) answers every stream with `RST_STREAM(PROTOCOL_ERROR)` once it has seen `END_STREAM`, so the receiver has read the whole request.
- **Variants:** payload length 0 and 7; *cold* (the message's request opens the connection) and *warm* (one message was delivered first on the same connection, by a receiver that answers the first stream `200`).
- **Assert, per variant:**
  - the receiver saw **exactly one** `HEADERS` frame for the message;
  - at most one dial for the message (cold: 1, warm: 0);
  - exactly one category-2 failure, and the handler called once;
  - no further request within T.
- This is the F2 regression test: with a replayable body, Go 1.26 resends without limit.

**`TestNoReplay_HTTP2RefusedStreamAfterBody`** (Us; LIB-F6e, D3 clarification):
- **Receiver:** the same receiver, answering with `RST_STREAM(REFUSED_STREAM)` after `END_STREAM`.
- **Variant:** `GOAWAY` with a last-stream-ID below the message's stream, sent after `END_STREAM`.
- **Assert:** exactly one request at the receiver, exactly one category-2 failure, and no further request within T.

**`TestHTTP1_ReusedConnPreWriteFailureIsCat2`** (Us; D3 clarification, LIB-F6e; documents the accepted cost of F2):
- **Setup:** an HTTP/1 receiver. Message 1 is delivered, and its connection is pooled. Then memnet is scripted to fail that connection's next `Write` with 0 bytes written.
- **Assert, for message 2:**
  - exactly one category-2 failure;
  - the receiver saw **no** request for message 2;
  - no second dial for message 2, because the transport doesn't retry a one-shot body.

**`TestTransportRetry_OnlyUnconsumedBody`** (Us; D3 clarification, point 3):
- **Retry path:** the raw HTTP/2 receiver sends `GOAWAY(last-stream-ID = 0)` on an idle, pooled connection. `synctest.Wait()` lets the client process it. Then message 2 is sent.
  - **Assert:** message 2 is delivered exactly once, and its single request arrived on a **new** connection. The connection that received `GOAWAY` got no `HEADERS` for it.
  - **Either route is accepted.** Go may simply skip the unusable connection in its pool, or retry with `errClientConnUnusable`. Both happen before any body byte is read, so the test asserts only the observable property.
- **Consumed-body counterpart:** a receiver that resets the stream after reading part of the body.
  - **Assert:** a category-2 failure, and no second request ever arrives.

**`TestNil_EmptyBody`** (Us; LIB-NIL2), revised. It has two subtests, each run for both `Notify(nil)` and `Notify([]byte{})`:
- **`HTTP1`.** A raw receiver reads the request with `http.ReadRequest` and records its framing.
  - **Assert:** method `POST`; exactly **zero** payload bytes read; delivered.
  - **Accepted framings:** `Content-Length: 0`, or `Transfer-Encoding: chunked` carrying only the terminating chunk. Both are accepted and neither is required. Any other framing fails the test.
- **`HTTP2`.** Over in-memory TLS/HTTP/2 (`http.Server`), the handler reads `r.Body` to EOF.
  - **Assert:** `POST`; zero bytes; delivered.

**`TestHTTP2StreamLimit_UnconfirmedNeverDuplicated`** (Us; LIB-F6e, LIB-F6b, LIB-L4; OQ-7 decision):
- **Receiver:** in-memory TLS/HTTP/2 `http.Server` with `HTTP2.MaxConcurrentStreams` ∈ {1, 2}, and C ∈ {1, 2, 4, 16}.
  - **Healthy variant:** a 50 ms handler. Its stream-limit refusals are refusals before processing.
  - **Hanging variant:** a handler that holds the request past T. That gives category-2 failures after processing.
  - Each message has a **unique payload**, which is the receiver's only means of identification. The library sends no custom header (D10).
  - The handler counts how many times each payload was processed.
- **Assert:**
  1. No payload is processed more than once.
  2. Every message that wasn't delivered gets exactly one handler call, whose cause is category 2. Check this with `errors.As(cause, new(*notifier.TransportError))` and **not** `*HTTPStatusError`. HTTP/2-internal error types and texts are never asserted.
  3. Accounting is exact: `onOutcome` delivered + handler calls == admitted, and the receiver saw no payload twice.
  4. Every delivered payload was processed.
- **Not asserted:** that every attempt succeeds, any particular number of refusals, or that no failure occurs. Zero failures is a valid result.
- **The hanging variant also records** how many category-2 payloads had been processed. It asserts nothing about the count; it documents that category 2 can follow processing (OQ-7: not "safe to resubmit").
- Runs on Go 1.26 and 1.27 through the CI matrix.
- Prototyped 2026-11-28 (scratchpad `f6_test.go`, per-message IDs instead of payloads), 1 344 runs per version:
  - 0 duplicates, and accounting exact in every run;
  - 0 processed-but-category-2 messages with a healthy receiver;
  - ≈ 89 % of category-2 failures already processed with a hanging receiver.

**F1: connection registry**

**`TestClose_NoPooledConnections`** (Us; LIB-T1), revised:
- **Matrix:** {idle after deliveries; C interrupted in-flight attempts; C timed-out attempts; early `Body.Close` of a large body (the Go 1.27 post-close drain)} × {HTTP/1; TLS with ALPN `http/1.1` only; TLS + HTTP/2}.
- **Assert at the moment `Close` returns, before any `synctest.Wait`:**
  - memnet's open-connection count is 0;
  - `RegistryStats()` is `(0, 0, 0)`.
- **Then,** after `synctest.Wait()`, no goroutine with net/http client-connection frames remains in the bubble.
- **Wait bound: 0.** No fake-time wait is allowed, which is stricter than the criterion's bounded-wait allowance.

**`TestClose_InterruptedHTTP2ClosesConnection`** (Us; LIB-T1; the F1 regression test):
- **Setup:** C = 4 attempts in flight on one HTTP/2 connection to a never-answering handler (harness rule 5). Then `Close(ctx)` with a 1 s deadline.
- **Assert:**
  - the connection is closed when `Close` returns;
  - `Close` returns at fake time start + 1 s, not after `IdleConnTimeout`;
  - the receiver observes the connection closing.
- Without the registry, this test fails on both Go versions (ticket 02, F1 control).

**`TestRegistry_ShutdownRacesDialInProgress`** (Us, in-package; R2, R3):
- **Setup:** the base dialer blocks until its context ends. A dial is started through `dialContext`, and `synctest.Wait()` confirms it is blocked. Then `shutdown(t)` is called.
- **Assert:**
  - the base dialer saw its context cancelled;
  - the dial returned an error matching `net.ErrClosed`;
  - `shutdown` returned;
  - `stats()` is `(0, 0, 0)`.

**`TestRegistry_DialReturnsAfterClosing`** (Us, in-package; R2, R6):
- **Setup:** the base dialer **ignores** its context. It blocks on a gate and then returns a working connection. Start the dial, `synctest.Wait()`, start `shutdown(t)` in a goroutine, and `synctest.Wait()` again.
- **Assert, before release:** `shutdown` has not returned (it is waiting for the dial to settle), and `stats()` is `(0 conns, 1 dial, 1 token)`.
- **Release the gate,** then `synctest.Wait()`.
- **Assert, after release:**
  - the late connection's underlying `Close` was called exactly once, and its peer sees EOF;
  - the dial returned an error matching `net.ErrClosed`;
  - the transport never received the connection;
  - `shutdown` returned, and `stats()` is `(0, 0, 0)`.
- **Client-level variant:** a gated `dialContext` hook. `Close` returns only after the late dial has settled, with no open connection.

**`TestRegistry_RejectsDialsAfterClosing`** (U, in-package):
- After `shutdown`, the wrapped dial returns an error matching `net.ErrClosed`, and the base dialer's call count stays 0.
- **Client level:** `Notify` after `Close` still returns `ErrClosed` (unchanged), and the dial hook's count doesn't change.

**`TestTrackedConn_CloseIdempotentConcurrent`** (Ur, in-package):
- **Setup:** a base connection that counts its `Close` calls and returns a fixed error. 64 goroutines call `tc.Close()` concurrently, while `shutdown` runs concurrently with them.
- **Assert:**
  - the underlying `Close` ran exactly once;
  - every caller got the same error;
  - the entry has left the registry;
  - there are no race reports.
- A later `Close` returns the same error without touching the registry.

**`TestClose_RegistryEmptyBeforeReturn`** (Us; R6). The property is asserted in two ways:
- **In every `Close`-path test,** through a helper `assertClosedClean(t, c, m)` called immediately after `Close` returns: `RegistryStats() == (0, 0, 0)` and memnet's open count is 0.
- **As its own seeded, randomised test** that mixes deliveries, hanging receivers, gated dials (honouring and ignoring their context), timeouts and interrupts, on HTTP/1 and HTTP/2.

**`TestClose_ProxyPaths`** (S re-exec + Us inside the child; LIB-T1, AD5 H3):
- **Why a child process.** `ProxyFromEnvironment` reads the environment only once per process (SD17).
- **Parent:**
  - re-executes the test binary with `-test.run=^TestClose_ProxyPaths$` and the marker `NOTIFIER_PROXY_CHILD=<case>`;
  - sets `HTTP_PROXY`/`HTTPS_PROXY` and an empty `NO_PROXY`;
  - removes every inherited proxy variable.
- **Child setup:**
  - The target host is `receiver.test` (not `localhost`, which `ProxyFromEnvironment` never proxies), with a test certificate for that name.
  - The test proxies (§5.3) run on memnet, and the dial hook records every dial address.
- **Cases:**
  - an HTTP forward proxy with an `http` target;
  - HTTP `CONNECT` with an `https` target, negotiating both `h2` and `http/1.1`;
  - SOCKS5 (`socks5://`) with `http` and `https` targets.
- **Per case:**
  - one message is delivered: the receiver got it, and the hook saw only the proxy's address;
  - one attempt is interrupted;
  - after `Close`, `assertClosedClean`.

**OQ-8: strict C slot semaphore**

**`TestConnectionBound`** (Us; LIB-N4), revised:
- **Matrix:** HTTP/1, and in-memory TLS HTTP/2 with server stream limits 1, 2 and ≥ C; C ∈ {1, 2, 4, 16}; fast, slow, hanging and close-per-response receivers; N and 4N messages.
- **Assert:**
  - peak underlying open sockets (memnet) ≤ C;
  - peak sockets + in-flight reservations (registry, under its mutex) ≤ C;
  - after `Close`, `RegistryStats() == (0, 0, 0)`.
- No assertion on success counts. 2C is never asserted.

**`TestRegistry_SlotWaitHonoursAttemptDeadline`** (Us, in-package; SD20):
- **Setup:** C slots are held by tracked connections. A dial is made through the wrapper with `context.WithoutCancel(withAttemptValue(attempt))`, where `attempt` has a 1 s deadline, just as net/http detaches it.
- **Assert:** it returns `context.DeadlineExceeded` at exactly +1 s, and the base dialer was never called.

**`TestRegistry_ShutdownWaitsForAcceptedDialCalls`** (Us, in-package; R3, R6; correction 2026-11-28; ticket 03):
- **Mechanism:** the in-package `onDialStage` hook pauses an accepted invocation at an exact point, so the ordering is forced rather than left to scheduling.
- **Subtest "paused before acquiring a slot":**
  - **Setup:** an invocation is accepted (`activeDialCalls == 1`) and paused at `stageAccepted`. `shutdown` then starts.
  - **Assert:** `shutdown` has **not** returned. After the pause is released, the invocation acquires a slot, sees `closing`, returns the token and an error matching `net.ErrClosed`, and never calls the base dialer. Only then does `shutdown` return.
- **Subtest "blocked waiting for a slot":**
  - **Setup:** C = 1 and the slot is held by a tracked connection. A second invocation waits in `acquire`, with the hook pausing at `stageReturning`.
  - **Assert:** `shutdown` closes the tracked connection, and the woken waiter stops at `stageReturning`; `shutdown` has **not** returned. After release, the waiter returns an error matching `net.ErrClosed`, and `shutdown` returns.
- **Both subtests then assert:**
  - `activeDialCalls`, connections, pending dials and tokens are all zero;
  - a new `DialContext` call is refused without reaching the base dialer and without being counted.
- **Regression check:** with `activeDialCalls` removed from `checkDrained`, both subtests fail.

**`TestRegistry_SlotReleasedAfterUnderlyingClose`** (Us, in-package; R7, SD16):
- **Setup:** an underlying `Close` that blocks on a gate.
- **Assert:**
  - while it is blocked, a waiting dial does not get the slot;
  - once the gate opens, the waiter proceeds;
  - a second `Close` releases nothing;
  - tokens == conns + dials after `synctest.Wait()`.

**`TestRegistry_ShutdownWakesSlotWaiters`** (Us, in-package; LIB-T1, SD21):
- **Setup:** five dials are waiting for a slot. Then `shutdown`.
- **Assert:**
  - each waiter returns an error matching `net.ErrClosed`, without dialing;
  - `CloseIdleConnections` freeing slots starts **no** new dial, because closing came first (the base dialer's call count is unchanged);
  - the result is `(0, 0, 0)`;
  - a dial after shutdown is refused without dialing.

**`TestRetiredConnection_SlotLifetime`** (Us; LIB-T1; the F7 trade-off. Its peak ≤ C assertion is supplementary evidence for R7 and does not gate LIB-N4):
- **Setup:** the raw HTTP/2 receiver (§5.3), which never closes sockets itself. Retirement by idle `GOAWAY`, and by `GOAWAY` with an active stream. C ∈ {1, 2, 4}. Requests issued while the old slot may still be held. Normal and interrupted shutdown.
- **Assert:**
  - no request exceeds its attempt deadline;
  - peak sockets ≤ C;
  - no slot is released before its underlying `Close` returns;
  - every failure is category 2;
  - after `Close`, `(0, 0, 0)` and 0 open sockets.
- **Recorded, not asserted:** the slot-hold time and the number of failures, because they differ between Go versions (30 s on 1.26.11, ≈ 0 on 1.27.4).

**`TestRegistry_NoGoroutineAdded`** (U + St; AD1, R5):
- **Goroutine-profile check:** at sampled points during dials, deliveries and shutdown, no goroutine's `created by` frame names `connRegistry`, `trackedConn` or any function in `registry.go`. After `Close` returns and `synctest.Wait()`, the bubble holds no goroutine but the test's.
- **Static check (`go/parser`):** `registry.go` contains no `go` statement and no use of `time`.

**`BenchmarkRegistry_DialClose`** (benchmark; not pass/fail): reports B/op for one dial and one `Close` through the registry. The implementing ticket records the result against the ≤ 256 B-per-entry estimate (ADR-0006, AD6 §7).

---

## 6. Traceability: all 117 acceptance criteria

Test kinds:

- **U**: in-process
- **Us**: in-process under `synctest`
- **Ur**: run under `-race` with concurrency stress
- **S**: subprocess
- **E**: E2E with the real client and `httptest`
- **St**: static/source check
- **Doc**: documentation presence test (asserts that `doc.go`/`README.md` contain the required statement) plus review
- **CI**: CI step

Component abbreviations:

- **N-cfg**: `config.go`
- **N-led**: `client.go` (Notify)
- **N-wk**: `worker.go`
- **N-tr**: `transport.go`
- **N-sd**: `shutdown.go`
- **N-reg**: `registry.go` (revision 3)
- **N-err**: `errors.go` / `failure.go`

### Library: core contract

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| LIB-F1 | module layout | package `notifier` | Root package; imports only the standard library; cannot import `cmd/notify/...` | `ExampleNew` in external `notifier_test` (public API only) · CI LANG-1 |
| LIB-F2 | N-tr | `Config.URL` | Every request targets the credential-free target URL (SD12). `Transport.RoundTrip` never follows a 3xx. | Us `TestDelivery_TargetsConfiguredURL` (Request-URI, Host, no userinfo in the request line); Us `TestRedirect_NeverFollowed` (301/302/303/307/308 with valid absolute, relative, **malformed** (`http://[::1`, `%zz`), and absent `Location`: one request seen, no dial or request to the Location) |
| LIB-F3 | N-led | `Notify([]byte) error` | Returns nil or exactly one of the three sentinels; admission errors never call the handler | Us `TestNotify_ReturnShape` |
| LIB-F3a | N-led | `Notify` | Order: size check (no lock) → state → budget → admit | Us `TestNotify_AdmissionPrecedence` (table: {oversized, valid} × {open+capacity, open+full, draining, finished}) |
| LIB-F4 | N-tr | — | `http.MethodPost` only | Us `TestDelivery_MethodPOST` |
| LIB-F5 | N-tr, N-led | `Notify` | Raw snapshot is the body; no transformation | Us `TestDelivery_RawBody` (non-UTF-8, `\r\n`, NUL, empty) |

### Library: admission and delivery errors

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| LIB-F6a | N-led | `ErrQueueFull` | Budget full → immediate sentinel; no snapshot taken | Us `TestNotify_QueueFullImmediate` (the caller mutates its buffer; the receiver never sees it) |
| LIB-F6c | N-led, N-wk | `Notify`, `ErrorHandler` | Admission errors are return-only; delivery errors are handler-only | Us `TestErrorStageSeparation` (unique payloads; cross-check of the two sets) |
| LIB-F6b | N-wk, N-err | `Failure` | Exactly one handler call per failed message, with snapshot and categorised cause; none for delivered | Us `TestDeliveryError_OncePerFailure` |
| LIB-F6e | N-wk, N-tr | — | One attempt per admission; no app-level retry; no idempotency key; one-shot body, so the transport never resends after a body byte was read (rev. 3) | Us `TestOneAttemptPerAdmission` (500 and reset receivers: requests == admitted == handler calls) + Us `TestNoReplay_HTTP2ProtocolErrorAfterBody`, `TestNoReplay_HTTP2RefusedStreamAfterBody`, `TestTransportRetry_OnlyUnconsumedBody`, `TestHTTP1_ReusedConnPreWriteFailureIsCat2`, `TestHTTP2StreamLimit_UnconfirmedNeverDuplicated` (§5.11) |
| LIB-F6f | N-tr | `*HTTPStatusError` | EOF or L → classify by status; a read failure takes precedence (cat 2). No `Location` handling exists, so every valid non-2xx response is cat 1. | Us `TestClassification_StatusSample` (200, 201, 204, 299, 301, 302, 307, 308, 400, 404, 429, 500, 503; each 3xx also with a malformed `Location`: still cat 1 with the exact code) |
| LIB-F6g | N-tr | `*TransportError` | Refused, hang, and mid-response close → cat 2, never `HTTPStatusError` | Us `TestClassification_NoValidResponse` (a, b, c) |
| LIB-F6h | N-tr | `RequestTimeout` | Attempt context is the only deadline | Us `TestAttemptTimeout_FailsAtT` (handler at start + T under fake time) |
| LIB-F6i | N-cfg | `RequestTimeout` | 0 → 5 s; < 0 → `ErrInvalidConfig`; > 0 as given | Us `TestConfig_RequestTimeoutRule` |
| LIB-F6d | N-wk | `ErrorHandler` | Handler runs on the worker; C workers; no extra goroutines | Us `TestHandlerConcurrencyBound` (peak ≤ C) + U `TestNoGoroutinePerFailure` (pprof stack check) |
| LIB-B1 | N-tr | — | Empty and small complete bodies → by status | Us `TestResponseBody_CompleteSmallAndEmpty` |
| LIB-B2 | N-tr | — | Body exactly L → by status | Us `TestResponseBody_ExactlyL` |
| LIB-B3 | N-tr | `drain` | Reads ≤ L, then closes; connection reuse not asserted. Reaching L completes the drain even if the same Read returns a non-EOF error. | U `TestDrain_ReadsAtMostL` (counting reader) + U `TestDrain_ErrorAtLimitCompletesDrain` (§5.10) + Us `TestResponseBody_LargerThanL` |
| LIB-B4 | N-tr | `drain`, `classify` | Reset or truncation before EOF/L → cat 2 for 2xx and non-2xx; an error returned with `n > 0` while `total < L` is preserved | Us `TestResponseBody_ReadFailureIsCat2` (Content-Length mismatch, chunked truncation, reset) + U `TestDrain_ErrorBeforeLimitIsCat2` (§5.10) |
| LIB-B5 | N-tr, N-err | `TransportError` | Stall mid-body → cat 2 at about T; `Is(DeadlineExceeded)` | Us `TestResponseBody_StallTimesOut` |
| LIB-B6 | N-tr | — | 3xx body drained and closed; no follow-up; no leak | Us `TestRedirect_BodyClosedNoLeak` (dial count; bubble exits) |
| LIB-B7 | N-tr | — | Trickle ends at about T; endless body ends after L; bounded; one outcome | Us `TestResponseBody_TrickleAndEndless` |
| LIB-B8 | N-tr, N-err | errors | Body never stored in errors; scratch cleared | Us `TestNoBodyRetention` (canary string absent from `Error()`, `%+v`, `Failure`) + Us `TestAttempt_ClearsEntireDrainScratch` (§5.10) |
| LIB-T1 | N-sd, N-tr, N-reg | `Close` | `CloseIdleConnections` after finished, then connection-registry closure: settle dials, close every tracked connection, registry empty before `done` (§4.6; rev. 3) | Us `TestClose_NoPooledConnections` (HTTP/1, TLS, HTTP/2 × idle, interrupted, timed-out, post-close drain; open conns == 0 and registry empty **when `Close` returns**; wait bound 0; CI on 1.26 and 1.27) + Us `TestClose_InterruptedHTTP2ClosesConnection` + S/Us `TestClose_ProxyPaths` + Us `TestClose_RegistryEmptyBeforeReturn` + in-package registry tests `TestRegistry_ShutdownRacesDialInProgress`, `TestRegistry_DialReturnsAfterClosing`, `TestRegistry_RejectsDialsAfterClosing`, Ur `TestTrackedConn_CloseIdempotentConcurrent`, `TestRegistry_ShutdownWaitsForAcceptedDialCalls`, `TestRegistry_ShutdownWakesSlotWaiters`, U+St `TestRegistry_NoGoroutineAdded` + Us `TestRetiredConnection_SlotLifetime` (§5.11) |

### Library: non-blocking, spikes, resources, ordering

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| LIB-N1 | N-led | `Notify` | O(1) under `mu`; no I/O or waiting | Us `TestNotify_NonBlockingWhenFull` (fake clock doesn't advance; no deadlock) + U real-time bound over 10⁴ calls |
| LIB-N2 | N-led, N-wk, N-sd | — | Q + C budget; three-outcome invariant | Us `TestBurst_BoundedAndAccounted` (N = 100·(Q+C); peak `Unfinished()` ≤ Q+C; refused + outcomes == N) |
| LIB-N3 | N-wk | `MaxConcurrency` | Exactly C workers; 0 → 16; < 0 rejected | Us `TestInFlightBound` |
| LIB-N4 | N-tr, N-reg | — | `MaxConns*` = C, plus the registry's C-slot semaphore: open sockets + in-flight dials ≤ C by construction (R7; OQ-8) | Us `TestConnectionBound` (revised, §5.11: HTTP/1 and HTTP/2 with stream limits 1, 2 and ≥ C; C ∈ {1, 2, 4, 16}; fast, slow, hanging, close-per-response receivers; peak sockets ≤ C and peak sockets + reservations ≤ C, at N and 4N) + in-package slot tests `TestRegistry_SlotWaitHonoursAttemptDeadline`, `TestRegistry_SlotReleasedAfterUnderlyingClose` (§5.11) |
| LIB-N5 | N-wk | — | C parallel workers | Us `TestParallelDelivery` (more than 1 in flight; fake elapsed ≈ ⌈N/C⌉·d ≪ N·d) |
| LIB-O1 | `doc.go`, `README.md` | — | States that ordering is unspecified | Doc `TestDocs_NoOrderingContract` |

### Library: payload, size, queue capacity

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| LIB-P1 | N-led | `Notify`, `Failure.Message` | Copy after reservation | Us `TestSnapshot_CallerMutation` (body and handler payload unchanged) |
| LIB-P2 | N-cfg, N-tr | `ContentType` | Default octet-stream; valid sent verbatim; invalid rejected | Us `TestContentType` |
| LIB-P3 | N-cfg, N-led | `MaxMessageSize` | `len > S` → too large; 0 → 65 536; < 0 rejected | Us `TestMaxMessageSize` |
| LIB-P4 | N-led | — | Reserve before copy; refusals allocate 0 | U `TestRefusedNotify_ZeroAllocs` (`AllocsPerRun`) + Ur `TestRefusalStorm_RetainedWithinBudget` |
| LIB-NIL1 | N-led | `Notify(nil)` | `len(nil)==0`; same path | Us `TestNil_AdmissionParity` |
| LIB-NIL2 | N-tr | — | One-shot empty body (`ContentLength 0`, `GetBody == nil`, never `http.NoBody`); the receiver sees zero payload bytes; HTTP/1 may frame it as an empty chunked body (rev. 3) | Us `TestNil_EmptyBody` (`HTTP1` and `HTTP2` subtests, §5.11) + U `TestNewAttemptRequest_OneShotBody` |
| LIB-NIL3 | N-wk | `Failure.Message` | `len == 0` (nil-ness not asserted) | Us `TestNil_FailureLenZero` |
| LIB-NIL4 | N-led | — | nil takes one budget place | Us `TestNil_UsesBudget` |
| LIB-Q1 | N-cfg, N-led | `QueueCapacity` | 0 → 1 024 additional; Q → Q additional | Us `TestQueueCapacity_DefaultAndExplicit` |
| LIB-Q2 | N-led, N-wk | — | Exactly Q + C admitted; one release → exactly one more | Us `TestAdmissionBudget_Exact` (`synctest.Wait` after each release) |
| LIB-Q3 | N-led | — | Counts messages, not bytes | Us `TestAdmissionBudget_CountNotBytes` |

### Library: lifecycle and shutdown

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| LIB-L1 | N-sd, N-led | `ErrClosed` | `open → draining` under `mu` | Us `TestClose_RefusesImmediately` (during drain and after) |
| LIB-L2 | N-sd | `Close` → nil | Drain completes; result nil | Us `TestClose_FullDrain` |
| LIB-L3 | N-sd, N-wk | `ErrInterrupted`, `ErrNotAttempted` | In-flight → cat 2; queued → not attempted, never requested | Us `TestClose_InterruptedDrain` |
| LIB-L4 | N-sd, N-wk | — | One outcome per admission | Us `TestOutcomeInvariant_Randomized` (seeded mixes; `onOutcome`) |
| LIB-L5 | N-sd | — | `done` only after handlers return | Us `TestClose_WaitsForBlockingHandler` |
| LIB-L6 | N-sd | — | Any participant interrupts | Us `TestClose_Escalation` |
| LIB-L7 | N-sd | — | Each caller observes its own ctx, including while handoffs are pending (§4.7 step 3) | Us `TestClose_OrderIndependentDeadlines` (both call orders) + Us `TestClose_InterruptsDuringPendingHandoff` (§5.10) |
| LIB-L8 | N-sd | — | `done` after all workers exit. Applies to `Close(ctx)` with a non-nil ctx (OQ-5 clarification); `Close(nil)` doesn't join the shutdown. | Us `TestClose_NoHandlerAfterReturn` (non-nil contexts only; atomic flag set on each return; the handler asserts it is unset) |
| LIB-L9 | N-sd | — | `finished` absorbing; stored result | Us `TestClose_Repeated` |

### Library: concurrency

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| LIB-C1 | N-led | — | Mutex-linearised | Ur `TestConcurrentNotify_Race` |
| LIB-C2 | N-led, N-sd | — | `close(work)` only after `handoffsDone`; an interrupt may precede it | Ur+Us `TestNotifyRacingClose` (nil returns == `onOutcome` total) + Us `TestClose_InterruptsDuringPendingHandoff` (the pending admission still gets exactly one outcome) |
| LIB-C3 | N-wk | — | Correlation by content only | Us `TestDuplicatePayloads` |

### Library: construction, silence, panics

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| LIB-H1 | N-cfg | `ErrInvalidConfig` | Check 1 | U `TestConfig_HandlerRequired` (nil client returned) |
| LIB-H2 | N-cfg | — | A no-op handler is accepted | Us `TestConfig_ExplicitNoopHandler` |
| LIB-H3 | N-cfg, `New` | — | Validate before any channel, goroutine, transport, or context | Us `TestConfig_InvalidLeavesNothing` (every invalid row inside a bubble; zero dials) |
| LIB-H4 | all library files | — | No output or logging; global logger untouched | Us `TestSilence_Capture` + St `TestSilence_Static` + U `TestSilence_GlobalLoggerUnchanged` |
| LIB-X1 | N-wk | — | No `recover`; the handler runs on the worker | S `TestHandlerPanic_TerminatesProcess` (§5.3) |
| LIB-X2 | N-tr, N-sd | `Close(nil)` | Bounded classification; oversized headers → cat 2; `Close(nil)` → `errNilContext`, no state change | Us `TestAdversarialReceivers_NoPanic` (malformed status, reset, endless, trickle, redirect loop, malformed `Location`) + Us `TestOversizedResponseHeaders` (HTTP/1 and HTTP/2 over in-memory TLS: ≈ 128 KiB of headers → cat 2, no panic; ≈ 16 KiB → classified by status) + U `TestClose_NilContext` (before, during, and after shutdown) |

### Executable: input and line contract

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| EXE-F1 | `app`, `run` | `app.Notifier` | Only public `notifier` identifiers | compile + St `TestImports_PublicAPIOnly` |
| EXE-F2 | `input`, `run` | `run(stdin)` | Reads any `io.Reader` | S `TestSubprocess_StdinFileAndPipe` |
| EXE-F3 | `input` | `LineReader.Next` | D21 L1–L3 | U `TestLineReader_Splitting` (all 11 vectors + `iotest.OneByteReader`) |
| EXE-L1 | `input` | — | Measure after CRLF strip; S valid, S + 1 too large | U `TestLineReader_SizeBoundary` |
| EXE-L2 | `input` | — | Discard mode; never split; bounded; `cap(acc) ≤ S + 1` (SD13) | U `TestLineReader_OverlongContinues` (1 GiB generator; `TotalAlloc` delta < 4·(S + R)) + U `TestLineReader_AssemblyCapacityBound` (§5.10) |
| EXE-L3 | `input`, `app` | — | Overlong at EOF → too large, then EOF | U `TestLineReader_OverlongFinal` + Us `TestLoop_OverlongFinalThenCompletion` |
| EXE-L4 | `input`, `app`, `report` | — | `utf8.Valid`; record; counter; exit | U `TestLineReader_InvalidUTF8` + Us `TestLoop_InvalidEncodingCountedExit1` + S (exit 130 with SIGINT) |
| EXE-L5 | `input` | — | Overlong classified before UTF-8 | U `TestLineReader_OverlongInvalidIsTooLargeOnly` |

### Executable: timing and pending buffer

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| EXE-F4 | `app` | `runTick` | Submit only in ticks; one call per line | Us `TestLoop_SubmitsOnlyAtTicks` |
| EXE-T1 | `schedule`, `app` | `NewScheduler` | First tick at start + I, then start + k·I | Us `TestLoop_FirstTickAtStartPlusI` |
| EXE-T2 | `app` | — | Single goroutine; ticks synchronous | Us `TestLoop_TicksNeverOverlap` |
| EXE-T3 | `schedule`, `app` | `Complete` | Coalesce to one; next anchored | U `TestFirstBoundaryAfter` (exact, before, after, many missed, repeated overrun) + Us `TestLoop_Coalescing` |
| EXE-T4 | `app` | — | Snapshot = pending at tick start; retained lines first | Us `TestLoop_SnapshotBoundary` |
| EXE-T5 | `app` | `maybeStartNaturalClose` | EOF + empty → close now; pending → next tick | Us `TestLoop_NoExtraTickAtEOF` |
| EXE-B1 | `input`, `app` | credits | Reading is independent of ticks | Us `TestLoop_ContinuousReading` (`io.Pipe` writer progresses under a long I) |
| EXE-B2 | `app`, `input` | P budget | committed + reserved ≤ P; reader bounded | Us `TestLoop_BoundedPendingInput` (empty, 100 B, and max-S lines; writer durably blocked) |

### Executable: admission handling

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| EXE-A1 | `app` | `runTick` | Pop only on nil; retain on queue-full | E `TestE2E_NoLossNoDuplicates` (Q = 2, C = 1, M = 500; multiset equality) |
| EXE-A2 | `app` | — | Break on queue-full | Us `TestLoop_AtMostOneQueueFullPerTick` |
| EXE-A3 | `app` | pending FIFO | The refused line stays at the front | Us `TestLoop_RetainedOrder` |
| EXE-A4 | `input`, `app`, `report` | — | Too large reported and skipped, never resubmitted; exit 1 | U (reader path) + Us `TestLoop_LibraryTooLargeSkippedContinues` (defensive path) + S exit 1 |

### Executable: EOF and natural completion

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| EXE-E1 | `app`, `run` | — | EOF → empty pending → `Close` → exit 0 | S `TestSubprocess_NaturalCompletionExit0` |
| EXE-E2 | `app` | — | `Close` only when pending is empty; ticks continue | Us `TestLoop_EOFDoesNotSkipTicks` + E |
| EXE-E3 | `app` | `shutdownCtx` | Natural `Close` with a never-cancelled context | E `TestE2E_EOFDrainNoDeadline` (hanging receiver, `--timeout` 200 ms) |
| EXE-E4 | `input`, `app` | `KindReadError` | Count once, report, `inputDone`; drain buffered lines; an incomplete partial line is discarded and flagged (`PartialLineDiscarded`), not counted (D17 clarification T1) | Us `TestLoop_ReadErrorDrainsBuffered` (`iotest.ErrReader` after complete lines: all submitted and drained, `read_errors=1`) + U `TestLineReader_ReadErrorDiscardsPartialLine` (`"a\nbc"` + error → `a`, then ReadError{PartialLineDiscarded: true}; also mid-overlong; also error right after LF → `false`) |
| EXE-E5 | `app` | `onSignal` | Signal after EOF → D18 path | Us `TestLoop_SignalAfterEOF` (pending → not submitted; drain → grace) |

### Executable: shutdown and signals

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| EXE-F6 | `app` | `onSignal` | Stopping input; exact not-submitted count; `Close` with G; never wait for the reader | Us `TestLoop_FirstSignalStopsInput` (reader blocked on handoff and in Read; no Notify after) |
| EXE-S1 | `app` | grace timer | Cancel at G | Us `TestLoop_GraceExpiry` + S `TestSubprocess_GracePeriod` |
| EXE-S2 | `app` | — | Second signal cancels now; third ignored | Us `TestLoop_SecondSignalEscalates` + S |
| EXE-S3 | `app` | — | Healthy drain within G | E `TestE2E_SignalHealthyReceiver` + S |
| EXE-S4 | `app` | — | Same `Close`; grace armed | Us `TestLoop_SignalDuringEOFDrain` |
| EXE-S5 | `app` | `runTick` | `ErrClosed` → not submitted, never retried | Us `TestLoop_DefensiveClientClosed` |
| EXE-S6 | `app`, `main` | — | No reader join; `os.Exit` | S `TestSubprocess_IdlePipeDoesNotBlockShutdown` (SIGINT and SIGTERM; `COMMITTED k` sync; exit 130/143; not_submitted = k) |
| EXE-G1 | `app` | `ExitCode` | SIGTERM uses the same path | Us (signal-parameterised variants of F6, S1–S5) + S 143 |
| EXE-G2 | `app` | — | Any second signal escalates | S `TestSubprocess_MixedEscalation` (4 sequences + third signal) |
| EXE-G3 | `app` | `firstSignal` | First signal decides | S `TestSubprocess_FirstSignalDecidesStatus` |
| EXE-G4 | `README.md` | — | SIGKILL limitation documented | Doc `TestDocs_SIGKILLLimitation` |
| EXE-G5 | `main`, `run` | SIGPIPE sink | Only INT/TERM/PIPE registered | S `TestSubprocess_OtherSignalsUntouched` (SIGQUIT → exit 2 with goroutine dump; SIGHUP → terminated by signal; SIGPIPE → no shutdown, exit unchanged) |

### Executable: reporting

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| EXE-R1 | `report` | `Handle`, `Offer` | Non-blocking send; single writer | Us `TestReporter_HandlerNeverWaits` (writer blocked forever; M Handle calls return; counts exact) + S `TestSubprocess_UnreadStderr` (all M requests reach the receiver) |
| EXE-R2 | `report`, `app` | `Snapshot`, `DeliveryCounts` | delivered = admitted − failed − not attempted | E `TestE2E_ExactAccounting` (2xx, 500, timeout, too-large, SIGINT with pending, read error) |
| EXE-R3 | `report` | `Stats` | emitted + suppressed = offered | U `TestReporter_DetailAccounting` (queue overflow, write errors, short writes, flush expiry) |
| EXE-R4 | `report` | render | ≤ 64 bytes, escaped, ≤ 256 characters | U `TestRender_ExcerptBoundedEscaped` |
| EXE-R5 | `run`, `report` | — | stdout unused; summary always attempted | S `TestSubprocess_StdoutEmptySummaryOnStderr` (all-success and failure runs) |
| EXE-R6 | `report`, `main` | — | Output failures only change suppressed counts | U `TestReporter_OutputFailureNoEffect` + S `TestSubprocess_ClosedStderr` (EPIPE) |

### Executable: exit status

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| EXE-X1 | `app` | `ExitCode` | No failures, no signal → 0 (including empty input) | S `TestSubprocess_Exit0` |
| EXE-X2 | `app` | `ExitCode` | Any failure → 1 | S `TestSubprocess_Exit1Cases` (non-2xx, timeout, too large, invalid UTF-8, read error via a closed-fd trick or a child-side faulty reader marker) |
| EXE-X3 | `run`, `cli`, `notifier.New` | — | Pre-run errors → 2; no HTTP | U `TestRun_Exit2Cases` (in-process pre-run; `httptest` count 0; stdin reader fails the test if read) |
| EXE-X4 | `app` | `ExitCode` | Signal takes precedence | S `TestSubprocess_SignalExitPrecedence` (a–d × INT/TERM) |
| EXE-X5 | `app`, `report` | — | Exit code computed before output | S `TestSubprocess_DiagnosticsDoNotChangeStatus` |

### Executable: CLI

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| EXE-F5 | `cli` | `--interval` | Duration > 0; default 5 s | U `TestCLI_Interval` + U `TestRun_Exit2Cases` |
| EXE-C1 | `cli`, `notifier.New` | `--url` | Presence in `cli`; syntax in `New` | U `TestRun_URLValidation` (6 rejected, 2 accepted; unreachable URL starts) |
| EXE-C2 | `notifier`, `report`, `cli` | — | No URL in any text; userinfo → explicit Basic header (SD12) | Split per OQ-2: (1) Us `TestBasicAuthFromUserinfo_HTTPS` (library, in-memory TLS via cloned-roots hook: receiver gets `Authorization: Basic YWxpY2U6czNjcmV0`, request line has no userinfo); (2) S `TestSubprocess_HTTPSCredentialsRedacted` (`--url https://alice:s3cret@127.0.0.1:<port>/p` against an untrusted-cert TLS receiver → cat 2; neither `alice` nor `s3cret` in stdout/stderr); (3) S `TestSubprocess_HTTPAuthorizationReachesReceiver` (`http://alice:s3cret@…`: header received); plus S `TestSubprocess_NoCredentialsInOutput` (success, failure, timeout, usage-error, shutdown) |
| EXE-C3 | `cli`, `app` | `--grace-period` | 0 accepted → immediate cancel; < 0 → 2 | U `TestCLI_GracePeriod` + Us `TestLoop_GraceZero` |
| EXE-C4 | `cli` | tuning flags | Pass-through; 0 → library default | U `TestCLI_TuningPassThrough` + U `TestRun_LibraryRejectsTuning` (exit 2, no traffic) |
| EXE-C5 | `cli` | — | `NArg() > 0` → 2 | U `TestCLI_PositionalArgs` (never reads stdin) |
| EXE-C6 | `cli`, `run` | `WriteUsage` | Help → stdout/0; errors → stderr/2 | U `TestRun_HelpAndUsageStreams` |

### Language and tooling

| AC | Component | API | Implementation behaviour | Test |
| --- | --- | --- | --- | --- |
| LANG-1 | module | — | Standard library only | CI `go list -deps` check |
| LANG-2 | module | — | No `require`; justification rule | CI `go.mod` check |
| LANG-3 | `go.mod`, CI | — | `go 1.26`; matrix 1.26.x / 1.27.x | CI |

**Row count: 59 library + 55 executable + 3 language = 117.** All 117 are mapped, each exactly once. No row depends on an open question any more. The OQ-1 to OQ-6 decisions are reflected in the LIB-F2, LIB-F6f, LIB-L7, LIB-L8, LIB-C2, LIB-X2, EXE-L2, EXE-E4, and EXE-C2 rows.

---

## 7. Out of Scope

- Automatic retries, backoff, rate limiting, adaptive concurrency, circuit breaking (D3, D9).
- Persistence and durability across crashes (D3.4).
- Any ordering guarantee (D8).
- Batch API, correlation IDs, caller tags (D12).
- Custom request headers, caller-supplied `http.Client`/`RoundTripper`/dialer (D10, AD5 H1).
- Following redirects (D4).
- Zero-capacity / direct-handoff queue mode (D26.4).
- Per-message deadlines or TTL (D5.6).
- Re-raising signals; handling SIGHUP, SIGQUIT, etc. (D20, D24).
- Graceful behaviour under SIGKILL (EXE-G4).
- Hard process-exit deadlines independent of handler or stderr behaviour (D7, D19, DR6).
- Implementation tickets (they come after this spec is approved, via `/to-tickets`).

## 8. Further Notes

- **Platforms.** CI covers Ubuntu and macOS only (AD12). No decision has been made about Windows; signal semantics there differ, and nothing in this spec has been verified on it.
- **D29.** Silence tests deliberately avoid scenarios that make `net/http` log on its own, such as unsolicited bytes on an idle connection.
- **Credential leakage outside `--url`.** A proxy URL with credentials in `HTTP(S)_PROXY` could appear in a standard-library proxy-parse error. It is outside EXE-C2's scope (`--url` credentials) and documented as a limitation.
- **Version facts.** Go 1.26.11 was inspected locally (`net/http` `client.go`, `transport.go`). ~~Go 1.27 facts (async body cleanup, retry rule) remain unverified until spikes S2 and S3 run.~~ _Revision 3:_ verified by spikes S2 and S3 on Go 1.27.4 (ticket 02). The HTTP/2 retry rules were read in 1.26.11 `h2_bundle.go` and 1.27.4 `net/http/internal/http2/transport.go`.
- **Spike and measurement scope.** All spike and 2026-11-28 measurements ran on macOS arm64 only. They are evidence for decisions, not product tests. The product tests in §5.11 run on Ubuntu and macOS in CI.
- **Working tree.** The superseded prototype files appear as deleted in `git status`. This spec does not depend on them.

---

## 9. Decisions on Former Open Questions, and Remaining Questions

### 9.1 Decisions adopted (technical review, 2026-11-27)

| ID | Decision | Where recorded | Spec sections changed |
| --- | --- | --- | --- |
| OQ-1 | **Option A.** The library owns only an `*http.Transport` and calls `Transport.RoundTrip` directly, with no `http.Client`. Basic `Authorization` is set explicitly from URL userinfo, and the request URL carries no userinfo. Every valid non-2xx response, including any 3xx with a valid, malformed, or absent `Location`, is category 1 with its exact code (D4 preserved). URL credentials never appear in errors. | ADR-0005 amendment; architecture AD5 H1/H3/H4/H6, §1, §3, §5 (R-A7) | §4.1, §4.2, §4.6, §4.15, §4.16 SD12, §6 (LIB-F2, LIB-F6f, LIB-X2), §5.10 |
| OQ-2 | **Option A.** HTTPS verification is split three ways: (1) in-package library HTTPS test via the cloned test-TLS hook; (2) executable HTTPS test against an untrusted certificate, for redaction; (3) executable HTTP test, for the header reaching the receiver. | this spec | §5.3, §5.10, §6 (EXE-C2) |
| OQ-3 | **Option A.** On a non-EOF stdin read error, an incomplete partial line is discarded. The read error counts exactly once, and the partial bytes are no message and no outcome. `Event.PartialLineDiscarded` and `Record.PartialLineDiscarded` let diagnostics say so. | requirements §3.3 T1, D17 point 3 clarification note, EXE-E4 clarification note (D17 and D21 decision texts unchanged) | §4.11, §4.13, §4.14, §4.15, §6 (EXE-E4) |
| OQ-4 | **Option A.** `Transport.MaxResponseHeaderBytes = 64 << 10`. This is a transport-level bound, shown separately from notifier-owned buffers. Tests cover HTTP/1 and HTTP/2. | ADR-0005 and ADR-0006 amendments; architecture AD5 H3, AD6 §1/§7, §5 (R-A8) | §4.3, §4.6, §4.15, §5.6 S4, §5.10, §6 (LIB-X2) |
| OQ-5 | **Clarification accepted.** LIB-L8 applies to `Close(ctx)` with a non-nil ctx. `Close(nil)` is an immediate ordinary error with no lifecycle effect. | requirements LIB-L8 clarification note, §3.3 T2 | §4.7, §6 (LIB-L8) |
| OQ-6 | **All three seams approved**: `tlsClientConfig` (cloned before use), `onOutcome` (once per outcome, outside `mu`, before the worker exits), `subprocessHooks` (child test process only). | this spec | §4.5, §4.6, §4.8, §4.9, §5.2 |
| Review 7 | **Close/handoff race corrected.** `inProgress` under `mu` plus a close-once `handoffsDone` channel. The first `Close` selects on `handoffsDone` and `ctx.Done()` together, so it can interrupt while handoffs are pending, and closes `work` only after `handoffsDone`. No goroutine is added. | architecture AD3 §1 clarification, ADR-0003 clarification, §5 (R-A9) | §4.4, §4.7 (+ new sequence diagram), §4.16 SD1/SD14, §5.10, §6 (LIB-L7, LIB-C2) |
| Review 8 | **`http.Protocols` construction corrected** to `new(http.Protocols)` + `SetHTTP1(true)` + `SetHTTP2(true)`. | architecture §5 | §4.6, §4.16 SD2 |
| Review 9 | **Line-assembly capacity bounded:** `cap(acc) ≤ S + 1` through explicit `make`-based growth; emitted lines have `cap == len`. | this spec | §4.3, §4.11, §4.16 SD13, §5.10, §6 (EXE-L2) |
| F2 _(2026-11-28)_ | **Non-replayable request bodies.** Every request is built with `io.NopCloser(bytes.NewReader(msg))`, `ContentLength = len(msg)` and `GetBody = nil`, empty messages included, and never with `http.NoBody`. No transport retry can replay a body after bytes could have reached the receiver. Only safe pre-send connection retries remain. This is not exactly-once delivery. `Content-Length: 0` is no longer promised for empty messages. | requirements D3 clarification (2026-11-28) and §3.4; ADR-0005 amendment 2; architecture AD5 H1 and D3 note (R-A10) | §4.1, §4.6 (step 2, classification, D3 note), §4.15, §4.16 SD19, §5.11, §6 (LIB-F6e, LIB-NIL2) |
| OQ-7 _(2026-11-28)_ | **HTTP/2 stream-limit refusals are accepted as category 2.** A receiver with a low effective concurrent-stream limit may refuse requests before processing them. The library can't always distinguish such refusals reliably from other transport errors, so they may surface as category 2. There is no automatic retry, and delivery is reported as unconfirmed. Generic category 2 is **not** described as safe to resubmit, because it can follow processing. Guidance, not a guarantee: configure C no higher than a known effective stream limit, where practical. All criteria and the one-application-level-attempt semantics are unchanged. | requirements D3 decision note and §3.4; ADR-0005 amendment 2; architecture AD5 D3 note (R-A12) | §4.6 (classification), §4.15, §5.11, §6 (LIB-F6e) |
| OQ-8 _(2026-11-28)_ | **Strict socket bound C: slot semaphore adopted.** A context-aware semaphore of capacity exactly C inside the connection registry. A slot is reserved before each underlying dial, transferred to the tracked connection, and released only after the underlying `Close` returns. The wait observes the attempt context (SD20), the dial context and shutdown. There is no watcher goroutine. Registry shutdown is closing-first (SD21). Open sockets + in-flight dials ≤ C by construction. Slot retention by retiring HTTP/2 connections is a recorded transport trade-off; `IdleConnTimeout` and T are unchanged. | architecture AD5 H3/H7, AD6 §7 (R-A13); ADR-0005 amendment 2; ADR-0006; requirements §3.4 | §4.1, §4.5, §4.6 (connection registry, step 1), §4.8, §4.16 SD20–SD21, §5.11, §6 (LIB-N4), §9.3 |
| F1 _(2026-11-28)_ | **Transport-owned connection registry.** It wraps every dial, tracks connections and in-flight dials, and has a one-way `open → closing` lifecycle. Closure runs after `CloseIdleConnections`: settle dials, close every remaining connection outside the mutex, and confirm the registry is empty before `Close` returns. `trackedConn.Close` is idempotent. No goroutine is added. AD5 H7 and LIB-T1 are kept exactly, with no 30 s window. | ADR-0005 amendment 2; ADR-0006 (accounting); architecture AD1 q7, AD3 §7, AD5 H2/H7, AD6 §7 (R-A11) | §4.1, §4.4, §4.5, §4.6 (connection registry), §4.7, §4.8, §4.16 SD15–SD18, §5.2, §5.3, §5.11, §6 (LIB-T1) |

### 9.2 Remaining open questions

**None.** OQ-7 and OQ-8 were decided on 2026-11-28 (§9.1). No contradiction or missing decision is known.

### 9.3 OQ-8 decision record: strict socket bound C

**Decided (owner, 2026-11-28): the slot semaphore is adopted** and specified in §4.6 "Connection registry". This section keeps the evidence from ticket 02 (F4, F6, F7).

**Problem.** `MaxConnsPerHost = C` is not a strict socket bound.
- Go frees a connection's per-host slot **before** its socket is closed (`closeLocked`, 1.26.11 and 1.27.4):
  - on HTTP/1, just before `conn.Close()`, a brief overlap;
  - on HTTP/2, when the connection is retired, while the HTTP/2 connection closes its socket itself, later.
- Measured without a cap: up to 2C open sockets with a stream-limited HTTP/2 receiver.
- **2C is an observation, not a bound, and is not documented as one.** LIB-N4 held in every run, but no strict bound is proven without further mechanism.

**Prototype** (scratchpad `f6_test.go`; no goroutine, no timer; now specified in §4.6):
- **Slots:** a channel of capacity **exactly C** holds one token per **reservation** (an in-flight underlying dial) or per **tracked connection**.
- **Dial path:**
  1. Refuse if the registry is closing.
  2. Acquire a token with `select` on four events:
     - a free slot;
     - net/http's dial context;
     - the **attempt context**;
     - the registry's closing channel.
  3. Re-check `closing` under the mutex. If it is set, return the token and refuse.
  4. Record the reservation and dial outside the mutex.
  5. **On success,** transfer the reservation to the tracked connection. **On failure,** release the token. **A late success** (closing began meanwhile) closes its socket, then releases.
- **Attempt context.** net/http derives its dial context with `context.WithoutCancel(req.Context())`, so it never ends with the request (verified in 1.26.11 and 1.27.4). The request context therefore carries the attempt context as an internal value (`context.WithValue(attemptCtx, attemptCtxKey{}, attemptCtx)`; values survive `WithoutCancel`), and the slot wait selects on its `Done()`. This is internal; the public API is unchanged.
- **`trackedConn.Close`:** close the underlying socket first, then deregister and release the token, inside `sync.Once`.
- **Shutdown order** (as specified for the spike):
  1. Under the mutex, `open → closing` and close the closing channel.
  2. That wakes and refuses waiting dials; new dials are refused.
  3. `Transport.CloseIdleConnections()`, **outside** the mutex.
  4. Cancel in-flight dials.
  5. Close the remaining tracked connections, outside the mutex.
  6. Wait until tracked connections, reservations and tokens are all zero.
  7. Shutdown completes.
  - This closing-first order is now the registry's only order (SD21). It supersedes the earlier F1 text, which called `CloseIdleConnections` first. Closing affects only dials, never `Close`.

**Why the bound is strict (by construction):**
- **Tokens:** a buffered channel of capacity C never holds more than C tokens.
- **Every socket comes from `DialContext`.** The transport has no `DialTLSContext`, and HTTP forward, `CONNECT` and SOCKS5 proxies all dial through `DialContext`.
- **One token per socket:**
  - Every underlying dial starts only while its caller holds a token.
  - A socket exists from the dial's return until its underlying `Close` returns.
  - Its token is released only **after** that `Close` returns, or after the dial failed without a socket.
- So sockets map one-to-one onto held tokens, and **sockets + in-flight reservations ≤ tokens ≤ C** at every instant, on HTTP/1, HTTP/2 and every proxy path.

**Liveness.** A slot wait ends when one of these happens:
- a token is released by an underlying `Close`;
- the attempt context ends, which is ≤ T after the attempt started;
- net/http cancels the dial;
- shutdown begins.

So every wait is bounded by T. The registry mutex is never held across a wait, a dial or a `Close`, so no lock cycle is possible.

**Measured** (Go 1.26.11 and 1.27.4, macOS arm64; `synctest`; 1 056 capped matrix runs per version, plus uncapped controls; matrix = C ∈ {1, 2, 4, 16} × {HTTP/1; TLS HTTP/2 with stream limits 1, 2, 100} × {healthy 50 ms handler, hanging handler}, 50–200 messages per worker):

| Property | Result (both versions) |
| --- | --- |
| Peak underlying open sockets | **exactly ≤ C in every run**: 1, 2, 4, 16. Uncapped controls reached 2 at C = 1, 6 at C = 4, and 25 at C = 16. |
| Peak sockets + in-flight reservations | ≤ C in every run. Peak reservations alone reached C (16 at C = 16). |
| Repeated HTTP/2 connection retirement (stream limits 1 and 2) | cap held; 0 violations |
| Proxy paths (HTTP `CONNECT` → HTTP/2 target; SOCKS5 → HTTP/1 and HTTP/2 targets; C = 1, 2, 4; target stream limit 1) | peak proxy sockets = C at most; 0 open after shutdown |
| Request deadlines while waiting for a slot | longest `RoundTrip` = T (5 s), never longer. Unit test: a waiter returns `DeadlineExceeded` at exactly its 1 s deadline, although the dial context was detached as in net/http. |
| Dials left waiting after the workload | 0 |
| Shutdown | wakes every waiting dial (`net.ErrClosed`). A late dial's socket is closed. 0 sockets, 0 reservations and 0 tokens afterwards. A dial after shutdown is refused without dialing. |
| Duplicate processing / accounting | 0 duplicates. delivered + category 2 = sent in every run. |
| Deadlocks, races | none: `-race`, 3 rounds per version; all bubbles exited |

**Throughput and deadline cost** (healthy receiver; fake-time completion of the same workload; mean category 2 over 10 runs):

| Case | Uncapped | Capped |
| --- | --- | --- |
| HTTP/1, any C | 2.5 s, 0 waits | identical |
| HTTP/2, stream limit ≥ C | 2.5 s | identical, 0 waits |
| HTTP/2, limit 2, C = 16 | 3.5 s; ≈ 17–23 / 800 category 2 | 3.5 s; ≈ 21–22 / 800 |
| HTTP/2, limit 1, C = 4 | 2.5–3.5 s; ≈ 5 / 200 | **7.45 s**; ≈ 6 / 200 |
| HTTP/2, limit 1, C = 16 | 3.5–4.4 s; ≈ 41–44 / 800 | **7.45–8.45 s**; ≈ 46–48 / 800 |

- **Why:** net/http ties a request that needs a new connection to its own dial. Streams that free up on existing HTTP/2 connections are not handed to it.
- **Effect:** when all C slots are held by connections at the receiver's stream limit, or by connections being retired, that request waits for a slot, up to T, and then fails as category 2. It was never sent, so it was **not processed**.
- **Scope:** the cost appears only when the receiver's effective stream limit is below C, exactly the case already covered by the OQ-7 guidance (configure C no higher than the limit).
- **Untested worst case:** a connection being retired might keep its slot until its own idle timeout (`IdleConnTimeout`, 30 s). That would stall new dials for longer runs of attempts. Each attempt is still bounded by T, so no deadline is ever broken.

**Retiring-connection slot lifetime** (F7, 2026-11-28; raw HTTP/2 receiver that never closes a socket itself; C ∈ {1, 2, 4}; normal and interrupted shutdown; 240 runs per version, plus `-race`):

| Retirement | New requests stop using it | Socket (slot) held after retirement, 1.26.11 | 1.27.4 |
| --- | --- | --- | --- |
| `GOAWAY` while idle | immediately | until `IdleConnTimeout`: **30 s** after last activity | closed immediately (≈ 0 s) |
| `GOAWAY` with an active stream | immediately | until that stream ends (its attempt deadline): 4 s after `GOAWAY`, 5 s in total | same |
| Stream-limit rejection | not retired; reused once the stream frees | normal use | same |
| Cancellation of the final active stream | not retired; reused | normal use | same |

- **Effect at C = 1**, Go 1.26.11, idle `GOAWAY`:
  - 11 consecutive requests that needed a new connection waited for their own 5 s deadline and failed as category 2. They were never sent.
  - The next request got the slot when the old socket closed at 30 s, after a 3 s wait.
  - At C = 2 and 4, the same scenario caused no failures.
- **Stream-limit, C = 1:** only the request already bound to its own dial failed at its deadline. Later requests reused the connection.
- **Shutdown:**
  - Interrupted: every waiter ended at the interrupt.
  - Normal and interrupted alike: shutdown took 0 s and left 0 sockets, 0 dials and 0 tokens.
- **Invariants and stability:**
  - no request exceeded its attempt deadline;
  - 0 slots released before the underlying `Close` returned;
  - peak sockets and peak sockets + reservations ≤ C in every run;
  - no race and no deadlock.
- **Maximum slot hold by a retired connection:** 30 s, the `IdleConnTimeout` closure.
- **Trade-off, accepted:** while k slots are held by retiring connections, only C − k new connections can open, and each affected request fails at its own deadline T. `IdleConnTimeout` (30 s) and T (5 s) are unchanged.

**Decision:** option (A) from the spike review was adopted. Option (B), no strict bound, and option (C), disabling HTTP/2, were rejected.

**Implementation-phase verifications:** S1–S4 are **done** (§5.6). The registry's per-entry size estimate (≤ 256 B) is confirmed by `BenchmarkRegistry_DialClose` in the implementing ticket.

## 10. Proposed Implementation Order

Each step is a candidate group for `/to-tickets`. Arrows show hard dependencies.

0. **Spikes S1–S4** (§5.6) on 1.26.x and 1.27.x. S1 gates step 3's in-memory TLS/HTTP/2 harness. S4 gates the oversized-header test only. _Done (ticket 02, completed 2026-11-28); findings F1 and F2 resolved in revision 3._
1. **Scaffolding:** `go.mod` (`go 1.26`), `.gitignore`, CI workflow with gofmt, vet, build, test, race, and the LANG-1/2/3 checks. → everything
2. **Library types and validation:** `errors.go`, `failure.go`, `config.go`, `New` validation only. Tests: LIB-H1, H2, H3 (partly), P2, P3, F6i, the AC9 text rules. → 3
3. **Library test harness (`memnet`, including in-memory TLS with the cloned-roots hook) + transport/attempt/drain/classification** (`transport.go`, `hooks.go`): owned `Transport` only, `RoundTrip`, credential-free target URL, explicit Basic auth, `Protocols` via setters, `MaxResponseHeaderBytes`. _Revision 3:_ one-shot request construction (`newAttemptRequest`), and `registry.go` with the C-slot semaphore, the attempt-context value (SD20) and the dial wrapper installed in `newTransport` (the closing-first closure is wired in step 5). Tests: LIB-F2, F4, F5, F6f, F6g, F6h, B1–B8, N4, `TestOversizedResponseHeaders`, `TestBasicAuthFromUserinfo_HTTPS`. Also, from §5.11: `TestNewAttemptRequest_OneShotBody`, `TestNil_EmptyBody`, the `TestNoReplay_*` and `TestTransportRetry_OnlyUnconsumedBody` tests (these need the raw HTTP/2 receiver), `TestHTTP2StreamLimit_UnconfirmedNeverDuplicated` (OQ-7), `TestHTTP1_ReusedConnPreWriteFailureIsCat2`, and the registry unit tests. → 4 (depends on S1, S4)
4. **Admission ledger + workers** (`client.go` Notify as `reserve` + `handoff` with `inProgress`/`handoffsDone`; `worker.go` with `onOutcome`). Tests: LIB-F3, F3a, F6a, F6b, F6c, F6d, F6e, N1, N2, N3, N5, P1, P4, NIL1–4, Q1–3, C1, C3. → 5
5. **Shutdown** (`shutdown.go`: Close with handoff/ctx select, priority ctx check, interrupt, last-worker finalisation, `CloseIdleConnections` followed by registry closure (rev. 3)). Tests: LIB-L1–L9, C2, T1, X2 (including `TestClose_InterruptsDuringPendingHandoff`), and from §5.11 `TestClose_NoPooledConnections` (revised), `TestClose_InterruptedHTTP2ClosesConnection`, `TestClose_RegistryEmptyBeforeReturn`, `TestClose_ProxyPaths` (its HTTPS cases need the in-memory TLS harness), `TestRegistry_NoGoroutineAdded`, `TestRegistry_ShutdownWakesSlotWaiters`, `TestRetiredConnection_SlotLifetime` and the revised `TestConnectionBound`. Then LIB-H3 in full.
6. **Library hardening and docs:** `doc.go` (including RoundTrip/redirect, Basic auth, and the header limit), silence tests (LIB-H4), panic child (LIB-X1), `ExampleNew` (LIB-F1), LIB-O1 doc test.
7. **`input`:** `LineReader` (pure; capacity-bounded `acc`; `PartialLineDiscarded`) and `Run`. Tests: EXE-F3, L1–L5, `TestLineReader_AssemblyCapacityBound`, `TestLineReader_ReadErrorDiscardsPartialLine`, plus unit tests for the reader side of B2. Can run in parallel with 2–6.
8. **`schedule`:** `FirstBoundaryAfter` and `Scheduler`. Tests: the EXE-T3 table. In parallel with 2–6.
9. **`report`:** records (including `PartialLineDiscarded`), `Handle`, `Offer`, writer, finalisation, rendering. Tests: EXE-R1 (U), R3, R4, R6 (U). Needs 4–5 for real `Failure` fixtures.
10. **`cli`:** `Parse`, usage. Tests: EXE-F5, C3–C6 (U).
11. **`app`:** event loop, credits, ticks, signals, grace, close helper, finish. Tests: EXE-F4, T1–T5, B1, B2, A2–A4, E2, E4, E5, F6, S1, S2, S4, S5, G1 (Us), L3, L4 (loop parts). → 12
12. **`main` / `run` + subprocess harness (with the child-only `subprocessHooks`) + E2E:** EXE-F1, F2, A1, E1, E3, S3, S6, G1–G3, G5, R1 (S), R2, R5, R6 (S), X1–X5, C1, and C2 (`TestSubprocess_HTTPSCredentialsRedacted`, `TestSubprocess_HTTPAuthorizationReachesReceiver`, `TestSubprocess_NoCredentialsInOutput`).
13. **`README.md`** (EXE-G4, LIB-O1 executable part, the T1 read-error note) and a final traceability audit: every test named in §6 and §5.10 exists and passes on all four CI cells.
