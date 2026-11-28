# 08: HTTPS, HTTP/2, Basic auth and the header limit

**What to build:** The client works over HTTPS with HTTP/1 and HTTP/2 both enabled (`Protocols` built with its setters). It sends `Authorization: Basic` derived from the URL's userinfo while the request line never contains userinfo, and it enforces `MaxResponseHeaderBytes = 64 KiB`. This adds the in-memory TLS harness (the cloned `tlsClientConfig` seam) and the adversarial-receiver suite. _(Spec revision 3:)_ it also adds the raw HTTP/2 receiver (§5.3) and the HTTP/2 tests of the one-shot body (F2) and of the OQ-7 decision: stream-limit refusals are category 2, with no retry and never a duplicate.

**Blocked by:** 02 (Toolchain spikes S1–S4), 07 (Bounded response-body handling)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.6, §4.8, §5.3, §5.10, §5.11

**Note:** This ticket also delivers the library half of EXE-C2 (`TestBasicAuthFromUserinfo_HTTPS`). EXE-C2 itself is closed by ticket 15.

## Acceptance criteria

- [x] **LIB-X2**: **No operational panics** (D14): adversarial receivers (malformed status, reset, oversized headers, endless body, redirect loop) never cause a panic. *Verified by:* Us `TestAdversarialReceivers_NoPanic` (malformed status, reset, endless, trickle, redirect loop, malformed `Location`) + Us `TestOversizedResponseHeaders` (HTTP/1 and HTTP/2 over in-memory TLS: ≈ 128 KiB of headers → cat 2, no panic; ≈ 16 KiB → classified by status) + U `TestClose_NilContext` (before, during, and after shutdown)

## Done when

- [x] `TestBasicAuthFromUserinfo_HTTPS` passes (library half of EXE-C2).
- [x] Revision 3 / OQ-7 HTTP/2 tests (spec §5.11) pass on Go 1.26 and 1.27:
  - `TestNoReplay_HTTP2ProtocolErrorAfterBody` and `TestNoReplay_HTTP2RefusedStreamAfterBody` (LIB-F6e evidence; the criterion is owned by ticket 06);
  - `TestTransportRetry_OnlyUnconsumedBody`;
  - the `HTTP2` subtest of `TestNil_EmptyBody` (the criterion is owned by ticket 03);
  - `TestHTTP2StreamLimit_UnconfirmedNeverDuplicated`.

  None of them asserts HTTP/2-internal error types, or a particular number of refusals.
- [x] The OQ-8 HTTP/2 variants of `TestConnectionBound` pass (LIB-N4 evidence; the criterion is owned by ticket 05):
  - server stream limits 1, 2 and ≥ C; C ∈ {1, 2, 4, 16}; N and 4N messages;
  - peak underlying sockets ≤ C and peak sockets + in-flight reservations ≤ C;
  - 2C is never asserted.
- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-28: implemented and verified locally; committed on main, not pushed; CI pending.**

**Scope.** Tests and harness only. The behaviour came with ticket 03:
- the cloned `tlsClientConfig` hook;
- `Protocols` set with its setters;
- `MaxResponseHeaderBytes`;
- explicit Basic auth;
- the one-shot body;
- the C-slot semaphore.

No production code changed in this ticket.

**Tests:**

