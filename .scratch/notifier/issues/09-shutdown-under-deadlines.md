# 09: Shutdown under deadlines

**What to build:** `Close(ctx)` honours its context throughout. When the context ends, the client interrupts in-flight delivery attempts (cause `ErrInterrupted`) and gives queued messages `ErrNotAttempted`. Context expiry cannot forcibly stop an `ErrorHandler` that is already running and blocked: Close waits for that handler to return before shutdown can finish. A second Close with an earlier deadline escalates, and the pending-handoff race is handled without an extra goroutine. Every admitted message gets exactly one outcome. After a `Close(ctx)` with a non-nil context returns, no handler is running and none will start, and a repeated Close returns the same result. After a valid, completed shutdown, no pooled connection survives. _(Spec revision 3, F1 and OQ-8:)_ the last worker runs the registry's **closing-first** shutdown before `done` is closed:
1. set closing, which wakes and refuses slot waiters;
2. `CloseIdleConnections` outside the registry mutex;
3. cancel in-flight dials;
4. close the remaining connections;
5. wait until connections, dials and slot tokens are all zero.

So no connection remains when `Close` returns, on HTTP/1, TLS, HTTP/2 and proxy paths alike, with no post-`Close` cleanup window. A retiring HTTP/2 connection's slot retention (up to `IdleConnTimeout` on Go 1.26) never delays `Close`, because shutdown closes it directly. `Close(nil)` returns an ordinary error immediately. It does not change the client's lifecycle state and does not join shutdown, so none of these shutdown guarantees follow from it.

**Blocked by:** 05 (Admission budget and refusals), 06 (Delivery failures reach the handler), 08 (HTTPS, HTTP/2, Basic auth and the header limit)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.4, §4.6 ("Connection registry"), §4.7, §4.8, §5.10, §5.11

**Note:** blocked by 08 (added 2026-11-28) because the HTTP/2 and HTTPS variants below need ticket 08's in-memory TLS harness and raw HTTP/2 receiver.

## Acceptance criteria

- [x] **LIB-L1**: **Closed-client admission** (D6): after Close has started, every Notify returns the closed error immediately. *Verified by:* Us `TestClose_RefusesImmediately` (during drain and after)
- [x] **LIB-L3**: **Interrupted drain** (D6): when the context expires, in-flight attempts are interrupted and queued messages are not attempted. *Verified by:* Us `TestClose_InterruptedDrain`
- [x] **LIB-L4**: **Outcome invariant** (D6): delivered + delivery failed + not attempted equals admitted, for every mix and timing. *Verified by:* Us `TestOutcomeInvariant_Randomized` (seeded mixes; `onOutcome`)
- [x] **LIB-L5**: **Handler delays shutdown** (D6): a blocking handler delays Close past an expired context. *Verified by:* Us `TestClose_WaitsForBlockingHandler`
- [x] **LIB-L6**: **Escalation** (D7): a second concurrent Close with a short deadline interrupts a drain started by a long one. *Verified by:* Us `TestClose_Escalation`
- [x] **LIB-L7**: **Order-independence** (D7): with deadlines `d1 < d2`, the drain is interrupted at about `d1` whichever call came first. *Verified by:* Us `TestClose_OrderIndependentDeadlines` (both call orders) + Us `TestClose_InterruptsDuringPendingHandoff` (§5.10)
- [x] **LIB-L8**: **No handler after close** (D7): no handler starts or is still running after any `Close(ctx)` with a non-nil context returns. `Close(nil)` returns an ordinary error immediately, without joining shutdown, and gives no such guarantee. *Verified by:* Us `TestClose_NoHandlerAfterReturn` (non-nil contexts only; atomic flag set on each return; the handler asserts it is unset)
- [x] **LIB-L9**: **Repeated close** (D7): after shutdown, Close returns the same result immediately with no other effect. *Verified by:* Us `TestClose_Repeated`
- [x] **LIB-C2**: **Notify racing with close** (D12): nil returns equal the total of terminal outcomes. *Verified by:* Ur+Us `TestNotifyRacingClose` (nil returns == `onOutcome` total) + Us `TestClose_InterruptsDuringPendingHandoff` (the pending admission still gets exactly one outcome)
- [x] **LIB-T1**: **No pooled connection after close** (AD5 H7): after a valid, completed shutdown (a `Close(ctx)` with a non-nil context has returned), every dialled connection is closed, allowing a bounded wait for the transport's asynchronous body cleanup. Not applicable to `Close(nil)`, which does not shut down. *Verified by:* Us `TestClose_NoPooledConnections` (HTTP/1, TLS, HTTP/2 × idle, interrupted, timed-out, post-close drain; open connections == 0 and registry empty **when `Close` returns**; wait bound 0; CI on 1.26 and 1.27) + Us `TestClose_InterruptedHTTP2ClosesConnection` + S/Us `TestClose_ProxyPaths` + Us `TestClose_RegistryEmptyBeforeReturn` + the registry tests `TestRegistry_ShutdownRacesDialInProgress`, `TestRegistry_DialReturnsAfterClosing`, `TestRegistry_ShutdownWakesSlotWaiters`, U+St `TestRegistry_NoGoroutineAdded` + Us `TestRetiredConnection_SlotLifetime` (normal and interrupted shutdown; no request past its attempt deadline; no slot released before its underlying `Close`; `RegistryStats() == (0, 0, 0)` when `Close` returns)

