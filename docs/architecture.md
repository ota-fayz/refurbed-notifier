# Architecture: notifier (back01)

Status: **Architecture design complete** (2026-11-27). AD1–AD13 are agreed and **binding**, including the dated amendments listed below. `/to-spec` has completed. **Technical Specification revision 2** (`.scratch/notifier/spec.md`) has been drafted and is **awaiting final approval**. `/to-tickets` has **not** been run and is gated on that explicit approval.

**Amended 2026-11-27 during the technical-specification review** (`.scratch/notifier/spec.md` §9; reconciliation items R-A7–R-A9 in §5):
- AD5 H1/H3/H4/H6: `Transport.RoundTrip` without `http.Client`, explicit Basic auth, `MaxResponseHeaderBytes = 64 KiB`, `Transport.Protocols` via setters;
- AD6 §1/§7: the transport-level header bound;
- AD3 §1: the first close observes its context while handoffs finish.

**Amended 2026-11-28 after the toolchain spikes** (ticket 02 findings F1 and F2, decided by the owner; reconciliation items R-A10 and R-A11 in §5):
- AD5 H1: every request body is one-shot and non-replayable (F2; D3 clarified);
- AD5 H2/H7: a transport-owned **connection registry** wraps the dial seam and closes every remaining connection before `Close` returns (F1);
- AD5 D3 note: corrected for HTTP/2;
- AD6 §7: registry and in-flight-dial accounting; qualification of the socket bound (OQ-8).

**Further 2026-11-28 owner decision and spike** (R-A12; spec §9):
- **OQ-7 (decided):** HTTP/2 stream-limit refusals are accepted as category 2 (AD5 D3 note).
- **OQ-8 (decided; R-A13):** a context-aware slot semaphore of capacity exactly `C` in the connection registry enforces open sockets + in-flight dials ≤ C by construction (AD5 H3/H7). Registry shutdown is closing-first. Slot retention by retiring HTTP/2 connections is a recorded transport trade-off. 2C is not documented as a bound.

AD5 H7 and LIB-T1 are kept exactly. AD1's constraint of no application goroutine beyond the `C` workers is unchanged. No other decision changed.

Binding inputs: `docs/requirements.md` (D1–D29, 117 acceptance criteria, AC1–AC12), `GLOSSARY.md`, the assignment PDF.

---

## 1. System map and dependency direction (agreed: AD1–AD11)

```
module github.com/ota-fayz/refurbed-notifier   (go 1.26, standard library only)

cmd/notify/main.go ─ SIGPIPE sink (AD10 DR7) → run(...) → os.Exit(code)
cmd/notify/run.go  ─ composition: cli → notifier.New → app loop + reporter → exit code
   │
   ├─▶ internal/cli       flags, validation, help/usage, notifier.Config (D23)          ──▶ notifier (Config, defaults)
   ├─▶ internal/input     pure D21 parser + credit-driven stdin reader (AD7)             (no notifier import)
   ├─▶ internal/schedule  pure anchored-boundary function + one time.Timer (AD8)         (no notifier import)
   ├─▶ internal/report    bounded records, ErrorHandler, writer, summary (AD10)          ──▶ notifier (Failure, error types)
   └─▶ internal/app       single-owner event loop, signals, Close helper (AD7, AD9)       ──▶ consumer-defined Notify/Close interface
                                                                                              (satisfied by *notifier.Client)
                                                                                          ──▶ notifier (sentinels only: ErrQueueFull, ErrClosed,
                                                                                              ErrMessageTooLarge, ErrInterrupted)

notifier (module root, package notifier, one package)
   Config/New/validation (AD4, AD6) → admission ledger + work channel cap Q+C (AD2)
   → C fixed workers (AD1) → owned http.Transport via RoundTrip (no http.Client), bounded drain, classification (AD5)
   → caller's ErrorHandler on the worker (AD1, AD4) ; shared caller-driven shutdown (AD3)
   imports: standard library only.  Cannot import cmd/notify/... (Go internal rule, no reverse edge).
                                   │ HTTP POST
                                   ▼
                                Receiver
```

---

## 2. Agreed architecture decisions

### AD1: Fixed worker pool ([ADR-0001](adr/0001-fixed-worker-pool.md))

- `New` validates the **complete configuration before** starting any goroutine (AC5).
- After successful validation, the library starts **exactly `C` long-lived worker goroutines**.
- Admitted messages wait in a **bounded queue**. _(Capacity semantics refined by AD2 and D26: a single admission budget of `Q + C` unfinished messages, where `Q` is the additional waiting capacity while all `C` workers are occupied.)_
- Each worker processes **one message at a time**: it makes the HTTP attempt, classifies the outcome, and calls the caller-provided error handler **on that same worker goroutine** when required.
- **No additional goroutine** per message or per handler invocation. So **at most `C`** HTTP attempts or handler invocations are active at once (D2, AC4, LIB-F6d, LIB-N3).
- Close coordinates and **waits for all `C` workers to exit** before returning (D6, D7, LIB-H3).
- During an interrupted shutdown, queued messages receive *not attempted* outcomes **through the worker goroutines**, never through extra reporting goroutines.

**Qualifications**
1. This decision does not select the concrete queue data structure or the admission synchronisation mechanism.
2. A buffered channel of capacity `Q` alone does **not** automatically satisfy the exact `Q + C` admission requirement under every scheduling interleaving. The architecture must reserve worker and waiting capacity correctly, and **LIB-Q2 must hold independently of scheduler timing**.
3. The **waiting → attempt-start transition** must be precisely defined. A message removed from the queue whose HTTP attempt has not yet started must not disappear or be misclassified if shutdown interrupts at that boundary.
4. A worker whose in-flight request is cancelled by shutdown reports that delivery failure through its handler, then takes part in reporting the remaining queued messages as *not attempted*.
5. A blocked error handler occupies its worker (D2), and close waits for it (D6, D7).
6. Fixed idle workers are an **accepted resource cost** in exchange for simpler, predictable lifecycle management.
7. **Goroutine accounting** (clarified 2026-11-27):
   - The design guarantees **exactly `C` application worker goroutines** and **no** per-message or per-handler goroutines. `C` bounds concurrent attempts and handler invocations; it is **not** the process's total goroutine count.
   - `net/http.Transport` creates **internal connection goroutines** with their own lifecycle. Those aren't counted here. They end after the workers have finished and the library has closed the transport's idle connections (AD5 H7).
   - _Clarification (2026-11-28, R-A11):_ before `Close` returns, the connection registry (AD5 H7) closes every connection the transport still holds, so these goroutines lose their sockets and exit asynchronously. The registry runs on the last worker's exit path and adds **no goroutine**: no watcher, no timer.

**Rejected alternatives**
- **M2, goroutine per admitted message:** up to `Q + C` message goroutines, extra runtime and stack overhead, more complicated shutdown coordination, and less explicit queue ownership. (Not impossible under the requirements. The `(Q + C) × S` estimate covers payload bytes only, not goroutine stacks.)
- **M3, dispatcher + worker pool:** the dispatcher/intake handoff adds coordination complexity without enough benefit.

### AD2: Admission ledger + buffered channel, with a single `Q + C` budget ([ADR-0002](adr/0002-admission-ledger-and-channel-queue.md))

**1. Capacity semantics** (D26 as clarified during architecture, 2026-11-27)
- The total admission budget is **`Q + C` admitted-but-unfinished messages**.
- **`C`** = worker execution slots. **`Q`** = additional waiting capacity **while all `C` workers are occupied**.
- A message admitted while a worker is idle may temporarily stay in the channel before that worker is scheduled, so the **physical channel length may temporarily exceed `Q`**. `Q` is **not** a strict instantaneous upper bound on queue length.
- With all `C` workers occupied, at most `Q` additional messages can be admitted and waiting. **LIB-Q2 stays exact**: with all `C` attempts held open, exactly `Q` additional messages are admitted and the next call is refused.
- The retained-payload bound stays **`(Q + C) × S`**.

**2. Admission ledger** (mutex-protected) accounts for:
- the number of admitted-but-unfinished messages (`unfinished`);
- Notify reservations whose payload copy and channel handoff are not yet complete (`inProgress`);
- whether admission is still open, or shutdown has begun.

Field names, and whether `inProgress` is waited on with a `WaitGroup` or a condition variable, are implementation details.

**3. Notify sequence**
1. Reject an oversized payload (`len > S`) **before** allocating any snapshot. No lock needed.
2. Lock the admission mutex.
3. Closing or interrupted → *client closed*.
4. `unfinished == Q + C` → *queue full*.
5. `unfinished++`, `inProgress++`. **This reservation is Notify's admission linearisation point.**
6. Unlock.
7. Copy the caller's payload into the library-owned snapshot.
8. Send the snapshot to the buffered channel.
9. Mark the reservation complete (`inProgress--`).
10. Return nil.

**Why the send never blocks** (channel capacity = `Q + C`):
- From its reservation until its terminal outcome completes, every admitted message is counted in `unfinished`.
- A message enters the buffer only after its reservation, and leaves it (received by a worker) before its outcome completes.
- Therefore **(messages in the buffer) + (reservations not yet sent) ≤ `unfinished` ≤ `Q + C` = capacity**.
- So when a reserved Notify sends, at most `capacity − 1` buffer slots are occupied by others, and its send finds a free slot.

**The mutex is never held** while copying payloads, sending HTTP requests, invoking handlers, or waiting.

**4. Close's admission boundary**
- Close's admission linearisation point is setting **closing** under the same mutex. Every later Notify is refused with *client closed*.
- Reservations made before that point are already admitted and must finish their channel handoff.
- Close waits for `inProgress` to reach zero **before** closing the work channel. No send can happen after the channel is closed, so a send on a closed channel is impossible by construction.
- The shared shutdown and context semantics remain D6/D7. Coordination: AD3.

**5. Worker transition and outcome accounting**
- A worker receives a message from the channel.
- **Attempt-start boundary:** immediately before beginning the HTTP attempt, the worker checks whether a shutdown interruption is observable. _(Refined by AD3 §3: this check-and-mark is linearised under the AD2 mutex, the same mutex that serialises the draining → interrupting transition. An unsynchronised `ctx.Err()` check is not sufficient.)_
  - If it is, the message is **not attempted**: no request was started.
  - Otherwise the attempt **has started**. Any later cancellation is a **category-2 delivery failure**, even if the cancellation races with the physical network write.
- A message is always in exactly one place: reserved and being handed off, in the channel, owned by a worker before or after the boundary, or terminal. It is **never lost or counted twice**.
- `unfinished` is decremented **only after the terminal outcome is fully complete**, including the handler's return when one is called. This preserves the `C` concurrency bound and capacity accounting under slow handlers.

**6. Interrupted shutdown**
- After the work channel is closed, workers finish their current attempt or callback.
- The remaining queued messages are consumed and reported as **not attempted** by the existing `C` workers. No extra reporting goroutines.
- Close returns only after all workers and callbacks have completed (D7).

**7. Qualifications**
- The single-budget model is intentional. Physical queue length is **not** claimed to be at most `Q`.
- M2 (AD1) was rejected for operational complexity and goroutine overhead, not because it would violate the retained-payload estimate.
- Exact numeric defaults, and the choice between `WaitGroup` and `Cond`, are left to implementation review.
- **Configuration validation** must reject `Q + C` integer overflow and unsafe resource sizes. The channel buffer is allocated eagerly, so maximums for `Q`, `C`, and `S` are needed. Invalid configurations must never panic (D14, AC5).

**Rejected alternatives**
- **A, channels only:** send-on-closed-channel panic and check-then-act races; the fix converges on this design.
- **B, mutex + ring buffer + `Cond`:** a hand-written queue and wake-ups, and no `select` on a context.
- **Literal `Q` accounting:** scheduler-dependent admission.

### AD3: Caller-driven shared shutdown ([ADR-0003](adr/0003-caller-driven-shutdown.md))

**1. Shared lifecycle state machine** (one-way; every transition serialised under the AD2 admission mutex)

```
open ──first Close──▶ draining ──any participant's context ends──▶ interrupting
                         │                                             │
                         └──────── last worker exits ──────────────────┴──▶ finished(result)
```

