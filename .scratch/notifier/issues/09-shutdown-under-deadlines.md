# 09: Shutdown under deadlines

**What to build:** `Close(ctx)` honours its context throughout. When the context ends, the client interrupts in-flight delivery attempts (cause `ErrInterrupted`) and gives queued messages `ErrNotAttempted`. Context expiry cannot forcibly stop an `ErrorHandler` that is already running and blocked: Close waits for that handler to return before shutdown can finish. A second Close with an earlier deadline escalates, and the pending-handoff race is handled without an extra goroutine. Every admitted message gets exactly one outcome. After a `Close(ctx)` with a non-nil context returns, no handler is running and none will start, and a repeated Close returns the same result. After a valid, completed shutdown, no pooled connection survives. _(Spec revision 3, F1 and OQ-8:)_ the last worker runs the registry's **closing-first** shutdown before `done` is closed:
1. set closing, which wakes and refuses slot waiters;
2. `CloseIdleConnections` outside the registry mutex;
3. cancel in-flight dials;
4. close the remaining connections;
5. wait until connections, dials and slot tokens are all zero.

So no connection remains when `Close` returns, on HTTP/1, TLS, HTTP/2 and proxy paths alike, with no post-`Close` cleanup window. A retiring HTTP/2 connection's slot retention (up to `IdleConnTimeout` on Go 1.26) never delays `Close`, because shutdown closes it directly. `Close(nil)` returns an ordinary error immediately. It does not change the client's lifecycle state and does not join shutdown, so none of these shutdown guarantees follow from it.

**Blocked by:** 05 (Admission budget and refusals), 06 (Delivery failures reach the handler), 08 (HTTPS, HTTP/2, Basic auth and the header limit)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.4, §4.6 ("Connection registry"), §4.7, §4.8, §5.10, §5.11

**Note:** blocked by 08 (added 2026-11-28) because the HTTP/2 and HTTPS variants below need ticket 08's in-memory TLS harness and raw HTTP/2 receiver.

## Acceptance criteria

- [ ] **LIB-L1**: **Closed-client admission** (D6): after Close has started, every Notify returns the closed error immediately. *Verified by:* Us `TestClose_RefusesImmediately` (during drain and after)
- [ ] **LIB-L3**: **Interrupted drain** (D6): when the context expires, in-flight attempts are interrupted and queued messages are not attempted. *Verified by:* Us `TestClose_InterruptedDrain`
- [ ] **LIB-L4**: **Outcome invariant** (D6): delivered + delivery failed + not attempted equals admitted, for every mix and timing. *Verified by:* Us `TestOutcomeInvariant_Randomized` (seeded mixes; `onOutcome`)
- [ ] **LIB-L5**: **Handler delays shutdown** (D6): a blocking handler delays Close past an expired context. *Verified by:* Us `TestClose_WaitsForBlockingHandler`
- [ ] **LIB-L6**: **Escalation** (D7): a second concurrent Close with a short deadline interrupts a drain started by a long one. *Verified by:* Us `TestClose_Escalation`
- [ ] **LIB-L7**: **Order-independence** (D7): with deadlines `d1 < d2`, the drain is interrupted at about `d1` whichever call came first. *Verified by:* Us `TestClose_OrderIndependentDeadlines` (both call orders) + Us `TestClose_InterruptsDuringPendingHandoff` (§5.10)
- [ ] **LIB-L8**: **No handler after close** (D7): no handler starts or is still running after any `Close(ctx)` with a non-nil context returns. `Close(nil)` returns an ordinary error immediately, without joining shutdown, and gives no such guarantee. *Verified by:* Us `TestClose_NoHandlerAfterReturn` (non-nil contexts only; atomic flag set on each return; the handler asserts it is unset)
- [ ] **LIB-L9**: **Repeated close** (D7): after shutdown, Close returns the same result immediately with no other effect. *Verified by:* Us `TestClose_Repeated`
- [ ] **LIB-C2**: **Notify racing with close** (D12): nil returns equal the total of terminal outcomes. *Verified by:* Ur+Us `TestNotifyRacingClose` (nil returns == `onOutcome` total) + Us `TestClose_InterruptsDuringPendingHandoff` (the pending admission still gets exactly one outcome)
- [ ] **LIB-T1**: **No pooled connection after close** (AD5 H7): after a valid, completed shutdown (a `Close(ctx)` with a non-nil context has returned), every dialled connection is closed, allowing a bounded wait for the transport's asynchronous body cleanup. Not applicable to `Close(nil)`, which does not shut down. *Verified by:* Us `TestClose_NoPooledConnections` (HTTP/1, TLS, HTTP/2 × idle, interrupted, timed-out, post-close drain; open connections == 0 and registry empty **when `Close` returns**; wait bound 0; CI on 1.26 and 1.27) + Us `TestClose_InterruptedHTTP2ClosesConnection` + S/Us `TestClose_ProxyPaths` + Us `TestClose_RegistryEmptyBeforeReturn` + the registry tests `TestRegistry_ShutdownRacesDialInProgress`, `TestRegistry_DialReturnsAfterClosing`, `TestRegistry_ShutdownWakesSlotWaiters`, U+St `TestRegistry_NoGoroutineAdded` + Us `TestRetiredConnection_SlotLifetime` (normal and interrupted shutdown; no request past its attempt deadline; no slot released before its underlying `Close`; `RegistryStats() == (0, 0, 0)` when `Close` returns)

## Done when

- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