## Done when

- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-28: implemented and verified locally; committed on main, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**Scope.** Tests and harness only. The behaviour came with ticket 03:
- `Close` steps 1–6 (spec §4.7);
- `interrupt`;
- the worker's attempt-start check and exit path;
- the registry's closing-first shutdown (§4.6).

No production code changed in this ticket.

**Tests:**

| Criterion | Test |
| --- | --- |
| LIB-L1 | `TestClose_RefusesImmediately`: during the drain (nil, empty and non-empty messages, at fake time 0) and after `Close`; only the pre-Close message reaches the receiver. |
| LIB-L3 | `TestClose_InterruptedDrain`: C = 2 in flight, Q = 4 queued, 1 s deadline. `Close` returns at exactly 1 s, matching `ErrInterrupted` and `DeadlineExceeded`. 2 interrupted (category 2, `ErrInterrupted`) and 4 `ErrNotAttempted`, all at the deadline; the receiver saw 2 requests. |
| LIB-L4 | `TestOutcomeInvariant_Randomized`: 40 seeds mixing per-message ok / 500 / slow / hanging / reset receivers, C, Q, bursts and one or two `Close` calls with random deadlines. delivered + category 1 + category 2 + not attempted = admitted, counted through `onOutcome`. Each failure is reported once and only for an admitted message. Across the seeds: 410 admitted (132 delivered, 77 category 1, 155 category 2, 46 not attempted). |
| LIB-L5 | `TestClose_WaitsForBlockingHandler`: the context ends at 1 s, but `Close` returns only when the blocked handler returns (10 s). |
| LIB-L6 | `TestClose_Escalation`: a second `Close` with a 1 s deadline, or with an already-cancelled context, interrupts a drain started by a 1 h `Close`. Both calls return the same result, at 3 s and 2 s respectively. |
| LIB-L7 | `TestClose_OrderIndependentDeadlines`: d1 = 1 s, d2 = 3 s, both call orders; interrupted at d1. |
| LIB-L7, C2, L3 | `TestClose_InterruptsDuringPendingHandoff`: spec §5.10 steps 1–7, including the already-cancelled variant. |
| LIB-L8 | `TestClose_NoHandlerAfterReturn`: an atomic flag is set the moment each `Close` returns, and each handler checks it at start and end. Deadlines: already cancelled, 0, 50 ms, 1 s, 1 h. Concurrent calls, then repeated calls after shutdown. `Close(nil)` is an ordinary error and is outside the guarantee. |
| LIB-L9 | `TestClose_Repeated`: after a clean and an interrupted shutdown, `Close` with background, cancelled, expired and original contexts returns the identical result at fake time 0, with no change to outcomes, handler calls or requests. |
| LIB-C2 | `TestNotifyRacingClose`: nil returns equal the `onOutcome` total. Run in a bubble (healthy, slow, hanging; with and without an interrupt) and with real goroutines under `-race`. Every sender overlaps the start of `Close`. |
| LIB-T1 | `TestClose_NoPooledConnections`: {idle after deliveries, C interrupted, C timed out, early `Body.Close` of a 1 MiB body} × {HTTP/1, TLS with ALPN `http/1.1` only, TLS + HTTP/2}. `assertClosedClean` runs the moment `Close` returns (wait bound 0), then no net/http client-connection or library goroutine remains. |
| LIB-T1 | `TestClose_InterruptedHTTP2ClosesConnection`: 4 streams on one HTTP/2 connection; `Close` returns at exactly 1 s; the server sees one `StateClosed`. |
| LIB-T1 | `TestClose_RegistryEmptyBeforeReturn`: 48 seeds; deliveries, hanging, failing and slow receivers, dials gated (honouring or ignoring their context), timeouts and interrupts, on HTTP/1 and HTTP/2. |
| LIB-T1 | `TestClose_ProxyPaths`: see below. |
| LIB-T1 | In-package `TestRegistry_ShutdownRacesDialInProgress`, `TestRegistry_DialReturnsAfterClosing` and `TestRegistry_ShutdownWakesSlotWaiters`: slots held by tracked connections; slots freed by `CloseIdleConnections` on a real transport; a waiter refused at once while its slot stays held by an uncancellable dial. |
| LIB-T1 | External `TestRegistry_DialReturnsAfterClosingClient`, `TestRegistry_NoGoroutineAdded` and `TestRetiredConnection_SlotLifetime`: see below. |

