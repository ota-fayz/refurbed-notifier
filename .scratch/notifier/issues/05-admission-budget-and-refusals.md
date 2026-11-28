# 05: Admission budget and refusals

**What to build:** Notify enforces the exact Q + C admission budget under the ledger mutex and refuses at once and distinguishably when it can't admit: too large, closed, queue full, in that order. Refusals allocate nothing retained. In-flight attempts and connections stay bounded under any burst, and the whole path is race-free.

**Blocked by:** 03 (Library tracer bullet: one message delivered end to end), 08 (HTTPS, HTTP/2, Basic auth and the header limit)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.2, §4.4, §4.5, §4.8

## Acceptance criteria

### Checkpoint 1: admission budget and ledger invariants

- [x] **LIB-Q1**: **Queue capacity configuration** (D26): capacity 0 or omitted selects the default; an explicit value is honoured exactly. *Verified by:* Us `TestQueueCapacity_DefaultAndExplicit`
- [x] **LIB-Q2**: **Q counts waiting, not in flight** (D26): exactly C in flight plus Q waiting are admitted; the next is refused. *Verified by:* Us `TestAdmissionBudget_Exact` (`synctest.Wait` after each release)
- [x] **LIB-Q3**: **Count, not bytes** (D26): Q empty messages and Q maximum-size messages fill the queue equally. *Verified by:* Us `TestAdmissionBudget_CountNotBytes`
- [x] **LIB-NIL4**: **nil uses the budget** (D25, D26): with C workers busy, Q nil messages fill the queue and the next is refused. *Verified by:* Us `TestNil_UsesBudget`
- [x] **LIB-N1**: Notify returns promptly even against a never-responding receiver at full capacity. *Verified by:* Us `TestNotify_NonBlockingWhenFull` (fake clock doesn't advance; no deadlock) + U real-time bound over 10⁴ calls
- [x] **LIB-N2**: A burst far larger than capacity: no crash or deadlock, bounded memory, every message refused or given exactly one outcome. *Verified by:* Us `TestBurst_BoundedAndAccounted` (N = 100·(Q+C); peak `Unfinished()` ≤ Q+C; refused + outcomes == N)

### Checkpoint 2: admission error precedence

- [x] **LIB-F3**: **Notify shape** (D12): one call takes exactly one `[]byte` and returns nil (admitted) or a distinguishable admission error. *Verified by:* Us `TestNotify_ReturnShape`
- [x] **LIB-F3a**: **Admission-error precedence** (D11, D12, AD4 P8): too large, then closed, then queue full, in that order. *Verified by:* Us `TestNotify_AdmissionPrecedence` (table: {oversized, valid} × {open+capacity, open+full, draining, finished})
- [x] **LIB-F6a**: **Admission error** (D1): at capacity, Notify returns an explicit admission error immediately. *Verified by:* Us `TestNotify_QueueFullImmediate` (the caller mutates its buffer; the receiver never sees it)
- [x] **LIB-P3**: **Maximum size** (D11): exactly `S` bytes is admitted; `S+1` is refused at once with the too-large error. *Verified by:* Us `TestMaxMessageSize`
- [x] **LIB-NIL1**: **nil vs empty, admission** (D25): `nil` and `[]byte{}` return identical results on a free queue, a full queue and a closed client. *Verified by:* Us `TestNil_AdmissionParity`

### Checkpoint 3: allocation guarantees

- [x] **LIB-P4**: **Bounded admission allocation** (D11, AC1): refused Notify calls against a full queue retain nothing beyond the budget. *Verified by:* U `TestRefusedNotify_ZeroAllocs` (`AllocsPerRun`) + Ur `TestRefusalStorm_RetainedWithinBudget`

### Checkpoint 4: concurrency and race tests

- [x] **LIB-C1**: **Concurrent notify** (D12): many goroutines calling Notify report no data races under `-race`. *Verified by:* Ur `TestConcurrentNotify_Race`
- [x] **LIB-N3**: **Bounded in-flight attempts** (D9): at most C attempts are in flight at once. *Verified by:* Us `TestInFlightBound`
- [x] **LIB-N4**: **Bounded connections** (D9): active plus idle TCP connections stay below a bound that does not grow with burst size. The connection registry's C-slot semaphore enforces the strict bound **open sockets + in-flight dials ≤ C** for both HTTP/1 and HTTP/2 (spec §4.6, revision 3, OQ-8). *Verified by (gating):*
  - **HTTP/1 variants of `TestConnectionBound`** (Us, spec §5.11), implemented in this ticket: fast, slow, hanging and close-per-response receivers; C ∈ {1, 2, 4, 16}; N and 4N messages; peak underlying sockets ≤ C and peak sockets + in-flight reservations ≤ C.
  - **HTTP/2 variants of `TestConnectionBound`**, implemented in ticket 08 (this ticket is blocked by 08): server stream limits 1, 2 and ≥ C, with the same assertions.
  - **Core registry/semaphore invariants**, implemented in ticket 03 (in-package): `TestRegistry_SlotWaitHonoursAttemptDeadline` and `TestRegistry_SlotReleasedAfterUnderlyingClose`.
  - _Not gating here:_ `TestRetiredConnection_SlotLifetime` and `TestRegistry_ShutdownWakesSlotWaiters` are shutdown and connection-lifecycle tests. They are implemented in ticket 09 and verify LIB-T1 there.

## Done when

- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-28: implemented and verified locally; committed on main, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**Scope.** Tests only. The admission behaviour came with ticket 03:
- `reserve` / `handoff` (spec §4.4 steps 1–11);
- the release only after the handler returns, in `worker`;
- the registry's C-slot semaphore.

No production code changed in this ticket.

**Tests** (`admission_test.go` unless noted):

| Checkpoint | Criterion | Test |
| --- | --- | --- |
| 1 | LIB-Q1 | `TestQueueCapacity_DefaultAndExplicit`: with C workers held, 0 → exactly 1 024 more admitted; 1 → 1; 7 → 7. |
| 1 | LIB-Q2 | `TestAdmissionBudget_Exact`: exactly Q beyond the C in flight. Then, four times, one release + `synctest.Wait` frees exactly one place. A failure whose handler is still blocked keeps its place, and `Unfinished()` = Q + C until the handlers return. |
| 1 | LIB-Q3 | `TestAdmissionBudget_CountNotBytes`: Q empty and Q S-byte messages each fill the queue. |
| 1 | LIB-NIL4 | `TestNil_UsesBudget`: Q nil messages fill it; all C + Q are delivered. |
| 1 | LIB-N1 | `TestNotify_NonBlockingWhenFull`: 1 000 refusals take 0 fake time. A real-time subtest makes 10⁴ refusals against a never-answering receiver: ≈ 0.8–1.5 ms in total, slowest call ≈ 200 ns (bounds 2 s / 100 ms). |
| 1 | LIB-N2 | `TestBurst_BoundedAndAccounted`: the `held` subtest is the exact high-water mark, and `completing` gives the accounting (N = 100·(Q + C) = 2 000; refused + outcomes = N). See the high-water-mark correction below. |
| 2 | LIB-F3a | `TestNotify_AdmissionPrecedence`: the full {oversized, valid} × {open with free places, open with the budget full, draining, finished} table. Draining is also full, so checking the budget before the state is detected. |
| 2 | LIB-F3 | `TestNotify_ReturnShape`: the signature is checked at compile time; the three sentinels are mutually distinct; one call of each kind; admission errors give no outcome and no handler call. |
| 2 | LIB-F6a | `TestNotify_QueueFullImmediate`: refusal at fake time 0; the caller then changes its buffer; the receiver sees neither the refused nor the changed content. |
| 2 | LIB-P3 | `TestMaxMessageSize`: S = 1 000 and the default 65 536; exactly S is delivered; S + 1 → `ErrMessageTooLarge` and is never sent. |
| 2 | LIB-NIL1 | `TestNil_AdmissionParity`: nil and `[]byte{}` both give the expected result in all four states. |
| 3 | LIB-P4 | `TestRefusedNotify_ZeroAllocs`: `AllocsPerRun` = 0 for queue full, too large and closed. |
| 3 | LIB-P4 | `TestRefusalStorm_RetainedWithinBudget`: 32 000 refused 1 MiB calls from 16 goroutines; see below. |
| 4 | LIB-C1 | `TestConcurrentNotify_Race`: 32 goroutines × 200 calls, with `Close` racing part-way. Only nil / `ErrQueueFull` / `ErrClosed`, and one outcome per admitted message; clean under `-race`. |
| 4 | LIB-N3 | `TestInFlightBound`: C = 1, 4 and the default 16 (from 0); 50·C messages; peak held at the receiver is exactly C. Negative C is rejected in `TestConfigValidation` (ticket 04). |
| 4 | LIB-N4 | `TestConnectionBound`, moved to `connbound_test.go`; see below. |

**`TestRefusalStorm_RetainedWithinBudget` details:**
- It runs in a bubble, so `synctest.Wait` settles the in-flight transfers before each heap reading.
- The client retains ≈ 4.18–4.31 MB against a budget of (Q + C) × S + 512 KiB = 4.72 MB. The receiver's records of the C bodies it has read are subtracted.
- The storm alone changes the heap by −66 KB to +31 KB; the bound is < S/4.

**`TestConnectionBound` details:**
- Variants: HTTP/1, and HTTP/2 with stream limits 1, 2 and 100 (unchanged from ticket 08).
- Receivers: fast, slow, hanging, and close-per-response (`Connection: close`).
- C ∈ {1, 2, 4, 16}; N and 4N (25 and 100 per worker; 5 and 20 when hanging). 128 subtests.
- Peak sockets + dials in progress ≤ C.
- `RegistryStats` is checked at every quiet point: tokens ≤ C and tokens = connections + dials.
- With close-per-response, the test also asserts that connections were retired.

**Spec §4.4 review:**
- Production order matches steps 1–11: zero client, size (no lock), state, budget, `unfinished++` / `inProgress++` under `mu`, copy after the reservation, a send that never blocks, handoff completion.
- These tests verify: steps 2, 4 and 5 and their order; step 6 exactness; step 8 (allocation only after reservation, and the 0-byte refusal note); step 9 indirectly (bursts never block); "terminal outcome complete after the handler returns".
- Covered elsewhere: step 1 (zero client, ticket 04 LIB-F6i), and the handoff-completion rule and Notify-racing-Close sequence (ticket 03 in-package tests; the shutdown side is ticket 09).

**Harness changes:**
- `holdingReceiver` and `newHeldEnv`: on cleanup, also after a `Fatalf`, it releases the receiver and closes the client.
- `receiverBehaviour` / `behaving` moved to `harness_test.go`; `slow` reuses `slowReceiver`.
- `streamLimit` moved to `tls_harness_test.go`.

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build;
- `go test ./...` (≈ 2.2–2.4 s);
- `-race` × 3 (≈ 36 s);
- 20 repeated runs (≈ 42 s);
- LANG-1/2/3.

**Mutation check** (Go 1.26.11, temporary edits, all restored). All 16 were caught, every one by clean failures: no deadlock panic, no timeout, no build failure. The no-op control passed. The number of failing tests or subtests for each:

| # | Mutation | Failing |
| --- | --- | --- |
| 1 | budget Q + C + 1 | 22 |
| 2 | in-flight counted against Q | 25 |
| 3 | budget one short | 25 |
| 4 | state checked before size | 3 |
| 5 | budget checked before state | 4 |
| 6 | no budget check | 23 |
| 7 | size limit off by one | 10 |
| 8 | copy before reserve | 2 |
| 9 | refused copies retained | 2 |
| 10 | place freed before the handler returns | 2 |
| 11 | C + 1 workers | 9 |
| 12 | default Q 1 000 | 2 |
| 13 | default C 15 | 2 |
| 14 | `reserve` without the ledger mutex | 15 race reports under `-race` |
| 15 | 2C semaphore, HTTP/1 variants | 3 |
| 16 | budget leaks one place | 15 |

**Review** (standards and spec axes). Fixed:
- precedence couldn't detect budget-before-state (draining now also full; mutation 5 added);
- NIL1 compared results only with each other, not with expected values;
- the P4 bound was loose (now (Q + C) × S + 512 KiB, the receiver's records subtracted);
- a misleading F6a comment;
- `Fatalf` while requests or handlers were held (a cleanup now releases and closes, and the allocation check fails fast rather than filling the work channel);
- glossary terms ("capacity", "payload");
- a duplicate concurrency gauge (now `receiver.MaxInFlight`);
- the repeated state list;
- shared helpers moved into the harness files.

**Limitations:**
- LIB-N2: superseded by the high-water-mark correction below.
- The P4 heap bound includes a fixed 512 KiB allowance, measured overhead ≈ 0.1 MB.
- The N1 real-time bounds are deliberately generous, for CI machines.

**2026-11-28: high-water-mark correction (LIB-N2); committed on main separately, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**Finding.** The original `TestBurst_BoundedAndAccounted` used a receiver that answers after 10 ms, and its senders slept 1 ms every 50 calls. Workers therefore completed messages during the burst. A completion could land between an admission and the `Unfinished()` sample that followed it, so the sampled maximum was only a **lower bound** on the true peak. It did not prove the Q + C bound. No production invariant was violated.

**`held` subtest (new): the exact high-water mark.**
- **No completions during a round.** The receiver holds every request; `holdingReceiver.release` lets exactly one through, and nothing calls it during a round. No message can reach an outcome, so `Unfinished()` can only rise, and its value after the round is the round's high-water mark. The test also asserts that the outcome count is unchanged across each round.
- **Each round.** 32 goroutines, released together by a start barrier, make 50 calls each (1 600 calls). Exactly as many must be admitted as there are free places, the rest must get `ErrQueueFull`, and `Unfinished()` must end at **exactly Q + C** (20), never higher. An overshoot could not be undone without a completion, so it would show in both checks.
- **Between rounds.** The test releases an exact number of held requests (0, 1, 3, C, 2), then calls `synctest.Wait`. It asserts that exactly that many new outcomes exist and exactly that many places are free before the next round starts.
- **At the end.** After `releaseAll` and `Close`, outcomes = Q + C + released: every admitted message has exactly one outcome.

**`completing` subtest (the original run).** It stays for exact outcome accounting with completions during the burst: refused + outcomes = N, and both are non-zero. Its `Unfinished()` maximum is now named and documented as a lower bound.

**Mutation check** (Go 1.26.11, rerun against the final tests, all files restored). All 17 were caught, every one by clean failures: no deadlock panic, no timeout, no build failure. The no-op control passed. Failing tests or subtests for each:

| # | Mutation | Failing |
| --- | --- | --- |
| 1 | budget Q + C + 1 | 24 |
| 2 | in-flight counted against Q | 27 |
| 3 | budget one short | 27 |
| 4 | state checked before size | 3 |
| 5 | budget checked before state | 4 |
| 6 | no budget check | 25 |
| 7 | size limit off by one | 10 |
| 8 | copy before reserve | 2 |
| 9 | refused copies retained | 2 |
| 10 | place freed before the handler returns | 2 |
| 11 | C + 1 workers | 11 |
| 12 | default Q 1 000 | 2 |
| 13 | default C 15 | 2 |
| 14 | `reserve` without the ledger mutex | 15 race reports under `-race` |
| 15 | 2C semaphore, HTTP/1 variants | 3 |
| 16 | budget leaks one place | 17 |
| 17 | check-then-act gap (new) | 3 |

**Mutation 17, the check-then-act gap.** The budget is checked, `mu` is released and re-acquired, and then the count is raised. Every access stays under `mu`, so the **race detector cannot see it**: under `-race`, `TestConcurrentNotify_Race`, `TestRefusalStorm_RetainedWithinBudget` and `TestRefusedNotify_ZeroAllocs` all pass with it. In a focused 50-run check, `held` caught it in 50 of 50 runs, plain and under `-race` (32–40 admitted for 20 free places). The sampled `completing` subtest caught it in 48 of 50. Budget Q + C + 1 was caught in 50 of 50 runs by both.

**Verification.** On Go 1.26.11 and 1.27.4, all of these pass:
- gofmt, vet, build;
- `go test ./...` (≈ 2.2–2.4 s);
- `-race` × 3 (≈ 36–37 s);
- 20 repeated runs (≈ 42–43 s);
- `TestBurst_BoundedAndAccounted` 50 times plain and 50 times under `-race`;
- LANG-1/2/3.

**Diff review:**
- Only `admission_test.go` and this ticket file changed; no production Go file changed.
- All 117 acceptance criteria remain assigned exactly once.
- No other ticket and no dependency changed.

**2026-11-28: CI green; ticket completed.**
- Commits on origin/main:
  - `df7f3a8`, "Test the admission budget and refusals (ticket 05)";
  - `64488a2`, "Prove the Q + C bound with an exact high-water-mark burst test (ticket 05)".
- Both were pushed together, so the CI run for the head commit covers both: GitHub Actions run #9 (attempt 1) for `64488a2`, https://github.com/ota-fayz/refurbed-notifier/actions/runs/46165029975.
- All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- Checked:
  - all 15 acceptance criteria: LIB-Q1, Q2, Q3, NIL4, N1, N2, F3, F3a, F6a, P3, NIL1, P4, C1, N3, N4;
  - both Done-when items.
- The local verification, the complete 17-mutation results and the high-water-mark evidence above are unchanged.