- **The first close** starts the admission boundary (AD2 §4):
  - set closing under the mutex (`open → draining`);
  - wait for all in-progress Notify reservations to finish;
  - close the work channel **exactly once**.
  - _Clarification (2026-11-27, technical specification review, R-A9):_ the wait for in-progress reservations **observes the caller's own context**. If that context ends first, the first close interrupts at once (§2 below), then finishes the bounded wait and closes the work channel. Mechanism: a mutex-guarded `inProgress` counter and a close-once `handoffsDone` channel, closed under the mutex by whoever first sees "not open and no handoff in progress". This resolves the AD2/AD3 "WaitGroup vs Cond" item, and adds no goroutine.
- **Later close calls** join the same shutdown.

**2. Shared interruption**
- Every close caller **observes its own context**.
- **Any** participating caller whose context ends can request the interrupt.
- The interrupt is **idempotent and one-way**. The `draining → interrupting` transition and the cancellation decision are serialised under the shared mutex.
- The interrupt **cancels the one client-lifetime context**, which cancels every active HTTP request.
- A later close **cannot restart or change** the shutdown.
- If the state is already **finished**, close **immediately returns the stored result**, whether or not its own context is cancelled.

**3. Attempt-start boundary, linearised** (refines AD2 §5)
- A worker's `waiting → attempt started` transition is linearised under the **same mutex** that protects `draining → interrupting`. An unsynchronised `ctx.Err()` check alone is not sufficient.
- **The worker gets the mutex first:** it marks the attempt as started. A later interrupt cancels it, and that is a **category-2 delivery failure**.
- **The shutdown gets the mutex first** (state is interrupting): the worker reports the message as **not attempted** and does **not** start the HTTP request.
- The mutex is **released before** network I/O and handler invocation.
- Result: **exactly one terminal outcome per admitted message**, with no gap and no double counting.

**4. Worker completion and the shared result**
- Workers keep consuming the closed work channel until every queued message has its terminal outcome. During an interrupt, queued messages are reported as **not attempted** through the existing `C` worker slots. No extra reporting goroutines.
- Every active handler must finish before shutdown counts as complete.
- **The final worker's exit path** fixes the shared result **exactly once** (*completed* if no interrupt was registered before it, otherwise *interrupted*), publishes it, and **closes the shared `done` channel**. That wakes every close caller with the same result.
- Close **cannot return** before all worker work and callbacks are finished. Every late close returns the **same immutable result**.

**5. Timing and race semantics**
- A shorter participating context interrupts the shutdown **regardless of which close started first** (LIB-L7).
- **The final worker's exit and a context cancellation may race.** The winner is whichever acquires the shared mutex first. This is a linearisation order, not a wall-clock order:
  - completion first → result *completed*, and the later cancellation is a **no-op**;
  - interrupt first → result *interrupted*, even if no message was actually affected.
- A cancelled context seen after **finished** is a no-op.
- **D7 caveat preserved:** a blocked handler delays close, even after an interrupt.

**6. Context ownership**
- **One client-lifetime context** is created in `New`.
- **Each HTTP attempt** uses a child context carrying the configured D5 per-attempt timeout.
- An **interrupted** shutdown cancels the client-lifetime context. After a **completed** shutdown it is also cancelled, to release resources.
- **No** permanent goroutine per close caller to watch contexts. Each caller waits in its own call (`select` on `done` vs. its context).

**7. Scope**
- **Goroutines:** the shutdown uses **no application goroutines beyond the `C` workers** (AD1 qualification 7). `net/http.Transport`'s internal connection goroutines are outside that count and end after AD5 H7's idle-connection close and connection-registry closure (amended 2026-11-28). The registry closure runs in the last worker's exit path.
- Close's public return type and result shape: next decision (API).
- Counter names, `WaitGroup` vs. manual worker-completion accounting, and condition-variable details are implementation choices.

**Failure modes, documented and not prevented** (from the requirements):
- A blocked handler → close never returns (D6.7).
- A handler calling close on its own client → deadlock (D2.5); Go has no goroutine IDs to detect it.
- A handler panic → the process terminates (D14).

**Rejected alternatives**
- **X2, dedicated coordinator goroutine:** a message protocol and an extra goroutine with its own shutdown problem.
- **X3, monitor goroutine (`WaitGroup` → `done`):** an extra lifetime goroutine without removing the mutex-ordered result logic.
- **An unsynchronised `ctx.Err()` attempt-start check:** leaves a gap in the one-terminal-outcome guarantee.

### AD4: Public library API ([ADR-0004](adr/0004-public-library-api.md))

**P1: Construction:** `New(cfg Config) (*Client, error)`
- `Config` is a public struct with these fields:
  - URL;
  - the **mandatory** error handler;
  - request timeout;
  - maximum concurrency `C`;
  - queue capacity `Q`;
  - maximum message size `S`;
  - Content-Type.
- **Zero values** select documented defaults for the numeric settings and for Content-Type (D5, D9, D10, D11, D26). **Negative** numeric values are rejected.
- The documented defaults are **exported constants**.
- Every construction error **wraps `ErrInvalidConfig`** (P7).
- All validation happens **before** starting workers or acquiring resources (AC5, AD1).

**P2: Notify:** `func (c *Client) Notify(message []byte) error`
- **No context argument.** Network cancellation is kept separate from admission (D5).
- One message per call (D12).
- nil means **admitted**. Otherwise it returns one of the three admission sentinels (P3).

**P3: Admission errors:** the exported sentinels **`ErrQueueFull`**, **`ErrClosed`**, **`ErrMessageTooLarge`**, all matched with `errors.Is`.

**P4: Error handler and `Failure`:** `type ErrorHandler func(Failure)`
- `Failure` is a **public struct with unexported fields** and **exported accessors**, e.g. `Message() []byte` and `Cause() error`.
  - Future accessors and internal fields can be added without breaking callers.
  - Callers can't construct one with positional literals or depend on its internals.
- `Message()` returns the **library-owned snapshot**. Per D10/D12, the library no longer uses it after handing it to the handler, and the handler may keep or modify it.
- **No correlation ID** (D12).

**P5: Failure causes**
1. **`HTTPStatusError`**: a non-2xx response (category 1). Exposes the **exact status code**.
2. **`TransportError`**: no valid HTTP response (category 2). **Wraps the underlying cause** and implements `Unwrap`.
3. **`ErrNotAttempted`**: a distinct sentinel for messages admitted but never attempted during an interrupted shutdown. **Never** mistaken for a delivery failure (D6.4).
- `errors.As` works for both structured types. `errors.Is` works for `ErrNotAttempted` and for wrapped `context` and `net` causes.
- Exact fields and `Error()` formatting are deferred to the transport and redaction decision (AD5). All application-generated diagnostics obey **AC9**.

**P6: Close:** `func (c *Client) Close(ctx context.Context) error`
- **nil** means the shared drain **completed**.
- An interrupted shutdown returns an error matching the exported **`ErrInterrupted`** sentinel. It **also wraps the context error that first triggered the shared interruption**, so `errors.Is` matches both `ErrInterrupted` and the triggering `context.Canceled` or `context.DeadlineExceeded`.
- **Every** close caller, including late ones, receives the **same stored result**. The result is **not** derived from each caller's own context.
- If shutdown has already reached *finished* before a later caller's cancellation wins the state-machine ordering, close returns the stored result **immediately** (AD3).
- **D7 preserved:** close may return after its context's deadline if a handler is still running.
- **`Close(nil)`** (D14, LIB-X2; added 2026-11-27):
  - returns a **non-nil ordinary error** (no new public sentinel; it wraps neither `ErrInterrupted` nor `ErrInvalidConfig`);
  - **neither starts nor interrupts** shutdown, and leaves the client state unchanged, even after shutdown has finished;
  - **never panics**.

**P7: Construction errors**
- Every invalid-configuration error **wraps `ErrInvalidConfig`**, with a **field-specific explanation**.
- The executable maps them to **exit 2** with `errors.Is(err, ErrInvalidConfig)` (D20).
- Construction errors must not echo URL credentials (AC9; details in AD5).

**P8: Admission-error precedence** (R-A5, 2026-11-27; documented on `Notify`; LIB-F3a)
1. If `len(message) > MaxMessageSize` → **`ErrMessageTooLarge`**, whatever the client state or queue capacity.
2. Otherwise, if the client is **not open** → **`ErrClosed`**.
3. Otherwise, if the **admission budget** Q + C is full → **`ErrQueueFull`**.
4. Otherwise reserve admission capacity, copy the payload, hand it off, and return **nil** (AD2 §3).
- **Why the size check comes first:** it happens **before** acquiring the admission mutex. MaxMessageSize is immutable after construction, and the check allocates nothing.

**Rejected alternatives**
- Functional options or a builder.
- A bare `func(payload []byte, err error)` handler.
- A single delivery-error type with a category field, or one type for all outcomes.
- `Close(ctx) (Result, error)` with counts.
- Free-form construction errors.

### AD5: HTTP transport and response handling ([ADR-0005](adr/0005-http-transport-and-response-handling.md))

**H1: Transport ownership** _(amended 2026-11-27, R-A7: previously "`http.Client` and `http.Transport`")_
- The library **constructs and owns** its own `http.Transport` and calls **`Transport.RoundTrip` directly**. No `http.Client` is used.
- URL userinfo is removed from the request URL and sent as an explicit, precomputed `Authorization: Basic …` header. This mirrors `http.Client`'s rule (set when userinfo is present; the password is empty if absent), which `RoundTrip` alone doesn't apply.
- There is **no public injection** of arbitrary clients or RoundTrippers.
- The library keeps control over redirects, connection bounds, timeout behaviour, and lifecycle.
- **Request body** _(amended 2026-11-28, R-A10, ticket 02 F2; D3 clarification)_: every request has a **one-shot, non-replayable** body, empty messages included.
  - Construction: `Body = io.NopCloser(bytes.NewReader(msg))`, `ContentLength = int64(len(msg))`, `GetBody = nil`. Never `http.NoBody`.
  - Once any body byte has been read, the transport can't send the request again. Only pre-send retries that Go can prove safe remain: connection unusable before the request was committed, and no body byte read.
  - An empty message keeps a non-nil body with `ContentLength == 0`. Go then treats the length as unknown, so HTTP/1 may use chunked framing with an empty body, and HTTP/2 sends an empty body. Either way the receiver sees **zero payload bytes**. `Content-Length: 0` is not promised (LIB-NIL2 already allows "an equivalent empty body").
  - This bounds what is sent (at most one request per admitted message). It is **not** an exactly-once guarantee (D3).

**H2: Test seam**
- An **unexported `DialContext` seam**, exposed only to the package's own tests through an `export_test.go` helper where necessary. The production public API (AD4) is unchanged.
- `synctest`-compatible tests use an **in-memory HTTP receiver over in-memory connections**, and they exercise the **real production Transport configuration**, not a mock RoundTripper.
- **Early implementation spike (required):** verify `net.Pipe`-style connections + `net/http` + TLS/HTTP2 where applicable + `testing/synctest`, on Go 1.26 and 1.27. ~~Not yet verified.~~ **Verified 2026-11-27** on Go 1.26.11 and 1.27.4 (ticket 02 S1). No fallback is needed.
- _(Amended 2026-11-28, R-A11.)_ Whichever dialer is in effect (the production `net.Dialer` or the test hook) is **wrapped by the connection registry** (H7). Tests therefore exercise the registry too.

**H3: Redirects and connection limits**
- _(Amended 2026-11-27, R-A7.)_ `Transport.RoundTrip` has **no redirect logic**. Every 3xx is returned as a response, its `Location` header is never parsed, and it is classified as an ordinary **category-1** non-2xx response with its exact status code. **No redirected request is ever issued.** _Previously:_ `http.Client.CheckRedirect` returned `http.ErrUseLastResponse`. That was superseded because `http.Client.Do` parses `Location` for 301/302/303/307/308 **before** consulting `CheckRedirect`, so an unparsable `Location` turned a 3xx into an error (category 2), contradicting D4/LIB-F6f (verified in Go 1.26.11 `client.go`).
- Every response body, 3xx included, is processed and closed (H5).
- Transport settings:
  - `MaxConnsPerHost = C`. This limits **dialing + active + idle** connections to the host, and extra requests wait for a connection.
  - `MaxIdleConnsPerHost = C`.
  - `MaxIdleConns = C`.
  - a finite `IdleConnTimeout`, with the value set in the defaults decision.
  - `MaxResponseHeaderBytes = 64 KiB` _(added 2026-11-27, R-A8)_. Larger response headers fail the attempt (category 2). It replaces Go's 10 MiB default. It is a transport-level bound and is accounted separately from notifier-owned buffers (AD6 §7).