**`TestClose_ProxyPaths` details:**
- Each case re-executes the test binary with its own proxy variables, after removing inherited proxy variables and `REQUEST_METHOD`, and sets an empty `NO_PROXY`. The target is `receiver.test`.
- Cases: an HTTP forward proxy (http target); CONNECT to h2 and to http/1.1 targets; SOCKS5 to http and https targets.
- In each case one message is delivered, the dial hook sees only the proxy's address, one attempt is interrupted, and `assertClosedClean` holds.
- Control runs fail as they should: with no proxy variable (a direct dial) and with the wrong proxy scheme.
- The test proxies (HTTP forward + CONNECT, and SOCKS5 per RFC 1928) use only the standard library.

**`TestRegistry_NoGoroutineAdded` details:**
- The goroutine profile, sampled every 10 ms through dials, deliveries and an interrupted shutdown, shows no goroutine created by registry code.
- After `Close`, only the test's and the receiver's goroutines remain (checked against an allow-list).
- Static check: `registry.go` has no `go` statement and does not import `time`.

**`TestRetiredConnection_SlotLifetime` details:**
- Retirement by idle GOAWAY and by GOAWAY with an active stream; C ∈ {1, 2, 4}; normal and interrupted shutdown.
- Asserted:
  - every delivery attempt ends within T;
  - every failure is category 2;
  - tokens = connections + dials ≤ C, and open sockets ≤ tokens, sampled every 100 ms;
  - peak sockets ≤ C;
  - `Close` is never delayed by the retired connection (0 s, or 1 s when interrupted);
  - `assertClosedClean`.
- Recorded, not asserted (C = 1, idle GOAWAY):
  - Go 1.26.11: "no new connection within T", 1 failure of 2; the retired connection keeps its slot (F7).
  - Go 1.27.4: "first new connection after 0s", 0 failures.

**Harness changes:**
- memnet `GateDials(gate, ignoreCtx)`: with `ignoreCtx`, an uncancellable dial that connects even after its context ends;
- the raw HTTP/2 receiver's `h2Hold`;
- `receiver.test` as a second DNS name on the test certificate;
- `goroutineStacks` shared with `checkHandlerStacks`;
- in-package `pipeHTTPServer` (an HTTP server over `net.Pipe`, whose connections take 1 ms to close).

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build;
- `go test ./...` (≈ 2.6 s);
- `-race` × 3 (≈ 55–62 s);
- 20 repeated runs (≈ 45–47 s);
- ticket 09's tests 50 times plain and 10 times under `-race`;
- LANG-1/2/3.

The randomised registry test logs `http: TLS handshake error from pipe: EOF` from the receiver when a dial is interrupted mid-handshake. That is expected.

**Mutation check** (Go 1.26.11, temporary edits, all restored). The no-op control passed. A deadlock panic is synctest's report of the genuine hang or leaked goroutine that mutation causes. Results:

