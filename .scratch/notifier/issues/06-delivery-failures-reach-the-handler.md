# 06: Delivery failures reach the handler

**What to build:** When an attempt fails, the caller's handler receives exactly one `Failure` carrying the payload and a classified cause: `*HTTPStatusError` (category 1) for any non-2xx status, or `*TransportError` (category 2) for no valid response or a timeout at T. Each admitted message gets exactly one application-level attempt, and at most C handlers run at once. _(Spec revision 3:)_ with one-shot bodies the transport never resends after a body byte was read, so a reused HTTP/1 connection that fails before writing is a category-2 failure. An attempt that waits for a connection slot until its deadline T is also category 2, and it is never sent (OQ-8).

**Blocked by:** 03 (Library tracer bullet: one message delivered end to end)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.2, §4.5, §4.6, §5.11

## Acceptance criteria

- [ ] **LIB-F6b**: **Delivery error** (D2, D4): each failed attempt invokes the handler exactly once. *Verified by:* Us `TestDeliveryError_OncePerFailure`
- [ ] **LIB-F6c**: **Error-stage separation** (D2): admission errors appear only as Notify's return value; delivery errors only through the handler. *Verified by:* Us `TestErrorStageSeparation` (unique payloads; cross-check of the two sets)
- [ ] **LIB-F6d**: **Bounded handler concurrency** (D2): at most C handler invocations run at once; no goroutine per failure. *Verified by:* Us `TestHandlerConcurrencyBound` (peak ≤ C) + U `TestNoGoroutinePerFailure` (pprof stack check)
- [ ] **LIB-F6e**: **One application-level attempt** (D3): each admitted message produces exactly one POST. *Verified by:* Us `TestOneAttemptPerAdmission` (500 and reset receivers: requests == admitted == handler calls) + Us `TestHTTP1_ReusedConnPreWriteFailureIsCat2`. The HTTP/2 no-replay tests for this criterion land with ticket 08.
- [ ] **LIB-F6f**: **Success classification** (D4, AD5): 2xx is delivered; every other status code is category 1 with its exact code. *Verified by:* Us `TestClassification_StatusSample` (200, 201, 204, 299, 301, 302, 307, 308, 400, 404, 429, 500, 503; each 3xx also with a malformed `Location`: still cat 1 with the exact code)
- [ ] **LIB-F6g**: **No-response classification** (D4, D5): closed port, accept-then-silence and a reset before the response are category 2. *Verified by:* Us `TestClassification_NoValidResponse` (a, b, c)
- [ ] **LIB-F6h**: **Attempt time limit** (D5): a never-answering receiver fails each attempt at T. *Verified by:* Us `TestAttemptTimeout_FailsAtT` (handler at start + T under fake time)
- [ ] **LIB-NIL3**: **nil vs empty, failure report** (D25): with a failing receiver, the handler gets a payload of `len == 0` for both. *Verified by:* Us `TestNil_FailureLenZero`
- [ ] **LIB-C3**: **Duplicate payloads** (D12): identical content submitted twice with one copy failing gives exactly one handler call. *Verified by:* Us `TestDuplicatePayloads`

## Done when

- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
