# 05: Admission budget and refusals

**What to build:** Notify enforces the exact Q + C admission budget under the ledger mutex and refuses at once and distinguishably when it can't admit: too large, closed, queue full, in that order. Refusals allocate nothing retained. In-flight attempts and connections stay bounded under any burst, and the whole path is race-free.

**Blocked by:** 03 (Library tracer bullet: one message delivered end to end), 08 (HTTPS, HTTP/2, Basic auth and the header limit)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.2, §4.4, §4.5, §4.8

## Acceptance criteria

### Checkpoint 1: admission budget and ledger invariants

- [ ] **LIB-Q1**: **Queue capacity configuration** (D26): capacity 0 or omitted selects the default; an explicit value is honoured exactly. *Verified by:* Us `TestQueueCapacity_DefaultAndExplicit`
- [ ] **LIB-Q2**: **Q counts waiting, not in flight** (D26): exactly C in flight plus Q waiting are admitted; the next is refused. *Verified by:* Us `TestAdmissionBudget_Exact` (`synctest.Wait` after each release)
- [ ] **LIB-Q3**: **Count, not bytes** (D26): Q empty messages and Q maximum-size messages fill the queue equally. *Verified by:* Us `TestAdmissionBudget_CountNotBytes`
- [ ] **LIB-NIL4**: **nil uses the budget** (D25, D26): with C workers busy, Q nil messages fill the queue and the next is refused. *Verified by:* Us `TestNil_UsesBudget`
- [ ] **LIB-N1**: Notify returns promptly even against a never-responding receiver at full capacity. *Verified by:* Us `TestNotify_NonBlockingWhenFull` (fake clock doesn't advance; no deadlock) + U real-time bound over 10⁴ calls
- [ ] **LIB-N2**: A burst far larger than capacity: no crash or deadlock, bounded memory, every message refused or given exactly one outcome. *Verified by:* Us `TestBurst_BoundedAndAccounted` (N = 100·(Q+C); peak `Unfinished()` ≤ Q+C; refused + outcomes == N)

### Checkpoint 2: admission error precedence

- [ ] **LIB-F3**: **Notify shape** (D12): one call takes exactly one `[]byte` and returns nil (admitted) or a distinguishable admission error. *Verified by:* Us `TestNotify_ReturnShape`
- [ ] **LIB-F3a**: **Admission-error precedence** (D11, D12, AD4 P8): too large, then closed, then queue full, in that order. *Verified by:* Us `TestNotify_AdmissionPrecedence` (table: {oversized, valid} × {open+capacity, open+full, draining, finished})
- [ ] **LIB-F6a**: **Admission error** (D1): at capacity, Notify returns an explicit admission error immediately. *Verified by:* Us `TestNotify_QueueFullImmediate` (the caller mutates its buffer; the receiver never sees it)
- [ ] **LIB-P3**: **Maximum size** (D11): exactly `S` bytes is admitted; `S+1` is refused at once with the too-large error. *Verified by:* Us `TestMaxMessageSize`
- [ ] **LIB-NIL1**: **nil vs empty, admission** (D25): `nil` and `[]byte{}` return identical results on a free queue, a full queue and a closed client. *Verified by:* Us `TestNil_AdmissionParity`

### Checkpoint 3: allocation guarantees

- [ ] **LIB-P4**: **Bounded admission allocation** (D11, AC1): refused Notify calls against a full queue retain nothing beyond the budget. *Verified by:* U `TestRefusedNotify_ZeroAllocs` (`AllocsPerRun`) + Ur `TestRefusalStorm_RetainedWithinBudget`

### Checkpoint 4: concurrency and race tests

- [ ] **LIB-C1**: **Concurrent notify** (D12): many goroutines calling Notify report no data races under `-race`. *Verified by:* Ur `TestConcurrentNotify_Race`
- [ ] **LIB-N3**: **Bounded in-flight attempts** (D9): at most C attempts are in flight at once. *Verified by:* Us `TestInFlightBound`
- [ ] **LIB-N4**: **Bounded connections** (D9): active plus idle TCP connections stay below a bound that does not grow with burst size. The connection registry's C-slot semaphore enforces the strict bound **open sockets + in-flight dials ≤ C** for both HTTP/1 and HTTP/2 (spec §4.6, revision 3, OQ-8). *Verified by (gating):*
  - **HTTP/1 variants of `TestConnectionBound`** (Us, spec §5.11), implemented in this ticket: fast, slow, hanging and close-per-response receivers; C ∈ {1, 2, 4, 16}; N and 4N messages; peak underlying sockets ≤ C and peak sockets + in-flight reservations ≤ C.
  - **HTTP/2 variants of `TestConnectionBound`**, implemented in ticket 08 (this ticket is blocked by 08): server stream limits 1, 2 and ≥ C, with the same assertions.
  - **Core registry/semaphore invariants**, implemented in ticket 03 (in-package): `TestRegistry_SlotWaitHonoursAttemptDeadline` and `TestRegistry_SlotReleasedAfterUnderlyingClose`.
  - _Not gating here:_ `TestRetiredConnection_SlotLifetime` and `TestRegistry_ShutdownWakesSlotWaiters` are shutdown and connection-lifecycle tests. They are implemented in ticket 09 and verify LIB-T1 there.

## Done when

- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