| Criterion or Done-when item | Test |
| --- | --- |
| LIB-X2 | `TestOversizedResponseHeaders`: HTTP/1 on `net.Pipe` and HTTP/2 over in-memory TLS. 128 KiB of headers at 200 and at 500 → category 2; 16 KiB at 200 → delivered, at 503 → category 1. No boundary case. |
| LIB-X2 | `TestAdversarialReceivers_NoPanic`: malformed status, non-HTTP bytes, a reset before any response, an endless body, a trickle, a redirect loop to itself, a malformed `Location`, an empty message, a message of exactly S, and S + 1 refused. Exactly one outcome each, of the expected kind. |
| LIB-X2 | `TestClose_NilContext`: before, during and after shutdown. An ordinary error, with no state change and no interrupt. |
| Done when: EXE-C2 library half | `TestBasicAuthFromUserinfo_HTTPS`: `Authorization: Basic YWxpY2U6czNjcmV0`, Request-URI `/notify?token=q1`, Host `localhost`, HTTP/2. In a failing variant the receiver resets the connection; no `alice`, `s3cret` or `token=q1` appears in any failure text. |
| Done when: revision-3 / OQ-7 HTTP/2 tests | `TestNoReplay_HTTP2ProtocolErrorAfterBody` (lengths 0 and 7, cold and warm) and `TestNoReplay_HTTP2RefusedStreamAfterBody` (REFUSED_STREAM, and GOAWAY below the stream; cold and warm). Each asserts one request, one dial, one category-2 failure, and no resend within T. |
| Done when: revision-3 / OQ-7 HTTP/2 tests | `TestTransportRetry_OnlyUnconsumedBody`: GOAWAY(0) on an idle connection means the next message is delivered once on a new connection; with a 32 KiB body reset part-way, there is no second request. |
| Done when: revision-3 / OQ-7 HTTP/2 tests | the `HTTP2` subtest of `TestNil_EmptyBody` |
| Done when: revision-3 / OQ-7 HTTP/2 tests | `TestHTTP2StreamLimit_UnconfirmedNeverDuplicated`: slow and hanging receivers, limits 1 and 2, C ∈ {1, 2, 4, 16}. No payload is processed twice; every failure is category 2; accounting is exact. No error type and no refusal count is asserted. |
| Done when: OQ-8 | `TestConnectionBound` (HTTP/2 variants): limits 1, 2 and 100; C ∈ {1, 2, 4, 16}. See below. |

**`TestConnectionBound` details** (the HTTP/1 variants come with ticket 05):
- Receivers: fast, slow, hanging, and close-per-response. The last sets `Connection: close`, so Go's HTTP/2 server sends GOAWAY after each response.
- Load: N and 4N messages, 25 and 100 per worker (5 and 20 for the hanging receiver).
- Peak open sockets + dials in progress ≤ C, measured at the base dialer, where a dial in progress is exactly a registry reservation.
- `RegistryStats` is checked at every quiescent point: tokens ≤ C and tokens = connections + dials.
- 2C is never asserted.
- `TestTransportRetry_OnlyUnconsumedBody` uses C = 2, because on Go 1.26 an idle connection that receives GOAWAY keeps its slot until `IdleConnTimeout` (the accepted OQ-8 trade-off, F7).

**Harness additions** (spec §5.3):
- `tls_harness_test.go`: test certificates generated in the bubble (rule 1), `serveTLS`, `newEnvTLS` and `newEnvHTTPS`;
- `h2raw_test.go`: a raw HTTP/2-over-TLS receiver with hand-written frames and a separate writer goroutine (rule 4). It can reset a stream after the full request, reset it part-way through the body, send GOAWAY on demand or below a stream, and close the connection. Its replies are capped at 50, so a client stuck in a resend loop fails the request count instead of hanging.
- memnet tracks dials in progress, for the combined peak;
- `runServer` and `buildEnv` are shared by the HTTP and HTTPS builders.

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build;
- `go test ./...` (≈ 2.6 s);
- `-race` × 3;
- 20 repeated runs;
- LANG-1/2/3.

**Mutation check** (temporary edits, all restored). All 8 were caught, each by clean subtest failures and none by a timeout:
- the TLS hook ignored (16 subtests fail);
- HTTP/2 disabled (18);
- no response-header limit (4);
- Authorization not sent (1);
- a semaphore of 2C instead of C (7);
- the semaphore effectively removed (4);
- `Close(nil)` starting a shutdown (3);
- a replayable body (9 on Go 1.26.11, 4 on 1.27.4).

**Review** (standards and spec axes). Fixed:
- `TestConnectionBound` now has the §5.11 receiver kinds (it lacked fast and close-per-response) and runs at the spike's load (it used 2–8 messages per worker);
- the failing Basic-auth variant now resets the connection, not only the stream;
- the client is closed before any `Fatalf`, so failures end the bubble cleanly;
- the shared outcome helpers are reused instead of new switches;
- duplicated harness code removed;
- a dead field removed;
- `errorChainTexts` moved into the harness.

**2026-11-28: CI green; ticket completed.**
- Commit `d492a18` ("Test HTTPS, HTTP/2, Basic auth and the header limit (ticket 08)") is on origin/main.
- GitHub Actions run #8 (attempt 1) for `d492a18`, https://github.com/ota-fayz/refurbed-notifier/actions/runs/46146838096. All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- Checked:
  - acceptance criterion LIB-X2;
  - all five Done-when items: the EXE-C2 library half, the revision-3/OQ-7 HTTP/2 tests, the OQ-8 `TestConnectionBound` HTTP/2 variants, vet/test/race on both versions, and standard library only.
- The local verification and mutation-check results above are unchanged.

