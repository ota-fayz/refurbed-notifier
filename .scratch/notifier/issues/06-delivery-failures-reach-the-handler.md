# 06: Delivery failures reach the handler

**What to build:** When an attempt fails, the caller's handler receives exactly one `Failure` carrying the payload and a classified cause: `*HTTPStatusError` (category 1) for any non-2xx status, or `*TransportError` (category 2) for no valid response or a timeout at T. Each admitted message gets exactly one application-level attempt, and at most C handlers run at once. _(Spec revision 3:)_ with one-shot bodies the transport never resends after a body byte was read, so a reused HTTP/1 connection that fails before writing is a category-2 failure. An attempt that waits for a connection slot until its deadline T is also category 2, and it is never sent (OQ-8).

**Blocked by:** 03 (Library tracer bullet: one message delivered end to end)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.2, §4.5, §4.6, §5.11

## Acceptance criteria

- [x] **LIB-F6b**: **Delivery error** (D2, D4): each failed attempt invokes the handler exactly once. *Verified by:* Us `TestDeliveryError_OncePerFailure`
- [x] **LIB-F6c**: **Error-stage separation** (D2): admission errors appear only as Notify's return value; delivery errors only through the handler. *Verified by:* Us `TestErrorStageSeparation` (unique payloads; cross-check of the two sets)
- [x] **LIB-F6d**: **Bounded handler concurrency** (D2): at most C handler invocations run at once; no goroutine per failure. *Verified by:* Us `TestHandlerConcurrencyBound` (peak ≤ C) + U `TestNoGoroutinePerFailure` (pprof stack check)
- [x] **LIB-F6e**: **One application-level attempt** (D3): each admitted message produces exactly one POST. *Verified by:* Us `TestOneAttemptPerAdmission` (500 and reset receivers: requests == admitted == handler calls) + Us `TestHTTP1_ReusedConnPreWriteFailureIsCat2`. The HTTP/2 no-replay tests for this criterion land with ticket 08.
- [x] **LIB-F6f**: **Success classification** (D4, AD5): 2xx is delivered; every other status code is category 1 with its exact code. *Verified by:* Us `TestClassification_StatusSample` (200, 201, 204, 299, 301, 302, 307, 308, 400, 404, 429, 500, 503; each 3xx also with a malformed `Location`: still cat 1 with the exact code)
- [x] **LIB-F6g**: **No-response classification** (D4, D5): closed port, accept-then-silence and a reset before the response are category 2. *Verified by:* Us `TestClassification_NoValidResponse` (a, b, c)
- [x] **LIB-F6h**: **Attempt time limit** (D5): a never-answering receiver fails each attempt at T. *Verified by:* Us `TestAttemptTimeout_FailsAtT` (handler at start + T under fake time)
- [x] **LIB-NIL3**: **nil vs empty, failure report** (D25): with a failing receiver, the handler gets a payload of `len == 0` for both. *Verified by:* Us `TestNil_FailureLenZero`
- [x] **LIB-C3**: **Duplicate payloads** (D12): identical content submitted twice with one copy failing gives exactly one handler call. *Verified by:* Us `TestDuplicatePayloads`

## Done when

- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-28: implemented and verified locally; committed on main, not pushed; CI pending.**

**Scope.** Tests and harness only. The behaviour came with ticket 03:
- handler calls on the worker (`worker.go`);
- `classify`, `drain` and `newTransportError` (`transport.go`, `errors.go`).

A spec review found no discrepancy against §4.2, §4.5 and §4.6. No production code changed in this ticket.

**Tests:**

| Criterion | Test |
| --- | --- |
| LIB-F6b | `TestDeliveryError_OncePerFailure` |
| LIB-F6c | `TestErrorStageSeparation`: unique payloads, with each refusal's exact sentinel asserted |
| LIB-F6d | `TestHandlerConcurrencyBound` (peak == C) and `TestNoGoroutinePerFailure` (the spec §5.3 goroutine-profile check). Exactly C stacks run `(*Client).worker`, and the `(*blockingHandler).handle` frame appears only inside them. |
| LIB-F6e | `TestOneAttemptPerAdmission` (500 and reset receivers: requests == admitted == handler calls) and `TestHTTP1_ReusedConnPreWriteFailureIsCat2` |
| LIB-F6f | `TestClassification_StatusSample`: the 13 listed codes, plus a malformed `Location` for each 3xx; the expected outcome for each is written out as a literal |
| LIB-F6g | `TestClassification_NoValidResponse`: (a) a closed port; (b) accept, then silence until T; (c) a reset before any response byte, a close inside the status line, and a close mid-body. All are category 2 and never `HTTPStatusError`. |
| LIB-F6h | `TestAttemptTimeout_FailsAtT`: C = 2 with four messages; failures at exactly T, T, 2T, 2T; matches `DeadlineExceeded`, not `ErrInterrupted` |
| LIB-NIL3 | `TestNil_FailureLenZero` |
| LIB-C3 | `TestDuplicatePayloads` |

The HTTP/2 no-replay tests for LIB-F6e land with ticket 08, as planned.

**Harness additions** (spec §5.3):
- `memnet.FailNextWrite(i)`: the i-th dialled connection's next `Write` fails with 0 bytes written;
- `memnet.Refuse`, used for (a);
- `serveRaw` and `writeThenClose`, raw receivers that keep reading while they write (harness rule 4);
- the receiver re-attaches the body it read, so response scripts can choose an answer by payload;
- shared helpers: `always500`, `bodyOf`, `failureMessages`, `requestBodies`, `isCategory2`.

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build, `go test ./...`;
- `-race` × 5;
- 50 repeated runs;
- LANG-1/2/3.

**Mutation check** (temporary edits, all restored). All 13 were caught:
- handler called for a delivered message;
- handler called twice;
- handler on a new goroutine (caught by the stack check alone);
- an application-level retry;
- 299 not counted as 2xx;
- 3xx counted as delivered;
- an inexact status code;
- a read failure ignored;
- a deadline of 2T;
- a replayable body (the pre-write retry comes back);
- an admission error also sent to the handler;
- the wrong refusal reason;
- an empty payload altered.

**Not caught, by design:** dropping the context cause from `TransportError` doesn't fail these tests, because net/http's own timeout error already matches `DeadlineExceeded`. The context cause matters for interruption (`ErrInterrupted`), which ticket 09 tests.

**Review** (standards and spec axes). Fixed:
- a goroutine-profile clause that could never fire (dumps print hex arguments, not type names). It now matches an exact handler frame.
- raw scripts that wrote without reading (harness rule 4);
- an unsynchronised receiver counter;
- a status-sample expectation derived from the same rule as the code;
- a reset with no response bytes added to LIB-F6g's test;
- `FailNextWrite` now targets one connection;
- duplicated and scattered helpers moved into the harness.

**2026-11-28: CI green; ticket completed.**
- Commit `6065efd` ("Test delivery failures reaching the handler (ticket 06)") is on origin/main.
- GitHub Actions run #6 for `6065efd`, https://github.com/ota-fayz/refurbed-notifier/actions/runs/46139203071. All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- All nine acceptance criteria are checked: LIB-F6b, F6c, F6d, F6e, F6f, F6g, F6h, NIL3 and C3. Both Done-when items are checked too.