- `Q` and `C` remain distinct *application-level* admission and execution limits (AD2). The transport limits bound **sockets** (LIB-N4). In-flight requests are bounded independently by the `C` workers (LIB-N3, AD1).
- _Socket-bound qualification (found 2026-11-28 while sizing the connection registry; **OQ-8**, decided 2026-11-28, R-A13):_
  - On HTTP/2, Go's transport releases a connection's `MaxConnsPerHost` slot when it retires that connection from its pool (for example, when the receiver's concurrent-stream limit is reached). The HTTP/2 connection then closes its socket **itself**, possibly later (Go 1.26.11 and 1.27.4 `transport.go`, `closeLocked`: "HTTP/2 closes its connection itself").
  - So open HTTP/2 sockets can **exceed `C`** for a while.
    - Measured against Go's HTTP/2 server with a concurrent-stream limit of 1: up to **2C** open sockets (8 at C = 4, 32 at C = 16), on both versions.
    - The peak didn't grow with N: it was the same for 4× more messages.
    - With a stream limit of at least `C` it never exceeded `C`.
  - LIB-N4 (a finite bound that doesn't grow with N) held in every run. Without further mechanism, however, **no strict bound is guaranteed**:
    - On HTTP/2 the excess is measurable.
    - On HTTP/1, `closeLocked` also frees the slot just **before** `conn.Close()`, so a new dial can overlap the old socket's close for a brief window.
    - The observed 2C is **not** a bound and is not documented as one.
  - **OQ-8 decision (owner, 2026-11-28; R-A13): strict C.** A context-aware slot semaphore of capacity exactly `C` is part of the connection registry (H7).
    - **Mechanism:**
      - a slot is reserved before every underlying dial, transferred to the tracked connection, and released only after the underlying `Close` returns;
      - the wait observes the attempt context, the dial context and shutdown;
      - there is no watcher goroutine.
    - **Guarantee:** **open sockets + in-flight dials ≤ C** by construction, on HTTP/1, HTTP/2 and every proxy path. LIB-N4 is thereby met by construction.
    - **Measured:** 0 violations, on both Go versions.
    - **Throughput cost:** on HTTP/2 receivers whose stream limit is below `C`, some attempts wait for a slot until their own deadline T, then fail as category 2, unsent.
    - **Transport trade-off, slot retention** (F7): a connection that net/http has stopped using keeps its slot until its socket closes.
      - On Go 1.26.11, an HTTP/2 connection that receives `GOAWAY` while idle stays open until `IdleConnTimeout`, **30 s** after its last activity. On 1.27.4 it closes immediately.
      - With `GOAWAY` on an active stream, the socket closes when that stream ends (≤ its attempt deadline).
      - At C = 1 on 1.26.11, every request needing a new connection during that window failed at its own deadline: 11 consecutive requests, never sent.
      - At C ≥ 2 the same scenario caused no failure.
      - No request ever exceeded its attempt deadline. `IdleConnTimeout` and T are unchanged.
    - Evidence: spec §9.3, ticket 02.
- **Proxy:** `ProxyFromEnvironment`.
- **Protocols:** HTTP/1.1, plus HTTP/2 for `https`. HTTP/2 is enabled **explicitly**, because the custom `DialContext` hook otherwise disables the transport's automatic HTTP/2. _Resolved by the technical specification (SD2):_ `Transport.Protocols`, built with `new(http.Protocols)`, `SetHTTP1(true)`, and `SetHTTP2(true)`.

**H4: Attempt timeout**
- The D5 timeout is applied **only through the attempt context**. No `http.Client` (and so no `http.Client.Timeout`) exists, and no Transport-level timeouts are set.
- Each attempt context is derived from the **client-lifetime context** (AD3 §6), with the configured per-attempt timeout.
- The deadline covers connection acquisition, dialing, TLS, writing the request, response headers, and **application-level response-body reading**.
- The **error handler runs after the attempt context has ended**, so handler time is not counted against the timeout.
- Shutdown cancellation causes are preserved via `context.Cause`.

**H5: Bounded response-body handling and classification**
- The response body is **never retained or exposed**.
- The body is read up to a **finite, application-level drain limit `L`** (independent of the status), and then **always closed**.
- **Classification:**

| What happened while reading the body | Outcome |
| --- | --- |
| **EOF within `L`** | 2xx → **delivered**; non-2xx → **category 1**, with its exact status code |
| **`L` bytes consumed** | stop reading, classify by status as above, then close |
| **Read failure before EOF or `L`** (reset, truncation, timeout, cancellation) | **category 2**, even if headers and a status code were already received |

- A large, endless, or slow-trickling response can't make body processing unbounded: it's bounded by `L` and by the attempt deadline.
- **Drain buffer** (fixed during final review, 2026-11-27):
  - Each of the `C` workers **owns one fixed 8 KiB response-drain scratch buffer**, allocated once and **reused** across its sequential attempts.
  - Draining is an **explicit read loop** into that buffer that stops at EOF, at `L` bytes, or at a read error. The classification above is unchanged.
  - **`io.Discard` / `io.Copy` is not used for draining.** Their internal `sync.Pool` is a dynamically sized cache, so it can't give a strict bound.
  - **No** extra buffer or goroutine per response. So the drain scratch is **≤ C × 8 KiB** (AD6 §7).
- **Go-version qualification:**
  - Go 1.27's transport is reported to do its own **bounded asynchronous cleanup drain** after an HTTP/1 body is closed (documented as up to 256 KB or 50 ms; still to be verified). So an early `Body.Close` **doesn't guarantee** the connection is discarded, and it may be reused.
  - We **don't promise** that an over-limit response destroys the connection.
  - Our explicit read bound `L` is distinct from the transport's version-specific cleanup.
  - Behaviour is verified on **both** supported branches (1.26, 1.27), and the combined handling must stay bounded under both.
  - _Verified 2026-11-27 (ticket 02 S2):_ Go 1.27.4 has `maxPostCloseReadBytes = 256 << 10` and `maxPostCloseReadTime = 50 ms`. Go 1.26.11 always discards a connection whose body was closed early. _Since 2026-11-28 (R-A11)_, a connection still draining at shutdown is closed by the connection registry (H7), so this drain never outlives `Close`.
- **Requirements reconciled** (`docs/requirements.md`): D4 clarification ("valid response"), LIB-F6f refined, LIB-B1–B8 added.

**D3 note: transport-level retries** (verified against go1.25.5 `net/http/transport.go`, `shouldRetryRequest`; to re-check on 1.26/1.27)
- The notifier **never sends** `Idempotency-Key` or `X-Idempotency-Key`. Its plain POST is therefore **not** eligible for the transport's idempotent-request retry path, i.e. **no retry after any request bytes were written**.
- _Correction to the wording proposed in review:_ "GetBody alone is insufficient" holds only for that path. Separately, the transport **may resend a POST** when a **reused** connection failed **before any byte was written** (`nothingWrittenError`), provided the body is empty or has `GetBody`, which it does for in-memory bodies. The receiver can't have seen the first try.
- D3's "**one application-level attempt per admitted message**" is preserved.
- _Amended 2026-11-28 (R-A10, ticket 02 S3 and F2). The text above is kept as history; it holds for HTTP/1 only._
  - **HTTP/1** (`shouldRetryRequest`, `isReplayable`, `rewindBody`, identical in 1.26.11 and 1.27.4): with a replayable body, the only resends are safe pre-write ones.
  - **HTTP/2 has its own rule**, which the text above missed. With a replayable body, Go 1.26 and 1.27 resend after `REFUSED_STREAM` and `GOAWAY`. Go 1.26 also resends after `RST_STREAM(PROTOCOL_ERROR)` once the receiver has read the whole request, without limit.
  - **Resolution:** H1's non-replayable body. With `GetBody == nil`, neither layer can resend once a body byte has been read: HTTP/2 refuses with "cannot retry … after Request.Body was written", and HTTP/1 `rewindBody` returns `errCannotRewind`.
  - **What remains** are retries where the request wasn't committed to a connection and no body byte was read: HTTP/2 `errClientConnUnusable`, and `http2isNoCachedConnError` at the transport level, guarded by `rewindBody`.
  - **What is lost:**
    - the HTTP/1 reused-connection `nothingWrittenError` resend (it needs `GetBody` or a known zero length), which now surfaces as category 2;
    - the HTTP/2 `REFUSED_STREAM`/`GOAWAY` resends.
  - _OQ-7 decision (owner, 2026-11-28; R-A12):_ the loss of those resends is **accepted**.
    - A receiver with a low effective concurrent-stream limit may refuse requests before processing them. Such refusals may surface as **category 2**, because the library can't always tell them apart reliably from other transport errors.
    - There is no automatic retry, and delivery is reported as **unconfirmed**.
    - Generic category 2 is **not** described as safe to resubmit: it can also follow processing (a timeout or a reset after the receiver handled the POST).
    - Guidance, not a guarantee: configure `C` no higher than a known effective stream limit, where practical.

**H6: Safe error types and credential redaction**
- **`HTTPStatusError`** exposes the status code. Its `Error()` string contains **only** the status code and standard status text: no URL, headers, or body.
- **`TransportError`** wraps a **safe underlying cause** and implements `Unwrap`.
- On a `*url.Error`, the outer `url.Error` is **not retained** in the public cause chain, because it contains the full URL. Its **safe inner cause** is kept, so `errors.Is` / `errors.As` still work for `net` and `context` errors. _(Since R-A7, `Transport.RoundTrip` doesn't produce `*url.Error`, so this rule is defensive. The request URL also carries no userinfo.)_
- When the cancellation came from a **shutdown interrupt**, the cause chain also includes the client-lifetime context's **cancel cause**, so `errors.Is(cause, ErrInterrupted)` identifies it.
- **No URL, credentials, or query parameters** in any error text.
- Construction errors identify the **field and reason** without echoing the submitted URL (AD4 P7).
- Exact struct fields and formatting are settled at implementation review.

**H7: Transport lifecycle**
- After all `C` workers and their callbacks have completed (AD3 *finished*), call **`Transport.CloseIdleConnections`**. The transport is never closed while an attempt is still active.
- Verify that **no idle pooled connection remains** after shutdown, on both supported Go versions. The validation must allow for the transport's asynchronous body cleanup (LIB-T1).
- _Amended 2026-11-28 (R-A11, ticket 02 F1): the connection registry._ The guarantee above is unchanged. The mechanism is extended, because `CloseIdleConnections` alone leaves an HTTP/2 connection with a just-cancelled stream open until `IdleConnTimeout` (30 s). That happens because `closeIfIdle` skips a connection while `len(cc.streams) > 0`, and stream cleanup is asynchronous.
  - **Ownership and tracking:**
    - The transport's `DialContext` is a registry wrapper around the production dialer or test hook. Every returned `net.Conn` is wrapped and tracked.
    - The registry, guarded by its own mutex, holds the tracked connections and the in-flight `DialContext` calls. Each in-flight dial gets a registry-owned cancel function.
    - _(R-A13)_ The C-slot semaphore (H3, OQ-8): every dial reserves a slot first, and every tracked connection holds its slot until its underlying `Close` returns.
  - **Lifecycle:** one-way `open → closing`. Once closing begins:
    - new dials are refused without dialing;
    - a dial that returns afterwards closes its connection at once and returns an error to the transport.
  - **Closure** (**closing-first**; amended 2026-11-28, R-A13), run on the last worker's exit path once every worker and handler has completed, before `done` is closed:
    1. under the registry mutex, `open → closing`;
    2. waiting and new dials are woken and refused;
    3. `Transport.CloseIdleConnections` **outside** the mutex, so net/http closes idle connections gracefully (the slots this frees can't start a dial);
    4. cancel every in-flight dial;
    5. close every remaining tracked connection outside the mutex;
    6. wait until tracked connections, in-flight dials and slot tokens are all zero.

    Only then does `Close` return. _(The first 2026-11-28 text called `CloseIdleConnections` before closing. That order is superseded.)_
  - **Concurrency:**
    - Connections are closed **outside** the registry mutex.
    - `trackedConn.Close` is idempotent and safe under concurrent calls: the underlying `Close` runs once, and the connection leaves the registry and releases its slot only after the underlying close returns.
    - There is **no watcher goroutine** and no timer (AD1, AD3 §6).
  - **Closure style:** connections still active at closure are closed abortively, with no TLS `close_notify`. Idle connections were already closed through the transport in step 3.
  - **Bounds:** the settle wait is bounded by the dialer's reaction to cancellation. TLS and proxy handshakes run on tracked connections, which step 5 closes. Resource accounting is in AD6 §7.
  - **Result:** LIB-T1 holds on HTTP/1, TLS and HTTP/2, with no post-`Close` cleanup window. The registry also closes a Go 1.27 post-close drain directly. With the registry, LIB-T1's bounded-wait allowance is not needed at all, although it stays in the criterion.

**Deferred to the defaults decision:** `L`, `IdleConnTimeout`, and the request-timeout default.

**Rejected alternatives:**
- public client / RoundTripper / `DialContext` injection;
- `http.Client.Timeout`;
- `http.Client` with `CheckRedirect` → `ErrUseLastResponse` (superseded 2026-11-27, R-A7; see H3);
- Go's default 10 MiB response-header limit (superseded 2026-11-27, R-A8);
- "2xx headers = delivered";
- keeping `*url.Error`, or redacting only the userinfo;
- _(2026-11-28, R-A10)_ a replayable request body (`GetBody`, `http.NoBody` for empty messages): lets Go 1.26 resend a fully-read POST without limit on HTTP/2;
- _(2026-11-28, R-A11)_ accepting HTTP/2 connections that outlive `Close` by up to `IdleConnTimeout` (a 30 s post-`Close` cleanup window): weakens AD5 H7 / LIB-T1;
- _(2026-11-28, R-A11)_ retrying `CloseIdleConnections` after a delay, or a watcher/timer goroutine: adds `Close` latency or a goroutine (AD1);
- _(2026-11-28, R-A11)_ disabling HTTP/2: reverses SD2 and drops HTTP/2 receivers.

### AD6: Resource defaults and validation bounds ([ADR-0006](adr/0006-resource-defaults-and-bounds.md))

**1. Defaults**

| Owner | Parameter | Default | Exposure |
| --- | --- | --- | --- |
| Library | **C**: maximum concurrency | **16** | exported constant (AD4 P1) |
| Library | **Q**: additional waiting capacity (AD2) | **1 024** | exported constant |
| Library | **S**: maximum message size | **64 KiB** | exported constant |
| Library | **T**: per-attempt timeout | **5 s** | exported constant |
| Library | Content-Type | `application/octet-stream` (D10) | exported constant |
| Library | **L**: application-level response drain limit (AD5 H5) | **64 KiB** | fixed, documented; not a `Config` field |
| Library | **IdleConnTimeout** (AD5 H3) | **30 s** | fixed, documented; not a `Config` field |
| Library | **MaxResponseHeaderBytes** (AD5 H3; added 2026-11-27, R-A8) | **64 KiB** | fixed, documented; not a `Config` field; transport-level bound (§7) |
| Library | response-drain scratch (AD5 H5) | **8 KiB per worker**, fixed, reused | internal |
| Executable | **G**: grace period (D18, D24) | **8 s** | executable default; not library API |
| Executable | **P**: pending-input byte budget | **max(1 MiB, S + 64 B)** | derived from S (§3) |
| Executable | per-line accounting overhead | **64 B** | internal |
| Executable | **R**: reader read-ahead buffer (fixed; added during final review) | **64 KiB**, independent of S | internal |
| Diagnostics | **D**: detail queue capacity | **2 048 entries** | internal |
| Diagnostics | **E**: payload excerpt | **≤ 64 input bytes**, rendered as ≤ 256 escaped characters | internal |
| Diagnostics | cause excerpt | **≤ 512 bytes** | internal |
| Diagnostics | serialised detail record | **≤ 1 KiB** | internal |
| Diagnostics | **F**: final detail-flush budget (added by AD10) | **1 s**, best effort, not a write timeout | internal |

Exported constants cover the **configurable** library defaults (AD4 P1). L and IdleConnTimeout are not configurable and are documented in the package documentation. Executable and diagnostic values are internal to the executable.

**2. Validation maximums** (checked in `New` before channel allocation or goroutine start, AC5, AD2 §7)
- **Scope of "before":** validation completes before any **long-lived** resource is created: the work channel, worker goroutines, the transport and its connections, the client-lifetime context. Ordinary temporary allocations needed to parse or report an invalid configuration (e.g. URL parsing, the error value) are allowed.
- **C ≤ 64.**
- **Q ≤ 1 048 576.**
- **S ≤ 64 MiB.**
- **(Q + C) × S ≤ 1 GiB.**
- Q + C and the product are computed with **overflow-safe arithmetic**.
- Any violation → **`ErrInvalidConfig`** (CLI exit 2), with no panic (D14).
- **The product cap often binds first:** with S = 64 MiB only Q + C ≤ 16 is valid; with the default S, Q ≤ 16 368 at C = 16. It bounds **retained payload bytes**, not total process memory, and doesn't guarantee fitting any particular container memory limit.
- **FD limits** depend on the process: they can be inherited or overridden by the launcher, the service manager, or the container. C = 16 is the conservative default and C ≤ 64 the module's hard maximum, **not** a universal guarantee against an unusually low external FD limit.

**3. Pending-input budget** (AC11 correction)
- **P = max(1 MiB, S + 64 B).** Each complete pending line is charged **payload length + 64 B**.
- So one maximum-size line always fits, including its overhead. With defaults, P = 1 MiB. With S = 64 MiB, P = 64 MiB + 64 B.
- The per-line charge closes the empty-line hole: 1 MiB holds at most **16 384** empty lines, or ≈ **6 393** lines of 100 B, or **15** maximum-size (64 KiB) lines.
- P does **not** need to hold Q + C maximum-size messages. It is an independently bounded input buffer that propagates backpressure (D15, D16).
- The reader's **in-progress line assembly / lookahead** is bounded separately by **S + 1 content bytes** (AC7) and is counted in the input-memory budget (§7).

**4. Diagnostic queue**
- **D = 2 048**, so one default failure burst of Q + C = 1 040 fits even before the writer has drained anything.
- Payload excerpt: ≤ 64 input bytes → ≤ 256 escaped characters. Cause excerpt ≤ 512 B. Each serialised record ≤ 1 KiB.
- So the queue retains **≤ ~2 MiB** of serialised detail.
- It remains **best effort**: larger user-configured bursts may still suppress details, with exact accounting (D19).

**5. Timeout and grace period**
- Defaults **T = 5 s**, **G = 8 s**. There is **no** validation rule T < G for user overrides: a caller may deliberately choose a shorter grace period that interrupts attempts.
- Default G = 8 s fits within Docker's default 10 s Linux-container stop window (leaving 2 s) and within Kubernetes' default 30 s termination grace period. **Those windows are configurable**, and the user must set G below their actual supervisor deadline (D24).
- **No promise** that all Q + C messages drain within G. (Q + C)/C × latency is an **expected healthy-receiver estimate**, not a worst-case guarantee.
- **D7 caveat preserved:** a blocking handler delays close beyond G.

**6. Idle connection timeout**
- **30 s**, below common default receiver idle timeouts (AWS ALB 60 s, nginx 75 s). Those server values are configurable too.
- **No** requirement that the tick interval I be below IdleConnTimeout. If I > 30 s, an idle connection may expire and the next tick opens a new one. That affects reuse only, not correctness.

**7. Combined resource budget** (bounded data held by notifier-owned code. Excludes the Go runtime, goroutine stacks, `net/http` transport-internal buffers and goroutines, TLS state, the transport's own version-specific body cleanup, and the OS pipe buffer)

| Component | Bound | Defaults | Hard maximum |
| --- | --- | --- | --- |
| Retained payload snapshots (library) | (Q + C) × S | 1 040 × 64 KiB = **65 MiB** | **1 GiB** (product cap) |
| Work-channel buffer (library) | (Q + C) × pointer size | ≈ **8 KiB** | ≈ **8 MiB** |
| Response drain (library) | ≤ L read per attempt into the worker's fixed scratch (below); nothing kept | read bound only | same |
| Pending input (executable) | P | **1 MiB** | **64 MiB + 64 B** |
| Line assembly / lookahead (executable) | S + 1 content bytes + terminator (≤ S + 2 B). The spec implements it as a capacity bound, `cap ≤ S + 1` (the terminator is never stored). | ≈ **64 KiB** | ≈ **64 MiB** |
| Reader read-ahead (executable) | R (fixed) | **64 KiB** | **64 KiB** |
| Diagnostic detail queue (executable) | D × 1 KiB | ≈ **2 MiB** | same (fixed) |
| Writer render buffer (executable) | one record | ≤ **1 KiB** | same |
| Response-drain scratch (library; one fixed 8 KiB buffer per worker, AD5 H5) | C × 8 KiB | **128 KiB** | **512 KiB** |
| Connection registry (library; AD5 H7; added 2026-11-28, R-A11): one entry per open socket (wrapper + map slot) plus one per in-flight dial (cancel function + its context) | entries × ≤ 256 B (an upper estimate on 64-bit platforms, to be confirmed by benchmark in the implementing ticket). Entries (open sockets + in-flight dials) are **≤ C by construction**, through the C-slot semaphore (OQ-8, R-A13). | C × 256 B = **4 KiB** | C × 256 B = **16 KiB** |
| **Total bounded data** (all notifier-owned buffers above; the OS pipe buffer is excluded, per EXE-B2) | | **≈ 68.3 MiB** (71 578 754 B; was 71 574 658 B before the registry row) | **≈ 1.14 GiB** (1 219 053 122 B; was 1 219 036 738 B) |
| Sockets to the receiver | **≤ C by construction** (open sockets + in-flight dials), on HTTP/1, HTTP/2 and every proxy path, through the registry's C-slot semaphore (AD5 H3/H7, OQ-8, R-A13). `MaxConnsPerHost = C` alone would not be strict (AD5 H3 qualification). A retiring connection keeps its slot until its socket closes: up to `IdleConnTimeout` (30 s) on Go 1.26 after an idle `GOAWAY`. Every socket is closed before `Close` returns. | **16** | **64** |
| Response headers read by the transport (**transport-level bound, not notifier-owned, not in the total above**; added 2026-11-27, R-A8) | ≤ 64 KiB per in-flight attempt (HTTP/2: 64 KiB + 320 B header-list units) × C | ≈ **1 MiB** | ≈ **4 MiB** |
| Library **application** goroutines | exactly C workers (AD1); `net/http.Transport`'s internal connection goroutines are **excluded**. They're tied to its connections (see the socket row) and end after the idle-connection close and registry closure that follow worker completion (AD5 H7). The registry adds **no** goroutine. | **16** | **64** |

**8. Reference assumptions** (sizing inputs, not facts guaranteed by any platform)
- **FD limits** vary by OS, process launcher, systemd/service configuration, and container settings. There is no single universal limit per OS.
- **10–100 ms receiver latency** is a workload assumption for sizing examples, not an industry-wide webhook fact.
- **Go's `bufio.Scanner` 64 KiB** default token buffer is a reference scale only (its effective maximum line is smaller because of delimiters). Our reader does not use Scanner (D21).
- **AD5's Go 1.27 note stands:** the HTTP/1 transport may do additional bounded asynchronous body cleanup after `Body.Close`. That's distinct from our application-level L.

**9. Consistency checks performed**
- **AD2 / D26:** Q is additional waiting capacity, and the budget is Q + C. All bounds use Q + C, never Q alone.
- **D11:** the retained-payload formula (Q + C) × S is unchanged, and now has a hard cap.
- **AC11:** satisfied by construction, since P ≥ S + 64.
- **AC2 / AD5:** L bounds application-level reading. The transport's cleanup is separate and version-specific.
- **D19:** D, the excerpt bounds, and best-effort suppression with exact counts.
- **D18 / D24:** G is a configurable default with no hard-deadline promise. The D7 caveat is preserved.
- **AC5:** every maximum is validated before any long-lived resource (channel, workers, transport) is created or any goroutine starts. Temporary parsing and error allocations are allowed.
- No requirement inconsistency found, so `docs/requirements.md` is unchanged by AD6.

### AD7: Single-owner executable event loop ([ADR-0007](adr/0007-single-owner-executable-event-loop.md))

**1. Single owner**
- **One event-loop goroutine** owns all mutable **input-side** executable state:
  - the pending deque;
  - the pending byte budget (P, AD6 §3);
  - the stopping-input state (D28);
  - tick-processing state (D22);
  - EOF / read-error state (D17);
  - the **input-side counters**: admitted, too large, invalid encoding, not submitted, stdin read errors.
- **No other goroutine** mutates this state.
- _Correction to the proposed wording:_ the **delivery-outcome counters** (delivery failed cat 1 and cat 2, not attempted) are updated by the executable's error handler, which runs on **library worker goroutines** (AD1, D19). They can't be loop-owned without making the handler block or risking lost counts. They are therefore **atomic counters owned by the reporter**, designed in the reporting decision.
- **The reader** parses stdin (D21) and sends **typed events** over an **unbuffered** channel: line, too large (with excerpt), invalid encoding (with excerpt), read error, EOF.
- **Receiving a complete valid line event and appending it to the pending deque is the commit point** under D28.

**2. Event ownership**
- Each line event **transfers ownership** of its byte slice to the event loop. The reader never reuses or mutates that storage afterwards: each line gets fresh storage.
- *Too large* and *invalid encoding* events carry only **bounded excerpts** (≤ 64 input bytes, AD6 §4).
- **All input events use one ordered handoff path**, so input order is preserved, including skipped lines.
- There is **no unbounded event buffering**: the channel is unbuffered and the reader holds at most one event.

**3. Pending budget and the read-credit handshake** _(confirmed 2026-11-27; receive gating rejected)_
1. The event loop owns the **pending-byte ledger** and grants **at most one outstanding read credit**.
2. Before granting a credit, it **reserves the maximum charge `S + 64`** against P. A credit is granted only while `P − committed − reserved ≥ S + 64`. Because P ≥ S + 64 (AD6 §3), an empty deque can always grant one (AC11).
3. The reader **waits for the credit before it begins to read** the next record.
4. A credit permits **exactly one** record to be read and parsed.
5. The reader transfers the resulting event, and its owned byte slice, over the **unbuffered** event channel.
6. On a **valid line** event, the loop converts the reservation into the **actual charge (`len(line) + 64`)** and releases the unused part.
7. On **too large**, **invalid encoding**, **EOF**, and **read error** events, the reservation is **released** after the event is processed.
8. The reader **can't obtain another credit** until the loop explicitly grants one.
9. Line assembly stays bounded by AD6/AC7: up to **S + 1 content bytes** (the CRLF lookahead) plus the terminator.
10. While the reader is assembling a line, **its reservation counts against P**. That line is **never counted twice** in the retained-input budget: it is the reservation until commit, then the actual charge.
11. **On D28 shutdown,** the loop stops issuing credits and **signals the reader to stop** by closing a stop channel. A reader blocked waiting for a credit or on the event handoff **exits**. A reader blocked inside an OS `Read` may stay blocked and is **not joined**.
12. A line **not received and committed** by the loop before the stopping-input transition is **ignored** and **not** counted as *not submitted*.
- **Why not receive gating:** the paused reader would still hold one fully assembled line outside P (worst case ≈ P + S at maximum S), and it would stop reading only after assembling it. With read credits, a paused reader holds only its fixed read-ahead buffer.
- **How the requirements are met:**
  - **D15:** reading continues whenever a credit can be granted, independently of ticks.
  - **AC11:** guaranteed by P ≥ S + 64.
  - **EXE-B2** (wording clarified and approved): *"The total input buffering is bounded by P, plus the reader's bounded read-ahead and line-assembly buffers, plus the OS pipe buffer."* Applied in `docs/requirements.md`.
- **Reader memory** (the fixed read-ahead **R = 64 KiB** plus line assembly) is accounted **separately** from P's retention (AD6 §7). The reservation in P covers the bytes a committed line will occupy, not the reader's working buffers.

**4. D28 stopping-input boundary**
- The event loop **serialises** line commits and signal handling: both are `select` cases of one goroutine.
- **The logical shutdown transition** happens when the loop processes the **first signal event** and switches to stopping input.
  - Events processed **before** that transition may commit.
  - Events **not yet received** at that moment are ignored, and **not** counted as *not submitted*.
- After the transition:
  - the line-event case is **permanently disabled**;
  - no credit is ever granted again;
  - the loop **closes a stop channel**.
- **The event loop never waits for the reader.**
- **A reader blocked on a handoff** (waiting for a credit, or sending an event) selects on the stop channel too, and exits.
- **A reader blocked inside an OS `Read`** may stay blocked until the process exits. That's intentional under D28.

**5. Tick interaction**
- D22's **snapshot** and **non-overlap** semantics are preserved:
  - the snapshot is the lines pending when the tick starts;
  - line events aren't received while a tick is processing, so no line can join mid-tick.
- **Tick submission is cooperative with signals.** Between individual Notify calls, the loop does a **non-blocking check for a shutdown signal**. A large tick batch is never uninterruptible.
- **After the switch to stopping input, no further Notify call begins.** A partly processed tick leaves its unsubmitted rest in the pending deque, where D28 counts it as *not submitted*.
- Timer and clock design: AD8.

**6. Testing**
- Deterministic event-loop and reader tests with an **injected `io.Reader`** (e.g. `io.Pipe`). Tests close `io.Pipe` writers so reader goroutines exit (`synctest.Test` requires every bubble goroutine to exit).
- **EXE-S6** remains a **subprocess** test with a real idle stdin pipe.
- **Required tests:**
  - budget exhaustion and resumption;
  - ownership transfer (the reader never touches handed-over storage);
  - shutdown while the reader is blocked on the handoff or waiting for a credit, where the reader exits;
  - shutdown while `Read` is blocked, where the loop doesn't wait;
  - a signal arriving mid-tick, where no further Notify call happens and the remainder is counted;
  - snapshot boundaries.
- The **line parser** (D21, EXE-F3, EXE-L1–L5) is a pure component tested on byte streams.

**Consistency checks**
- **AD6:** P = max(1 MiB, S + 64) with 64 B per line; reader buffers accounted separately.
- **D15:** continuous reading paused only by the budget.
- **D21 / AC7:** a bounded parser; over-long lines discarded, not split.
- **D22:** snapshot, no overlap.
- **D28 / AC12:** commit = receive; never waits for the reader.

**Rejected alternatives:**
- **R2,** a shared deque with mutex and `Cond`.
- **R3,** pull on tick.
- **Receive gating,** in place of read credits.

### AD8: Explicit anchored tick scheduler ([ADR-0008](adr/0008-anchored-tick-scheduler.md))

**Mechanism**
- A **single one-shot `time.Timer`** with an **explicit anchored boundary calculation**.
- **No reliance on `time.Ticker`** for the scheduling guarantee. **No** custom `Clock` interface and **no** third-party clock dependency (D27).
- Production uses standard **monotonic** `time.Time` and `time.Timer`. Tests use **`testing/synctest`** with the standard `time` package (AC8).
- **Start:** set at the D22 run start, **immediately before stdin reading begins** (after configuration validation and client construction).
- **First deadline:** `start + I`. All later boundaries are **anchored** to `start + k·I`.

**Coalescing algorithm** (D22, EXE-T1–T5)
1. Keep the **next scheduled anchored boundary**. When the timer fires for it, process **exactly one** tick.
2. While a tick is running, **don't start another**. Shutdown is checked **cooperatively between individual Notify calls** (AD7 §5).
3. **When the tick completes:**
   - **one or more boundaries became due during it** (a boundary **exactly equal** to the completion time counts as due): run **exactly one coalesced tick immediately**, and move the next boundary to the **first anchored boundary strictly after the completion time**. The other missed boundaries are dropped.
   - **none became due:** arm the timer for the next anchored boundary.
4. **The same rule applies if the coalesced tick itself overruns.**
5. The schedule origin is **never** reset after a slow tick.

_Example (EXE-T3):_ a tick at `+1I` runs until `+4.5I` → the boundaries `+2I`, `+3I` and `+4I` are due → one coalesced tick runs at `+4.5I` → the next boundary is `+5I`.

**Interactions**
- **EOF with an empty pending deque and no tick in progress:** natural close starts at once, without waiting for another tick (D17, EXE-T5).
- **EOF with pending lines:** the normal anchored schedule continues. **No early tick** is ever triggered by EOF.
- **The first shutdown signal:** the timer is **stopped** and no further tick happens (D18, D24).

**Testing**
- `testing/synctest` only, with **no** custom fake clock.
- The **boundary calculation is a pure function**, table-tested for: exact boundary, just before, just after, multiple missed boundaries, and repeated overruns.
- Subprocess signal tests use **real OS signals and real time**.

**Consistency checks**
- **D22:** start point, first tick, anchoring, non-overlap, coalescing to at most one, dropping the rest.
- **AD7:** tick processing is one loop activity; no lines join mid-tick (snapshot); signals are checked between Notify calls.
- **D15:** the reader keeps working on credits independently of ticks.
- **D28:** the timer stops at the stopping-input transition.
- **AD6:** unaffected.

**Rejected alternatives**
- **K1, `time.Ticker`:** relies on undocumented anchoring and buffering.
- **K2, an injected `Clock` with a fake:** duplicated semantics, and tests exercise the fake.

### AD9: Signal handling and shutdown integration ([ADR-0009](adr/0009-signal-and-shutdown-integration.md))

**1. Signal registration and delivery**
- **At run start** (the D22 start point, together with the AD8 scheduler), create a signal channel with **capacity 2** and register it with `signal.Notify` for **SIGINT** and **SIGTERM**.
- The **event loop is the only consumer**.
- **Capacity 2** leaves room for the first shutdown signal plus one escalation signal, if both arrive before the loop processes them. (`signal.Notify` never blocks its sender; a signal arriving at a full buffer is dropped.)
- **The first observed signal decides the exit status:** SIGINT → **130**, SIGTERM → **143** (D20, D24).
- A **second** observed signal of either type escalates immediately. **Further signals are ignored** after escalation.
- **Kernel caveat:** standard Unix signals aren't reliably queued, so identical signals may be **merged** before Go receives them.
- **Registration stays active until the process exits.** `signal.Stop` is never called, either after the first signal or during reporting, because restoring the default termination would violate D18/D24.
- **Before run start** (flag parsing, validation, construction) Go's default action applies. A signal then ends the process immediately, which is acceptable because nothing has been admitted yet.

**2. Single-owner event-loop handling** (extends AD7 §1)
- The event loop also owns:
  - the **first signal's type**;
  - the stopping-input transition (D28);
  - pending-line accounting;
  - the **grace timer**;
  - **shutdown cancellation**;
  - **final exit-code selection**.
- **The signal/shutdown linearisation point** is when the event loop **processes** the signal event.
- **During tick processing,** the loop checks for a pending signal **before beginning each Notify call** and processes it between calls (AD7 §5). After stopping input is entered, **no further Notify call begins**.
- **Ordering when several cases are ready.** Go's `select` picks randomly among ready cases. During normal operation that's harmless, because every event is handled. **Run completion uses a fixed, sequential protocol** (clarified 2026-11-27, D20 signal cutoff). After the loop receives the `Close` result, it runs these steps **in order, without any further `select`**:
  1. **Final non-blocking signal drain:** take signal events from the channel until it is **empty**. Each is processed by the normal rules: the first one records its type, and later ones are no-ops because `Close` has finished.
  2. **Run-completion commit, the signal cutoff:** the exit-status inputs (first signal type, failure counters) and the shutdown cause are **fixed**. This is the run-completion **linearisation point**.
  3. **Finalisation** continues with AD10 DR5 step 2.
- **Signals before the cutoff** (including those drained in step 1) decide the exit status (D20: 130/143 take precedence over 0/1), even if the drain had already completed.
- **Signals after the cutoff** can't alter the already fixed result, summary, or exit code. They are **ignored**. SIGINT/SIGTERM registration **stays active until the process exits** (§1), so such a signal never restores default termination.
- **Not promised:** that every signal delivered at any instant before the OS process physically exits can still change the result once finalisation has begun.

**3. Exactly one `Close` call, in a helper goroutine**
- There is **exactly one** library `Close` call per executable run, whether shutdown starts from natural EOF (D17) or from a signal (D18, D24).
- The loop creates **one shutdown context** with `context.WithCancelCause`.
- `Close` runs in **one helper goroutine** and returns its result over a **buffered (capacity 1) result channel**. The loop **never blocks inside `Close`** and stays responsive to signals while it runs.
- **EOF first:** start `Close` with that context, with **no deadline and no grace timer** (D17).
- **A signal during the natural EOF drain:** record the signal, arm the grace timer, and keep using the **same** `Close` call and context (D18 §5, EXE-S4).
- **A signal before EOF:** stopping-input transition (D28, AD7 §4), then start `Close` immediately with the same context design.

**4. Grace period and escalation**
- **The first shutdown signal** arms the grace timer for **G**.
- **G = 0:** cancel the shutdown context **immediately** after recording the first signal and completing the stopping-input transition (EXE-C3).
- **The grace timer expires:** cancel with a cause identifying **grace-period expiry**.
- **A second signal comes first:** cancel **immediately** with a cause identifying **second-signal escalation**.
- **The causes have two layers:**
  - **Inside the executable:** the cause (grace expiry vs. escalation) is available through `context.Cause` for the executable's own diagnostics and summary.
  - **Inside the library:** the library interprets any end of the close context as an interrupt (AD3). Attempt errors then carry **`ErrInterrupted`** via the library's client-lifetime cancel cause (AD5 H6), which keeps them distinguishable from an ordinary per-attempt timeout (`context.DeadlineExceeded`).
  - **`Close`'s returned error** wraps `ErrInterrupted` and the triggering context error (AD4 P6).
- **Cancellation is one-way.** Later signals are no-ops.

**5. Blocked reader and process exit**
- **On stopping input:** close the reader's **stop channel** and issue **no further read credits** (AD7 §3 point 11).
- **A reader blocked on a handoff** exits through the stop case. **A reader blocked inside an OS `Read`** may stay blocked. The reader goroutine is **never joined or waited for** (D28.5).
- **After `Close` returns and the reporting pipeline has completed its required summary attempt** (D19), the run function **returns** the chosen exit code.
- **`main` terminates the process** with that code via `os.Exit`, so a blocked reader goroutine disappears with the process.
- **Deferred cleanup is never relied on** after `os.Exit`. All run-scope cleanup (timers stopped, `Close` finished, reporting flushed) completes **inside** the run function before it returns.

**6. Testing**
- **Unit-test the event loop with an injected signal channel**, not real OS signals, inside `synctest`. That covers:
  - a first SIGINT and a first SIGTERM;
  - second-signal escalation, including mixed types;
  - G = 0;
  - the grace timer expiring;
  - a signal during the EOF drain;
  - **signal-vs-`Close`-result ordering**.
- **Real signals only in subprocess tests:** EXE-S6 and EXE-G1–G5 are preserved.
- **Test that a blocked stdin reader does not prevent process exit:** a subprocess with an idle open pipe.

**Consistency checks**
- **AD3:** one `Close` call; its context is a participant whose end triggers the idempotent interrupt; result semantics are unchanged.
- **AD7:** the loop remains the single owner, and signals are `select` cases. The stop channel and credits are as defined in §3.
- **AD8:** the tick timer is stopped at stopping input. The grace timer is a second loop timer.
- **D18 and D24:** first signal → graceful drain bounded by G; any second signal → immediate interruption; no further modes.
- **D20:** the exit code is chosen by the loop from the first signal, otherwise from the failure counters.
- **D28:** commit and transition semantics are unchanged; the loop never waits for the reader.

**Rejected alternatives**
- **SG2:** synchronous `Close` plus a watcher goroutine.
- **SG3:** `signal.NotifyContext` plus re-registration.
- **SG4:** several `Close` calls.

### AD10: Bounded diagnostic reporter and finalisation ([ADR-0010](adr/0010-bounded-diagnostic-reporter.md))

**DR1: Bounded raw diagnostic records**
- The error handler (and the event loop, for input outcomes) captures **bounded raw fields**, not formatted text:
  - outcome kind;
  - status code where applicable;
  - **≤ 64 original payload bytes**;
  - a bounded raw cause excerpt.
- It **never retains** the full `Failure` payload.
- **The writer escapes and renders.** Both raw-input bounds and **final rendered limits after escaping** are enforced:
  - payload excerpt: ≤ 64 input bytes **and** ≤ 256 escaped characters;
  - rendered cause excerpt: **≤ 512 bytes**;
  - complete serialised record: **≤ 1 KiB** (AD6 §4).
- **Never included:** URL, username, password, query parameters, response body, or the full message (AC9, AD5 H6).

**DR2: Queue and overload**
- **One buffered channel, capacity D = 2 048.** Every producer uses a **non-blocking send**.
- **On full:** drop the **newest** record and increment the exact **enqueue-suppression** count. Records already queued are kept.
- **The error handler never waits** for queue capacity. Event-loop producers use the same bounded, non-blocking path.
- **The channel is never closed while any producer may still send** (DR5).

**DR3: Counter ownership and accounting**

| Counter | Owner | Mechanism |
| --- | --- | --- |
| delivery failed cat 1, cat 2, not attempted | executable error handler (library worker goroutines) | atomic |
| details offered, enqueue-suppressed | every producer at handoff | atomic |
| admitted, too large, invalid encoding, not submitted, stdin read errors | event loop (AD7) | loop-owned |
| details emitted; suppressed by write error or flush expiry | writer | writer-owned |

- **Details offered** = every attempted handoff to the reporting path, **including** handoffs rejected because the queue is full.
- **Invariant at finalisation:** `details emitted + details suppressed = details offered`, where `suppressed = enqueue-suppressed + write-error-suppressed + flush-expiry-suppressed`.
- **Each record is counted once:**
  - rejected at enqueue → never reaches the writer;
  - dequeued → exactly one of emitted, write-error-suppressed, or flush-expiry-suppressed.
- **Delivered** is computed **only after `Close` has returned:** `delivered = admitted − category1 − category2 − not_attempted` (D6 invariant, D19).

**DR4: Write failures**
- **Any unsuccessful or incomplete** detail write counts as **one suppressed record**. A short write with no error is treated as `io.ErrShortWrite`.
- A **partly written record is not emitted.** It counts once as suppressed.
- The writer **carries on** with later records after a failure.
- Output failures **never change** delivery outcomes, counters, or the exit status (D19, D20).
- A broken pipe surfaces as **`EPIPE`** because of DR7.

**DR5: Ordered finalisation** (one writer owns both details and summary)
1. The library's `Close` returns. D7 guarantees no more handler invocations. The loop then performs AD9 §2's final signal drain and **run-completion commit** (the signal cutoff).
2. The event loop stops producing detail records.
3. The event loop **closes the detail channel exactly once**.
4. The event loop sends the writer an **immutable final snapshot**: input counters, exit-status inputs, and shutdown cause.
5. The writer processes or suppresses the remaining details (DR6).
6. The writer **attempts the summary last**.
7. The writer signals **done**.
8. The run function **returns** the selected exit code (AD9 §5).
- **Why this order is safe:**
  - **Producers:** handler producers stop at step 1, and the loop at step 2. So step 3 can't race any send (no send-on-closed panic).
  - **Delivery counters:** final after step 1. **Input counters:** final at step 4. **Writer counters:** final only after step 5.
- **The summary reflects all three final sources.** The writer-owned emitted/suppressed counts are **never** snapshotted before the writer has finished processing.
- **Clarified 2026-11-29 (ticket 13): the order of steps 3 and 4.** The decision text above is kept as written. The implementation and spec §4.14 `Finalize` use the opposite order for these two steps, and that order is the adopted one:
  1. hand the writer the final snapshot (`final <- s`, a channel of capacity 1, so the send never blocks);
  2. close the detail channel exactly once;
  3. the writer drains or suppresses every remaining record (DR6);
  4. the writer attempts the summary as the last stderr write;
  5. `Finalize` returns the final counters (`Stats`) once the writer is done.

  The two orders are equivalent under the reporter lifecycle. Every producer has already stopped (steps 1–2), so neither order can race a send. The writer takes the snapshot either before it reaches the closed channel or right after, and in both cases it drains every record before it writes the summary. The flush window F starts from the snapshot's `FinalizeStart`, not from when the writer receives it, so the order doesn't change which records are suppressed either.

**DR6: Final flush budget**
- **F = 1 s** default best-effort detail-flush budget (internal; added to AD6's table).
- **F starts when finalisation begins** (step 3/4). Once F has passed, **no further detail write begins**, and the remaining queued records count as **flush-expiry suppressed**.
- **The summary is always attempted** after the flush decision.
- **This is not a preemptive write timeout.** An `os.Stderr.Write` already blocked in the OS can't be portably cancelled, so a blocked detail write can delay the summary beyond F, and the summary write itself can block.
- **D19 caveat preserved:** no hard process-exit deadline is guaranteed independently of handler and stderr behaviour.
- **G + F is a nominal budget only** (8 s + 1 s with defaults), **not** a guarantee of exiting within Docker's window. Users must set G with a margin below their **actual** external supervisor deadline (D24, AD6 §5).

**DR7: SIGPIPE**
- Register a **dedicated SIGPIPE notification at executable process start**, before **any** write to stdout or stderr, including help and usage-error output.
- Use a dedicated **1-element buffered channel that is intentionally never read**. Registration stays active for the process lifetime: `signal.Stop` is never called, and the default action is never restored.
- **Effect** (documented in Go's `os/signal`): a write to a broken pipe on stdout or stderr returns **`syscall.EPIPE`** instead of terminating the process with SIGPIPE.
- **Completely separate** from the SIGINT/SIGTERM shutdown channel (AD9).
- **Verification:** subprocess tests with broken stdout and stderr pipes on macOS and Linux.
- **The library** never registers, ignores, or modifies process signal settings (D29).
- **Requirements alignment (R-A1):** D24 point 4 and EXE-G5 now explicitly exempt SIGPIPE. It's not a shutdown signal and doesn't affect the 130/143 logic. Every other signal outside SIGINT/SIGTERM/SIGPIPE keeps its default behaviour.

**DR8: Pre-run output**
- **Help** → stdout, exit **0**. **Usage and configuration errors** → stderr, exit **2** (D20, D23).
- Both are written directly by `main`, before the run-phase writer exists, and **after** DR7's registration.
- Application-generated pre-run output never echoes the URL and never includes credentials (AD4 P7, AC9).
- _Derived (consistent with D20's rule that output failures don't change the exit status):_ a failed help or usage write doesn't change its exit code (0 / 2).

**DR9: Summary**
- **Counts:**
  - delivered (derived);
  - delivery failed, category 1;
  - delivery failed, category 2;
  - not attempted;
  - too large;
  - invalid encoding;
  - not submitted;
  - stdin read errors;
  - details suppressed.
- Plus the **shutdown cause** when relevant: *grace period expired* / *second signal* (AD9 §4).
- **Never** the URL, credentials, full payload, or response body.

**Testing**
- EXE-R1–R6 preserved.
- **Additional tests:**
  - queue-full suppression;
  - exact `emitted + suppressed = offered` accounting;
  - partial and short writes;
  - `EPIPE` on stdout and stderr (subprocess);
  - slow-but-progressing stderr;
  - indefinitely blocked stderr (a **documented limitation**: the test asserts progress up to the blocked write, not exit);
  - final flush expiry (fake time);
  - the summary is the last output;
  - no producer sends after the channel is closed (with the race detector).
- **Real SIGPIPE** only in subprocess tests.

**Consistency checks**
- **AD1/AD3/D7:** no handler call after `Close` returns, which justifies step 3.
- **AD5 H6 / AC9:** cause text is already URL-free, and the writer adds nothing URL-related.
- **AD6 §4:** D, the excerpt bounds, and the record bound; F added.
- **AD7:** input counters stay loop-owned; delivery counters are atomics.
- **AD9:** the run function returns only after the writer is done; the SIGPIPE sink is separate from shutdown signals.
- **D19:** non-blocking handler, exact counts, best-effort details, summary attempted.
- **D20:** the exit code is independent of output.
- **D28:** the *not submitted* count comes from the loop snapshot.
- **D29:** the library touches no process-global signal or logger state.
- **A best-effort flush budget is not an exit deadline,** and this is stated in DR6 and in ADR-0010.

**Rejected alternatives**
- A drop-oldest ring buffer.
- `main` writing the summary.
- An unbounded final drain.
- Go's default SIGPIPE behaviour.

### AD11: Module, package boundaries and testing ([ADR-0011](adr/0011-module-package-and-test-boundaries.md))

**PK1: One module**
- Module path **`github.com/ota-fayz/refurbed-notifier`**, verified from `git remote get-url origin` (2026-11-27).
- Minimum **Go 1.26**. **Standard library only** at runtime (D27).
- **No** separate library and executable modules.

**PK2: Library at the module root**
- The root package declaration is **`package notifier`**.
- Importers use `github.com/ota-fayz/refurbed-notifier` with **no extra `/notifier` segment** and no alias: Go derives the imported identifier from the `package` clause. The path/name convention isn't a compiler requirement.
- The executable lives under **`cmd/notify`**.

**PK3: One library package**
- All library implementation files are in the root `notifier` package, with responsibilities **separated by file**: config and validation, errors, admission ledger, workers, transport and classification, shutdown.
- **No** internal library sub-packages.
- The admission ledger, state machine, worker lifecycle and transport internals are all **unexported**.

**PK4: Executable packages**

| Path | Responsibility |
| --- | --- |
| `cmd/notify/main.go` | thin process entry point: SIGPIPE sink (AD10 DR7), call `run`, `os.Exit` |
| `cmd/notify/run.go` | process composition and orchestration: `run(args, stdin, stdout, stderr) int` |
| `cmd/notify/internal/cli` | parsing, validation, help and usage (D23, AD10 DR8) |
| `cmd/notify/internal/input` | bounded D21 parser, credit-driven reader, input events (AD7) |
| `cmd/notify/internal/schedule` | explicit anchored scheduler (AD8) |
| `cmd/notify/internal/report` | bounded diagnostic records, the executable's `ErrorHandler`, writer, counters, summary (AD10) |
| `cmd/notify/internal/app` | single-owner event loop, signals, library-lifecycle orchestration (AD7, AD9) |

- Package dependencies are **acyclic**. **No** extra packages just for trivial helpers.

**Dependency direction**
- `main` / `run` → the internal packages and the public `notifier` package.
- `app` → a **small consumer-defined interface** (Notify / Close), not `*notifier.Client`'s implementation. To classify results, `app` also references exactly four public sentinels: `ErrQueueFull`, `ErrClosed` and `ErrMessageTooLarge` (Notify results), and `ErrInterrupted` (whether Close's drain was interrupted). It references no other `notifier` identifier.
- `cli` → `notifier.Config` and the exported defaults.
- `report` → the public `notifier.Failure` and error types, to implement the handler.
- `input` and `schedule` → **no** `notifier` import.
- **`notifier` never imports `cmd/notify` or any executable package.** Go's `internal` import rule enforces that the executable's packages stay private.

**PK5: Consumer-defined interface**
- The minimal Notify / Close interface is defined **inside `app`**. `*notifier.Client` satisfies it implicitly.
- Unit tests may inject a **scripted fake**.
- **No** public interface or mock-specific API is added to the `notifier` library.
- **End-to-end tests** with the real client and a real HTTP receiver are kept, so the fake is never the only evidence for EXE-* criteria.

**PK6: Subprocess test harness**
- A callable **`run(args, stdin, stdout, stderr) int`** entry point. `main` calls `run`, then `os.Exit` with the returned status.
- **Subprocess tests re-run the test binary** with an environment marker and call the **same `run` path**. Test helpers **must not recursively launch themselves** (the marker is checked first, and a child never spawns a child).
- Used for real OS signals, exit codes, SIGPIPE, and actual pipe behaviour. **In-process tests** use injected streams and deterministic fakes.
- **SIGPIPE registration happens before any output**, including help and usage errors, on **both** the production and the test-helper entry paths.
- **`run` completes all required cleanup before returning.** No essential deferred cleanup is placed where `os.Exit` would skip it.

**Rejected alternatives**
- The library in a `notifier/` subdirectory.
- Two modules.
- Library sub-packages.
- Everything in `package main`.
- A `go build` step in `TestMain`.
- Using `*notifier.Client` directly in `app`.

---

### AD12: Verification and continuous integration (R-A2, R-A3)

No ADR: these choices are easy to reverse and not surprising. The rationale is recorded here.

**1. GitHub Actions CI** (the remote is GitHub)
- **Matrix:** {**Ubuntu**, **macOS**} × {**Go 1.26.x**, **Go 1.27.x**}. The version specifiers resolve to the **latest patch** of each supported branch (D27, LANG-3).
- **Every job:**
  1. Checks **gofmt** formatting (fails on any unformatted file).
  2. Runs **`go vet ./...`**.
  3. Runs **`go test ./...`**.
  4. Runs **`go test -race ./...`**.
  5. Runs **`go build ./...`**.
  6. **Enforces LANG-1 / LANG-2:**
     - the production dependency closure of the library and `cmd/notify` (`go list -deps`) contains only standard-library packages and this module's own packages;
     - any third-party module appears only in `_test.go` imports, with a recorded justification.
- **The race detector:** `CGO_ENABLED=1` is set for race tests.
  - **Linux:** `-race` requires cgo and the runner's C toolchain.
  - **macOS:** since Go 1.20 the race detector no longer needs cgo, so the platform toolchain suffices and the setting is harmless.
- **Real subprocess tests** for OS signals (EXE-S6, EXE-G1–G5, EXE-X4) and **broken stdout/stderr pipes / SIGPIPE** (AD10 DR7, EXE-R6) run on **both** operating systems. They are **not** replaced by unit-test-only simulations.
- **Early spikes:** the AD5 H2 spike (in-memory connections + `net/http` + `synctest`) and the AD5 H5 transport-cleanup verification run across this matrix on both Go branches.

**2. Library child-process harness for LIB-X1** (R-A3)
- A **re-exec harness inside the root `notifier` package's test suite**. The test binary itself is the child, selected by a **dedicated environment marker** (or test name). It's separate from the executable's harness (AD11 PK6).
- **The child scenario:**
  - constructs a client whose error handler **panics** with a known marker;
  - triggers a delivery failure (in-memory receiver via the AD5 H2 hook);
  - lets the worker run the handler.
- **The parent verifies** that the child terminated because of the panic: a non-zero exit, with the panic marker and a goroutine **stack trace** on its stderr.
- **No public API** is added or changed. A child never spawns a child.

### AD13: Documentation ownership (R-A4)

No ADR: this is a placement convention, not an architectural trade-off.

**Library: package documentation** (root `doc.go`, since the library is the module root package per AD11, plus exported API comments)
- `Config` defaults (exported constants, AD6) and validation (`ErrInvalidConfig`, maximums).
- `Notify` behaviour and **admission-error precedence** (AD4 P8).
- Handler **concurrency safety** and **prompt-return** obligations (D2). The prohibition on calling `Close` synchronously from the same client's handler (D2.5).
- **Delivery semantics:**
  - 2xx = HTTP-level success;
  - categories 1 and 2;
  - timeout;
  - no retries;
  - outcome may be unknown;
  - no durability (D3, D4, D5).
- **Ordering:** none guaranteed (D8, LIB-O1).
- **Handler panic policy** (D14).
- **Basic authentication** via URL userinfo, with the recommendation to use HTTPS (D23 C2).
- **The D29 caveat:** `net/http` may log on its own; the library never touches the global logger.
- **Resource and lifecycle guarantees:**
  - (Q + C) × S;
  - at most C open sockets at any instant (OQ-8, 2026-11-28), and the slot-retention trade-off for retiring HTTP/2 connections;
  - _(OQ-7, 2026-11-28)_ HTTP/2 stream-limit refusals are category 2 and are not retried; category 2 is not safe to resubmit in general; guidance to configure C no higher than a known effective stream limit;
  - no connection survives `Close`; active ones are closed abortively (AD5 H7, 2026-11-28);
  - one-shot request bodies: no transport resend after any body byte, and not exactly-once (AD5 H1, 2026-11-28);
  - Close semantics, escalation, and no handler after Close (D6, D7, AD6).

**Executable: `README.md`**
- Build and execution instructions.
- CLI flags and defaults (D23, AD6).
- Stdin line semantics (D21).
- EOF and backpressure behaviour (D15–D17).
- **Shutdown:**
  - SIGINT/SIGTERM and grace-period behaviour (D18, D24);
  - the **SIGKILL limitation** (EXE-G4);
  - the **supervisor-deadline caveat** (AD6 §5, AD10 DR6).
- **Exit-code table** (D20).
- Diagnostic summary and stderr behaviour (D19, AD10).
- **Credential redaction** and the HTTPS recommendation (D23 C2, AC9).
- Default resource values and important limitations.

**Architecture rationale** and rejected alternatives stay in `docs/architecture.md` and the ADRs. They are **not** a substitute for public package documentation.

---

## 3. Traceability: acceptance criteria → architecture

Test kinds:
- **U:** in-process (white- or black-box; `synctest` where timing or concurrency is involved).
- **S:** subprocess (re-run test binary, AD11 PK6).
- **E2E:** real client plus a real HTTP receiver.
- **Doc:** satisfied by documentation.
- **CI:** satisfied by a CI check.

| Criteria | Architectural solution | Component | Test |
| --- | --- | --- | --- |
| LIB-F1 | library at module root, no executable imports (AD11 PK1–PK3) | `notifier` | CI (`go list`), U (`notifier_test`) |
| LIB-F2, LIB-F4 | owned transport; POST to the fixed (userinfo-free) URL via `Transport.RoundTrip`, which never follows redirects (AD5 H1, H3, as amended by R-A7) | `notifier` transport | U |
| LIB-F3, LIB-F3a, LIB-F6a, LIB-F6c | `Notify` sequence, three sentinels and their precedence; admission errors never reach the handler (AD2 §3, AD4 P2/P3/P8) | `notifier` ledger | U |
| LIB-F5, LIB-P1 | copy-on-admission snapshot, raw body (AD2 §3, AD4 P2) | `notifier` ledger | U |
| LIB-F6b, LIB-F6e, LIB-F6d | one attempt per admitted message on a worker; handler on the same worker; ≤ C at once; non-replayable request body, so the transport never resends a consumed body (AD1, AD4 P4/P5, AD5 H1 and D3 note, as amended 2026-11-28) | `notifier` workers | U |
| LIB-F6f, LIB-F6g, LIB-B1–B8 | bounded drain to L; classification table; safe error types (AD5 H3–H6, AD6 L) | `notifier` transport | U (dial hook) |
| LIB-F6h, LIB-F6i | attempt context is the only deadline; zero/negative/positive rule (AD5 H4, AD4 P1, AD6) | `notifier` | U |
| LIB-T1 | `CloseIdleConnections` after *finished*, then connection-registry closure before `Close` returns (AD5 H7 as amended 2026-11-28, AD3) | `notifier` shutdown, transport | U (dial hook; HTTP/1, TLS, HTTP/2, proxies) |
| LIB-N1 | lock held only for O(1) decisions; no I/O or waiting (AD2 §3) | `notifier` ledger | U |
| LIB-N2 | Q + C budget; three-outcome invariant; payload bound (AD2, AD3, AD6 §7) | `notifier` | U |
| LIB-N3, LIB-N5 | exactly C workers, running in parallel (AD1) | `notifier` workers | U |
| LIB-N4 | `MaxConnsPerHost` / `MaxIdleConnsPerHost` / `MaxIdleConns` = C (AD5 H3), plus the registry's C-slot semaphore: sockets + in-flight dials ≤ C by construction (AD5 H3/H7, R-A13) | `notifier` transport, registry | U (dial-hook count; HTTP/1 and HTTP/2) |
| LIB-O1 | no ordering contract, documented (AD4; D8; AD13) | `doc.go` / API comments | Doc |
| LIB-P2 | Content-Type default, override, media-type validation (AD4 P1) | `notifier` config | U |
| LIB-P3, LIB-P4 | size check before the lock; reserve before copy (AD2 §3, AC1) | `notifier` ledger | U (race) |
| LIB-NIL1–NIL4 | nil handled as empty in the same `Notify` path (AD2, D25); an empty body is one-shot like any other, and the receiver sees zero payload bytes (AD5 H1, 2026-11-28) | `notifier` ledger, transport | U |
| LIB-Q1–Q3 | single Q + C budget, released after the terminal outcome (AD2 §1/§5, AD6) | `notifier` ledger | U |
| LIB-L1–L9 | state machine `open → draining → interrupting → finished`; shared result; `done` broadcast (AD3, AD2 §4) | `notifier` shutdown | U (`synctest`) |
| LIB-C1–C3 | one mutex linearises Notify, Close and attempt start (AD2, AD3 §3) | `notifier` | U (race) |
| LIB-H1–H3 | `ErrInvalidConfig`; validation before any long-lived resource or goroutine (AD4 P7, AD6 §2, AC5) | `notifier` config | U (`synctest` leak) |
| LIB-H4 | no logging calls; global logger untouched (D29, AD4) | `notifier` | U + static check |
| LIB-X1 | handler panics are not recovered (D14, AD1); library-local re-exec harness (AD12 §2) | `notifier` workers | S (library test binary) |
| LIB-X2 | bounded classification of adversarial receivers (AD5 H5/H6); `Close(nil)` returns an error without any state change (AD4 P6) | `notifier` transport, shutdown | U |
| EXE-F1 | `app` uses a consumer interface; only public API reachable (AD11 PK5) | `app` | compile |
| EXE-F2, EXE-B1, EXE-B2 | credit-driven reader; P budget (AD7 §3) | `input`, `app` | U (`io.Pipe`) + S |
| EXE-F3, EXE-L1–L5 | pure D21 parser; S + 1 lookahead (AD7 §3.9, AC7) | `input` | U (pure) |
| EXE-F4, EXE-T1–T5 | anchored scheduler; snapshot ticks (AD8, AD7 §5) | `schedule`, `app` | U (`synctest`) |
| EXE-A1–A4 | D16 policy in tick processing (AD7 §5) | `app` | U (fake) + E2E |
| EXE-E1–E5 | one `Close` with no deadline at EOF; signal path (AD9 §3, AD7, AD8) | `app` | U + S |
| EXE-F6, EXE-S1–S5 | stopping input; grace timer; escalation (AD7 §4, AD9 §1–§4) | `app` | U (injected signals) + S |
| EXE-S6 | the loop never waits for a blocked `Read`; `os.Exit` (AD7 §4, AD9 §5) | `app`, `main` | S |
| EXE-G1–G3 | first signal decides 130/143; any second escalates (AD9 §1) | `app` | U + S |
| EXE-G4 | SIGKILL limitation documented (D24; AD13) | `README.md` | Doc |
| EXE-G5 | SIGINT/SIGTERM shutdown handling (AD9); SIGPIPE sink only (AD10 DR7, D24 as amended); all other signals left at their defaults | `main`, `app` | S |
| EXE-R1–R6 | non-blocking handler; bounded queue; single writer; SIGPIPE sink (AD10) | `report`, `main` | U + S |
| EXE-X1–X5 | exit selection in the loop, independent of output (AD9 §2, AD10, D20) | `app`, `run` | S |
| EXE-F5, EXE-C1–C6 | flag parsing and validation; pass-through to `notifier.Config`; help on stdout (AD11 PK4, AD4 P7, AD10 DR8) | `cli`, `main` | U + S |
| LANG-1, LANG-2 | standard library only; test-only dependencies stay in `_test.go` (D27, AD11 PK1); enforced in CI (AD12 §1) | module | CI |
| LANG-3 | `go 1.26` directive (AD11 PK1); GitHub Actions matrix {Ubuntu, macOS} × {1.26.x, 1.27.x} (AD12 §1) | module, CI | CI |

**Architecture constraints AC1–AC12:**

| Constraint | Architectural solution |
| --- | --- |
| AC1 | AD2 §3: reserve under the lock, copy outside, never for refused messages |
| AC2 | AD5 H5: application-level drain limit L |
| AC3 | AD5 H3: transport limits = C, verified separately from C workers |
| AC4 | AD1: handler on the worker goroutine |
| AC5 | AD4 P1, AD6 §2: validate everything before creating long-lived resources (channel, workers, transport) or starting goroutines |
| AC6 | AD9 §3: one `Close` whose loop-owned context can be cancelled after EOF |
| AC7 | AD7 §3.9, AD6 §3: S + 1 content-byte lookahead plus terminator |
| AC8 | AD8: `synctest` with the standard `time` package |
| AC9 | AD5 H6, AD10 DR1/DR8: no URL in any error or output text |
| AC10 | AD5 H2: unexported dial hook plus in-memory connections (spike S1 verified 2026-11-27); the registry wraps the hook (AD5 H7) |
| AC11 | AD6 §3, AD7 §3: P ≥ S + 64; one reserved credit |
| AC12 | AD7 §4, AD9 §5: commit = receive; never join the reader |

---

## 4. Consolidated invariants

**Library**
1. **Admission budget:** admitted-but-unfinished ≤ Q + C. Admission is decided **only** under the ledger mutex, purely by count (AD2).
2. **Work-channel send never blocks** for a reserved Notify (AD2 proof). **No send after the channel is closed:** close waits for in-progress reservations (AD2 §4).
3. **≤ C** concurrent attempts or handler invocations. **Exactly C application worker goroutines**, and none per message or per handler (AD1). `net/http.Transport`'s internal goroutines aren't part of this count; they end after AD5 H7's idle-connection close and registry closure, and the registry adds no goroutine.
4. **Exactly one terminal outcome per admitted message.** Attempt start is linearised with `draining → interrupting` under the same mutex (AD3 §3).
5. **Shutdown is one-way.** The result is fixed exactly once by the last exiting worker. **No handler runs after any `Close` returns** (AD3).
6. **The library mutex is never held** across a payload copy, I/O, a handler call, or a wait (AD2 §3).

**Library, added 2026-11-28 (R-A10, R-A11)** (these don't renumber the list)
- **No request is sent twice by the transport after any body byte was read** (AD5 H1).
- **When `Close` returns, the connection registry holds no connection, no pending dial and no slot token**, and every connection it ever tracked has been closed (AD5 H7). The registry mutex is never held across a dial, a wait or a `Close`.
- **Open sockets + in-flight dials ≤ C at every instant.** A slot is released only after its socket's underlying `Close` has returned (AD5 H3/H7, R-A13).

**Executable**

7. **All input-side state is loop-owned.** Commit = the loop receiving an event. At most one read credit is outstanding, reserved at S + 64 (AD7).
8. **After stopping input** (D28), no Notify call begins and no credit is granted. **The loop never waits for the reader** (AD7 §4, AD9 §5).
9. **Ticks never overlap.** The schedule is anchored to start + k·I, and ticks coalesce to at most one (AD8).
10. **Exactly one library `Close` per run.** SIGINT/SIGTERM registration and the SIGPIPE sink stay active until exit (AD9, AD10 DR7).
11. **The detail channel is closed only after every producer has stopped.** `emitted + suppressed = offered` (AD10 DR3/DR5).
12. **The exit code depends only on** the first signal and the failure counters, never on output (D20, AD9, AD10).
13. **Bounded data stays within AD6 §7:** ≈ 68.3 MiB with defaults, ≈ 1.14 GiB at the hard maximums. That includes the reader's read-ahead R; the OS pipe buffer is excluded.

---

## 5. Final consistency review (2026-11-27)

**Reviewed:**
- decisions AD1–AD13 against requirements decisions D1–D29 (including the dated architecture-phase amendments to D3, D4, D24, D26 and EXE-B2/EXE-G5);
- all **117** acceptance criteria (§3; programmatically checked: every criterion ID is mapped);
- architecture constraints AC1–AC12 (§3);
- dependency direction (§1, AD11);
- resource bounds (AD6 §7);
- the shutdown and reporting invariants (§4).

**Reconciliation items:**

| ID | Kind | Resolution |
| --- | --- | --- |
| R-A1 | contradiction | D24 point 4 and EXE-G5 amended to exempt SIGPIPE (AD10 DR7). |
| R-A2 | missing mapping | AD12 §1: GitHub Actions matrix {Ubuntu, macOS} × {1.26.x, 1.27.x}; gofmt, vet, test, race, build, dependency checks; real subprocess signal and SIGPIPE tests on both OSes. |
| R-A3 | missing mapping | AD12 §2: library-local re-exec harness for LIB-X1. |
| R-A4 | missing mapping | AD13: package documentation (root `doc.go` + API comments) vs. `README.md`. |
| R-A5 | implied behaviour | AD4 P8: precedence too large → closed → queue full → admitted. New criterion LIB-F3a. |
| R-A6 | glossary gap | **Admission budget** added to `GLOSSARY.md`. |

**Result:** no unresolved questions, no known contradictions, and no unmapped acceptance criteria or constraints.

**Reconciliation items from the technical-specification review (2026-11-27):**

| ID | Kind | Resolution |
| --- | --- | --- |
| R-A7 | contradiction (AD5 H3 vs. D4/LIB-F6f) | `http.Client.Do` parses `Location` before `CheckRedirect`, so a malformed `Location` became category 2. **Resolved:** AD5 H1/H3/H4/H6 and ADR-0005 amended. `Transport.RoundTrip` is called directly, userinfo becomes an explicit Basic header, and every 3xx is category 1 by construction. |
| R-A8 | gap (AC2) | Go's default 10 MiB response-header limit. **Resolved:** `MaxResponseHeaderBytes = 64 KiB` (AD5 H3, AD6 §1/§7, ADR-0005/0006), accounted as a transport-level bound separate from notifier-owned buffers. |
| R-A9 | latent race (AD3 §1 wording) | Waiting for in-progress handoffs before observing the context could delay an interrupt and let queued attempts start after the deadline. **Resolved:** AD3 §1 and ADR-0003 clarified; the first close waits for handoffs while observing its context (spec §4.7). |

**Reconciliation items from the toolchain spikes (2026-11-28; ticket 02, owner decisions F1 and F2):**

| ID | Kind | Resolution |
| --- | --- | --- |
| R-A10 | incorrect fact (AD5 D3 note, ADR-0005, D3 clarification) | On HTTP/2, Go resends a POST the receiver has already read, after `REFUSED_STREAM`/`GOAWAY`. Go 1.26 also does so after `PROTOCOL_ERROR`, without limit. **Resolved (F2):** every request body is one-shot and non-replayable, empty messages included (AD5 H1). D3 is clarified with a dated note that keeps its history. The AD5 D3 note and ADR-0005 are amended. LIB-NIL2 is unchanged; `Content-Length: 0` is no longer promised for empty messages. |
| R-A11 | guarantee gap (AD5 H7 / LIB-T1 on HTTP/2) | `CloseIdleConnections` leaves an HTTP/2 connection with a just-cancelled stream open until `IdleConnTimeout`. **Resolved (F1):** a transport-owned connection registry closes every remaining connection before `Close` returns (AD5 H2/H7, AD6 §7, ADR-0005, ADR-0006). AD5 H7 and LIB-T1 are kept exactly. No goroutine is added (AD1). |

| R-A12 | accepted cost (R-A10) | **OQ-7 decided (owner, 2026-11-28):** HTTP/2 stream-limit refusals may surface as category 2, with no automatic retry and delivery reported as unconfirmed. Generic category 2 is not claimed safe to resubmit. Guidance (not a guarantee): `C` no higher than a known effective stream limit. Recorded in the D3 decision note, requirements §3.4, the AD5 D3 note, ADR-0005 and spec §9.1. |

| R-A13 | missing strict bound (AD5 H3, AD6 §7) | **OQ-8 decided (owner, 2026-11-28):** a context-aware C-slot semaphore in the connection registry makes open sockets + in-flight dials ≤ C hold by construction. Registry shutdown is closing-first. Slot retention by retiring HTTP/2 connections (up to 30 s on Go 1.26.11 after an idle `GOAWAY`) is recorded as a transport trade-off, with `IdleConnTimeout` and T unchanged. Recorded in AD5 H3/H7, AD6 §7, ADR-0005, ADR-0006, requirements §3.4 and spec §4.6/§9. |

**Open items:** none. OQ-7 and OQ-8 are decided.

**Open implementation-phase verifications** (recorded, not architectural decisions). The first four were **done 2026-11-27/28** (ticket 02, completed):
- ~~the AD5 H2 spike (`net.Pipe`-style connections + `net/http` + TLS/HTTP2 + `synctest`)~~: verified (S1);
- ~~the AD5 H5 transport cleanup on Go 1.26 / 1.27~~: verified (S2), and superseded at shutdown by the registry (R-A11);
- ~~the AD5 D3 transport-retry behaviour~~: HTTP/1 unchanged on 1.27 (S3); the HTTP/2 rule led to R-A10;
- ~~`MaxResponseHeaderBytes` enforcement for HTTP/1 and HTTP/2 on Go 1.26 / 1.27 (spec spike S4)~~: verified on both protocols and both versions;
- the exact field and format details of the error types (AD4 P5, AD5 H6): settled in the technical specification §4.2;
- ~~WaitGroup vs. condition variable (AD2, AD3)~~: resolved by R-A9 (mutex counter + `handoffsDone` channel);
- ~~the choice between `ForceAttemptHTTP2` and `Transport.Protocols` (AD5 H3)~~: resolved, `Transport.Protocols` via setters (spec SD2).

**Architecture Design is complete; AD1–AD13 remain binding.** `/to-spec` has completed. Technical Specification revision 2 (`.scratch/notifier/spec.md`) has been drafted and is awaiting final approval. `/to-tickets` has not been run and is gated on explicit approval.