| # | Mutation | Result |
| --- | --- | --- |
| 1 | §4.7 step-4 priority interrupt removed | **survives 50 runs: an equivalent mutant**, see below |
| 2 | first `Close` waits for handoffs before its context (the old revision) | caught, 3 failing |
| 3 | interrupt doesn't cancel attempts | caught, 34 failing |
| 4 | queued messages attempted after interrupt | caught, 10 failing |
| 5 | `Close` returns at its deadline without waiting for `done` | caught, 90 failing |
| 6 | result recomputed per call | caught, 8 failing |
| 7 | shutdown doesn't close tracked connections | caught (deadlock) |
| 8 | shutdown doesn't cancel dials in progress | caught (deadlock) |
| 9 | slot waiters not woken first | caught, 2 failing (the new "woken while the slot stays held" subtest) |
| 10 | late connection not closed | caught (deadlock) |
| 11 | shutdown doesn't wait for `drained` | caught, 19 failing |
| 12 | registry shutdown after `done` | caught, 27 failing |
| 13 | registry starts a goroutine | caught, 3 failing |
| 14 | Notify admits after `Close` started | caught by production's "send on closed channel" panic |
| 15 | `ProxyFromEnvironment` dropped | caught, 11 failing |
| 16 | handler not awaited | caught, 20 failing |
| 17 | interrupted shutdown reports nil | caught, 30 failing |
| 18 | trigger not recorded | caught, 26 failing |
| 20 | `CloseIdleConnections` before closing is set | caught on 8 of 8 single runs: 5 by "base dialer called 3 times, want 2", 3 by the mutated shutdown hanging until the test timeout |

**Mutation 1, the equivalent mutant.** §4.7 step 4 exists so that "an already-expired context never loses a random `select` race against `done`". In this implementation that race can't happen:
- `exit()` sets `finished` under `mu` before `close(done)`, so whenever `done` is ready, `interrupt` is already a no-op;
- when `done` isn't ready, the step-5 `select` can only take `ctx.Done()`, which interrupts at the same instant;
- the first caller already interrupts at step 3.2.

Step 4 is therefore defensive and has no observable effect. Both reviews agreed. The already-cancelled escalation case is still tested.

**Review** (standards and spec axes). Fixed:
- `Fatalf` while a gated dial or the workers were still blocked (cleanups now release the gates; `Errorf` in the randomised test);
- the client-level late-dial variant moved out of the in-package test, onto the public seams (`GateDials`, `assertClosedClean`);
- duplicated hanging-receiver and body helpers replaced by `behaving(hanging)` and `bodyOf`;
- a scenario keyed on its display name (now a `wantErr`-style field, and the interrupted case checks its result);
- transports picked by name;
- ctx-first parameters and error-last results;
- glossary wording ("receiver", "delivery attempt");
- a version-specific comment;
- registry client tests split into their own file;
- the spec gaps:
  - SlotLifetime: open sockets ≤ tokens, and the slot-hold time logged;
  - waiters: the `CloseIdleConnections` path;
  - NoGoroutineAdded: the "only the test's goroutines" allow-list;
  - LIB-L8: repeated `Close` after shutdown;
  - the interrupted in-flight case: its result is checked.

**Flaky tests found and fixed while stressing:**
- the racing test could finish before `Close` started (each sender now runs until it has seen `ErrClosed`);
- the goroutine test could end with an interrupted slow receiver handler still asleep (fake time now settles it).

**2026-11-28: CI green; ticket completed.**
- Commit `2b04f0a` ("Test shutdown under deadlines and connection closure (ticket 09)") is on origin/main.
- GitHub Actions run #11 (attempt 1) for `2b04f0a`, https://github.com/ota-fayz/refurbed-notifier/actions/runs/46174435452. All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- Checked, 12 boxes in all:
  - all 10 acceptance criteria: LIB-L1, L3, L4, L5, L6, L7, L8, L9, C2, T1;
  - both Done-when items.
- Unchanged:
  - the local verification above;
  - the mutation results (18 of 19 real mutations caught; mutation 1, the §4.7 step-4 check, documented as an equivalent mutant; the no-op control passed);
  - the `Close(nil)` clarification in "What to build", LIB-L8 and LIB-T1.

