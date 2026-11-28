# 02: Toolchain spikes S1–S4

**What to build:** Evidence, on Go 1.26.x and 1.27.x, for the four toolchain assumptions the test strategy depends on. Each result, and any fallback taken, is recorded in this ticket's Comments so later tickets can rely on it. Throwaway spike code is not merged.

**Blocked by:** None (can start immediately)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §5.5, §5.6

## Done when

- [x] S1: `net.Pipe` plus `http.Transport` (HTTP/1, and TLS plus HTTP/2 with test roots) under `synctest`: the bubble exits cleanly and fake time drives the attempt deadline. On failure, record the real-time loopback fallback (§5.6).
- [x] S2: Go 1.27 asynchronous body cleanup after an early `Body.Close` (size and time limits); record the LIB-T1 wait bound.
- [x] S3: the D3 transport retry rule (`shouldRetryRequest`) is unchanged on 1.27. On a change, flag it to the requirements owner.
- [x] S4: `MaxResponseHeaderBytes = 64 KiB` is enforced on HTTP/1 and HTTP/2 (TLS): headers well above fail as category 2, well below succeed. On failure, record the version qualification.
- [x] Results recorded under `## Comments`.
- [x] Follow-up experiment F1: transport-owned connection registry prototype (interrupted HTTP/2, idle, late and post-shutdown dials, `MaxConnsPerHost`, HTTP proxy, Go 1.27 post-close drain).
- [x] Follow-up experiment F2: non-replayable request body (PROTOCOL_ERROR and REFUSED_STREAM after a full POST, empty and non-empty, cold and warm, replayable control, HTTP/1 and HTTP/2 pre-write failure).
- [x] F1 and F2 resolved by owner decision and applied to the documentation (2026-11-28).
- [x] OQ-7 decided by the owner and applied to the documentation (2026-11-28).
- [x] OQ-8 spike: context-aware slot semaphore of capacity C (2026-11-28; see the last comment).
- [x] OQ-8 resolved by owner decision: strict-C slot semaphore approved (2026-11-28).
- [x] Final experiment F7: retiring-connection slot lifetime (2026-11-28).
- [x] All decisions and evidence recorded in requirements, architecture, ADR-0005, ADR-0006, the spec and tickets 03, 06, 08 and 09.

## Comments

**2026-11-27, spike results.** Run on macOS arm64 with Go 1.26.11 and Go 1.27.4 (the latest patches), with a throwaway module in the scratchpad that is not merged. Linux was not run. S1, S2 and S4 were stable over 30 plain runs and 10 `-race` runs on each toolchain. Two findings need an owner decision before the tickets they affect (F1 before 08/09, F2 for the D3 note); both are marked **Decision needed**.

### S1: `net.Pipe` + `http.Transport` + `synctest`: passes on both; no fallback needed

- **Setup.** A memnet `DialContext` creates `net.Pipe` pairs and hands the server end to an in-memory listener served by `http.Server` (`Serve` for HTTP/1, `ServeTLS` for TLS). The client `Transport` uses that `DialContext`, `Protocols` built with `new(http.Protocols)` + `SetHTTP1(true)` + `SetHTTP2(true)`, `DisableCompression`, `MaxResponseHeaderBytes = 64 KiB`, and `TLSClientConfig{RootCAs: testCA}` for HTTPS. The request is `RoundTrip` only, with a `bytes.Reader` body.
- **HTTP/1 and TLS+HTTP/2 both deliver.** `resp.Proto` is `HTTP/2.0` over TLS without `ForceAttemptHTTP2`: setting `Protocols` explicitly overrides the custom-dialer heuristic, which confirms SD2.
- **Fake time drives the deadline exactly.** With `context.WithTimeout(5s)` against a never-answering handler, `RoundTrip` fails with `context.DeadlineExceeded` after exactly 5 s of fake time, on both protocols and both Go versions.
- **The bubble exits cleanly** after `CloseIdleConnections` and server `Close`.
- **Harness rules found (apply in tickets 03 and 08):**
  1. The synctest clock starts at 2000-01-01 UTC, so the test certificate must be generated **inside** the bubble with validity relative to `time.Now()`.
  2. An HTTP/1 `http.Server` handler that blocks must **consume the request body first**. Otherwise the server never watches for client disconnect, `r.Context()` is never cancelled, and the bubble deadlocks on the blocked handler.
  3. HTTP/2 tests must call `synctest.Wait()` after a cancelled request and before asserting on idle-connection closure (see F1).

### F1 (new): HTTP/2 connection survives `CloseIdleConnections` after a cancelled request. **Decision needed**

- **Observed.** An HTTP/2 request is cancelled by its deadline, then `CloseIdleConnections` is called at once. The connection stays open until `IdleConnTimeout` closes it, 30 s later in fake time. This happened in 39/40 runs on 1.26.11 and 40/40 on 1.27.4. If the bubble settles first (`synctest.Wait()`), it closes at once in 40/40. HTTP/1 is not affected: 40/40 closed at once on both versions.
- **Cause (Go source).** `RoundTrip` returns as soon as the context ends, but the HTTP/2 stream is removed from the connection asynchronously (stream cleanup sends `RST_STREAM`). `closeIfIdle` skips a connection while `len(cc.streams) > 0`, and HTTP/2 has no sticky "close when idle" flag (HTTP/1's `closeIdle` is sticky).
- **Impact.** For an HTTPS receiver that negotiates HTTP/2, a `Close` that follows an interrupted or timed-out attempt can return while one connection, and its transport goroutines, stay open for up to `IdleConnTimeout` (30 s). No notifier-owned resource is held. LIB-T1 as written in the spec (`TestClose_NoPooledConnections` against `http://localhost`, so HTTP/1) is **not** affected. AD5 H7's "no idle pooled connection remains after shutdown" does not hold immediately for HTTP/2 after an interrupt.
- **Options.** (a) Accept and document a bound of at most `IdleConnTimeout` for HTTP/2 after interrupted attempts, and add an HTTP/2 variant asserting closure within 30 s of fake time. (b) Have the last worker retry `CloseIdleConnections` after a short delay, which adds latency to `Close`, or a timer goroutine, which conflicts with AD1. (c) Disable HTTP/2, which reverses SD2 / OQ-4. **Recommendation: (a)**, because it is bounded, costs nothing at runtime, and needs only a documentation and test change. It still requires owner approval, because it qualifies AD5 H7 and widens LIB-T1's "bounded wait" beyond body cleanup.

### S2: Go 1.27 post-close body drain: verified; LIB-T1 wait bound 50 ms

HTTP/1, `Body.Close` after reading `read` bytes. "reuse" means a second request used the same connection. "closed after" is the fake time from `CloseIdleConnections` until every dialled connection was closed.

| Body | Read before Close | 1.26.11 reuse / closed after | 1.27.4 reuse / closed after |
| --- | --- | --- | --- |
| CL 100 KiB | 0 | no / 0 | yes / 0 |
| CL 100 KiB | 64 KiB (L) | no / 0 | yes / 0 |
| CL 256 KiB | 64 KiB | no / 0 | yes / 0 |
| CL 300 KiB | 64 KiB | no / 0 | no / 0 |
| chunked 200 KiB | 64 KiB | no / 0 | yes / 0 |
| chunked endless | 64 KiB | no / 0 | no / 0 |
| CL 100 KiB, 100 ms stall at 8 KiB | 0 | no / 0 | no / 50 ms |
| chunked 200 KiB, 1 h stall at 72 KiB | 64 KiB | no / 0 | no / 50 ms |
| CL 200 KiB, 40 ms stall at 72 KiB | 64 KiB | no / 0 | yes / 40 ms |

- **1.26.11:** an early `Close` always discards the connection.
- **1.27.4 (verified in source, no longer "reported"):** `maxPostCloseReadBytes = 256 << 10` and `maxPostCloseReadTime = 50 * time.Millisecond`. `Body.Close` returns immediately (0 fake time). If `ContentLength <= 256 KiB` or the length is unknown, the read loop drains up to 256 KiB + 1 bytes into `io.Discard` in the background, for at most 50 ms (`time.After`, which is bubble-controlled). It reuses the connection only if EOF is reached in time; otherwise it closes it.
- **LIB-T1 wait bound.** `CloseIdleConnections` sets the sticky `closeIdle` flag, so a connection that finishes draining afterwards is not re-pooled. Every connection was closed **within 50 ms of fake time** after `CloseIdleConnections` (exactly 50 ms when the drain timed out, 40 ms when it finished at 40 ms; 0 on 1.26). Use a 50 ms fake-time bound for `TestClose_NoPooledConnections`, which is exact under `synctest`.
- **Consequence for ticket 07.** On 1.27, wire bytes read per attempt can reach L + 256 KiB + 1. That is transport-internal and not notifier-owned memory, and the application-level bound of LIB-B3 is unaffected. `TestResponseBody_LargerThanL` must therefore count bytes read **at application level**, not bytes the receiver sent.

### S3: D3 transport retry rule: HTTP/1 unchanged; HTTP/2 rule differs. **Decision needed (F2)**

- **HTTP/1:** `(*persistConn).shouldRetryRequest`, `(*Request).isReplayable`, `rewindBody`, and the retry loop in `(*Transport).roundTrip` are **identical** in 1.26.11 and 1.27.4. The D3 note holds on both: no retry after any byte was written, and a resend only on a reused connection that failed with `nothingWrittenError`.
- **F2: HTTP/2 has its own retry rule, which the D3 note does not cover.** HTTP/2 is enabled per SD2. In 1.27.4 the HTTP/2 client moved to `net/http/internal/http2`, and `canRetryError` retries only `errClientConnUnusable`, `errClientConnGotGoAway` and `StreamError{Code: REFUSED_STREAM}`. In each of these the peer has not processed the stream. **1.26.11 also retries `StreamError{Code: PROTOCOL_ERROR, Cause: errFromPeer}`** (golang/go#47635), and the receiver **may** already have received that request. Because our body has `GetBody`, 1.26 would resend it, so a receiver could see a POST twice at transport level. D3's "one application-level attempt" still holds, but the D3 note's claim that "the receiver can't have seen the first try" is not true for HTTP/2 on 1.26. **Flag to the requirements owner:** the D3 note needs an HTTP/2 addendum. The notifier cannot switch this retry off without disabling HTTP/2.

### S4: `MaxResponseHeaderBytes = 64 KiB`: enforced on both protocols and both versions; no version qualification needed

| Headers sent | HTTP/1 (1.26 and 1.27) | TLS+HTTP/2 (1.26 and 1.27) |
| --- | --- | --- |
| 8 KiB, 32 KiB | 200, response returned | 200, response returned |
| 128 KiB, 512 KiB | no response, error: `net/http: HTTP/1.x transport connection broken: net/http: server response headers exceeded 65536 bytes; aborted` | no response, error: `connection error: PROTOCOL_ERROR` |

- A raw HTTP/1 receiver that writes 128 KiB of headers regardless of the limit is rejected the same way, so the enforcement is client-side.
- The Go HTTP/2 server does send the oversized headers (its write fails with "client disconnected"); it does not substitute a small error response. Both protocols therefore give category 2 (error, nil response), and the error texts contain no URL.
- **Notes for ticket 08.** (1) On HTTP/2 the client tears down the **whole connection** (`ConnectionError`), so other in-flight streams on it also fail as category 2. (2) The concrete HTTP/2 error type differs between versions (`http.http2ConnectionError` on 1.26, `http2.ConnectionError` on 1.27). Tests must assert only "non-nil error and nil response", never the type.


**2026-11-27, follow-up experiments for F1 and F2.** Same setup as above: throwaway scratchpad module, macOS arm64, Go 1.26.11 and 1.27.4, no repository code. Stability: F1 tests 200 plain and 50 `-race` runs per toolchain; F2 30 plain and 10 `-race` runs; the whole spike suite 20 plain and 5 `-race` runs per toolchain. All green.

### F2 experiment: non-replayable request body

**Setup.** A raw HTTP/2-over-TLS receiver on memnet (ALPN `h2`) answers each complete POST (END_STREAM seen) with `:status 200`, `RST_STREAM(PROTOCOL_ERROR)` or `RST_STREAM(REFUSED_STREAM)`. Body kinds:

- *Replayable:* `http.NewRequestWithContext(..., bytes.NewReader(msg))`. `GetBody` is set; an empty message becomes `http.NoBody`.
- *Non-replayable:* `Body = io.NopCloser(bytes.NewReader(msg))`, `ContentLength = len(msg)`, `GetBody = nil`.

"warm" means one successful request first, so the target request goes over a cached, reused HTTP/2 connection. The receiver answers 200 after 100 resets as a safety cap.

| Case: target POSTs the receiver saw / dials / outcome | 1.26.11 | 1.27.4 |
| --- | --- | --- |
| PROTOCOL_ERROR after a full POST, replayable, len 0 and 7, cold and warm | **101 / 101 / resent until the cap; 0 s fake time** | 1 / 1 / error (cat 2) |
| PROTOCOL_ERROR after a full POST, non-replayable, len 0 and 7, cold and warm | 1 / 1 / error: `http2: Transport: cannot retry err [... PROTOCOL_ERROR ...] after Request.Body was written` | 1 / 1 / error (cat 2) |
| REFUSED_STREAM (safe by protocol), replayable, warm | 35 / 5 / resent with backoff until the 5 min test deadline | 35 / 5 / same |
| REFUSED_STREAM, non-replayable, warm | 1 / 1 / error: `cannot retry err [... REFUSED_STREAM ...]` | 1 / 1 / same |
| HTTP/1 reused connection, first write fails with 0 bytes written, replayable | delivered; 1 POST; 2 dials (safe retry) | same |
| HTTP/1 reused connection, pre-write failure, non-replayable | **not retried:** error, 0 POSTs | same |
| HTTP/2 reused connection, pre-write failure, either body | not retried: error, 0 POSTs | same |

- **The control reproduces F2 and shows it is worse than first reported.** On 1.26 the PROTOCOL_ERROR resend is **unbounded and immediate**, on a new connection each time. The `http2debug` log shows the HTTP/2 layer's retry-0 message (`RoundTrip retrying after failure`) 99 times, so its 7-attempt limit and its backoff never apply. With a replayable body, empty messages included, a 1.26 client facing such a peer resends the same POST until the attempt timeout T, in real time. 1.27 does not resend after PROTOCOL_ERROR.
- **`GetBody == nil` prevents every resend after request bytes were sent**, on both versions, for non-empty and empty payloads. An empty payload must use a non-`NoBody` reader, because `NoBody` is always treated as replayable.
- **Cost: it also removes the safe retries.**
  - The HTTP/1 pre-write retry on a reused connection (`nothingWrittenError`) needs `GetBody`, so that message now fails as category 2 although the receiver never saw it.
  - HTTP/2 REFUSED_STREAM and GOAWAY resends are refused as well. With a replayable body they are bounded only by T (35 POSTs in 5 minutes against a peer that always refuses).
  - HTTP/2 never retried the pre-write failure case anyway.
- **Wire framing of an empty non-replayable body:** HTTP/1 sends `Transfer-Encoding: chunked` with an empty chunked body instead of `Content-Length: 0` (`Content-Length: 0` is sent only for `NoBody`). LIB-NIL2 allows "an equivalent empty body", but spec §4.6 step 2 and the LIB-NIL2 row say `Content-Length: 0`.
- **Recommendation (decision for the requirements owner):** build every request non-replayable: `Body = io.NopCloser(bytes.NewReader(msg))`, `ContentLength = int64(len(msg))`, `GetBody = nil`, the same for empty messages. The transport then never resends a POST on any protocol or version, so the receiver sees at most one request per admitted message. The price is that a pre-write failure on a reused HTTP/1 connection becomes a category-2 failure. `IdleConnTimeout` (30 s, below common receiver keep-alive timeouts) and the transport's own detection of closed idle connections keep that window small. The alternative, keeping `NoBody` for empty messages to retain `Content-Length: 0`, leaves empty messages exposed to the 1.26 resend loop.

### F1 prototype: transport-owned connection registry

**Prototype.** A wrapper around the transport's `DialContext`:

- **Dial.** If the registry is closed, refuse without dialing. Otherwise dial; then, under the mutex, if shutdown began during the dial, close the new connection and return an error; else register it.
- **Connection.** `regConn.Close` deregisters, then closes the underlying `net.Conn` once.
- **Shutdown.** `closeAll()` runs in the last worker after `Transport.CloseIdleConnections`. Under the mutex it sets `closed` and takes the set; outside the mutex it closes every tracked connection.
- **Goroutines.** No goroutine and no `go` statement.

| Scenario: open conns when finish returns / client transport goroutines after settling / fake time to all closed | 1.26.11 | 1.27.4 |
| --- | --- | --- |
| C = 4 interrupted attempts, then finish. HTTP/1 and TLS/HTTP/1, with or without registry | 0 / 0 / 0 | 0 / 0 / 0 |
| Same, TLS/HTTP/2, **without** registry (control) | **1 / 1 / 30 s** (F1 reproduced) | **1 / 1 / 30 s** |
| Same, TLS/HTTP/2, **with** registry | 0 / 0 / 0 (registry closed 1) | 0 / 0 / 0 (registry closed 1) |
| Idle pooled connections after 3 deliveries, all three protocols | 0 / 0 / 0 | 0 / 0 / 0 |
| A dial blocked when shutdown starts, completing after it, all three protocols | refused and closed, 0 open | same |
| A request after shutdown | `notifier: client closed`, 0 new dials | same |
| 1.27 post-close drain in progress at shutdown (HTTP/1, early `Body.Close`) | n/a (no drain) | registry closed the draining connection: 0 open, 0 s |
| `MaxConnsPerHost = 2`, 8 concurrent hanging requests | peak registered 2 | peak registered 2 |
| HTTP proxy (`Transport.Proxy` = fixed URL) | proxy dialled through the wrapper; absolute request-URI; 0 open after finish | same |

- **Result.** With the registry, no underlying client connection and no client transport goroutine remains after finish. Finish takes 0 fake time, so Close never waits for `IdleConnTimeout`. Late and post-shutdown dials never survive, and no goroutine is added. No races or deadlocks were found: the only `-race` reports were in the test harness, a `TLSConfig` mutation after `ServeTLS` and an unsynchronised read of a counter; both were fixed.
- **Resources and concurrency.**
  - **Memory.** One small wrapper plus one map entry per live connection; at most `MaxConnsPerHost` = C (≤ 64) plus dials in flight.
  - **Locking.** One mutex, taken on dial completion, on connection close and once at finish. Connection closes happen outside it.
  - **Finish cost.** `closeAll` costs O(open connections) non-blocking `Close` calls in the last worker, before `done` is closed.
  - **Closure style.** Connections still busy at finish, such as the HTTP/2 connection with a cancelled stream, are closed abortively (raw socket close, no TLS close_notify). Idle connections are closed earlier and gracefully by `CloseIdleConnections`.
  - **Optional interfaces.** The wrapper hides `*net.TCPConn`'s optional interfaces (`ReaderFrom`, `CloseWrite`) from the transport. Request writes go through `bufio`, and `CloseWrite` is used only for 101 upgrade bodies, so there is no functional effect.
- **Not covered.** HTTPS through a CONNECT proxy and SOCKS proxies were not exercised. They use the same `DialContext`, so they are covered by construction. Linux was not run. _(2026-11-28: a harness-feasibility check exercised them; see the last comment. Product tests are in spec §5.11.)_
- **Side effect.** With the registry, the LIB-T1 wait bound from S2 (50 ms, the 1.27 drain) is no longer needed: shutdown closes a draining connection directly.
- **Recommendation.** Adopt the registry. It keeps LIB-T1 and AD5 H7 as written, for HTTP/2 too, with no post-Close cleanup window. A bounded 30 s window (option (a) above) is not needed.

### Harness rules added by these experiments (tickets 03, 07, 08, 09)

4. `net.Pipe` is unbuffered. A raw receiver must write from a separate goroutine and keep reading, or client and receiver block writing to each other. The client then waits on a mutex, which `synctest` does not count as durable, so the test hangs instead of reporting a deadlock.
5. A "never answers" `http.Server` handler must end with `panic(http.ErrAbortHandler)` after its context ends. Returning normally lets net/http write a 200, which a TLS client can still read after its own `close_notify`. This happened once in 100 runs.


**2026-11-28: F1 and F2 resolved (owner decisions), documentation updated, ticket completed.**

### Decisions

- **F2: request bodies are non-replayable.**
  - Every request uses `io.NopCloser(bytes.NewReader(msg))`, `ContentLength = int64(len(msg))` and `GetBody = nil`, empty messages included. `http.NoBody` is never used.
  - No transport retry can replay a body after bytes could have reached the receiver. Only safe pre-send connection retries remain.
  - This is not exactly-once delivery. `Content-Length: 0` is no longer promised for empty messages.
  - LIB-NIL2 is unchanged.
  - Recorded in:
    - `docs/requirements.md` D3 (dated clarification; the 2026-11-27 text is kept as history) and §3.4;
    - ADR-0005 amendment 2;
    - `docs/architecture.md` AD5 H1 and the D3 note (R-A10);
    - spec revision 3: §4.6 step 2, the D3 note, classification, SD19, §5.11, and the §6 LIB-F6e and LIB-NIL2 rows.
- **F1: transport-owned connection registry.**
  - **Mechanism:**
    - it wraps every dial and tracks connections and in-flight dials, with a one-way `open → closing` lifecycle;
    - closure follows `CloseIdleConnections`: cancel and settle dials, close every remaining connection outside the mutex, and confirm the registry is empty before `Close` returns;
    - `trackedConn.Close` is idempotent and safe under concurrent calls;
    - there is no watcher goroutine.
  - **Kept exactly:** AD5 H7 and LIB-T1. There is no 30 s window.
  - Recorded in:
    - ADR-0005 amendment 2 and ADR-0006 (resource accounting);
    - `docs/architecture.md` AD1 q7, AD3 §7, AD5 H2/H7, AD6 §7 (R-A11);
    - spec revision 3: §4.6 "Connection registry", §4.5, §4.7, §4.8, SD15–SD18, §5.3, §5.11, and the §6 LIB-T1 row.

### Additional measurements made while applying the decisions (scratchpad, macOS arm64, Go 1.26.11 and 1.27.4)

**F3: proxy-path harness feasibility.** This is a feasibility check of the test harness, not product verification.
- A standard-library-only `synctest` harness drove the registry prototype through three proxy paths:
  - an HTTP `CONNECT` proxy (`https` target, HTTP/2 negotiated);
  - a SOCKS5 proxy (RFC 1928, no-auth; `http` and `https` targets);
  - each delivered and interrupted.
- Result: 0 open connections when finish returned, and 0 client transport goroutines after settling. Stable over 50 plain and 20 `-race` runs per toolchain.
- The same paths also worked through the real `ProxyFromEnvironment` setting in a re-executed child process (`HTTPS_PROXY=http://…` and `socks5://…`). There, only the proxy address was dialled.
- So the product tests for `CONNECT` and SOCKS5 are planned (spec §5.11 `TestClose_ProxyPaths`), not recorded as a limitation.

**F4: HTTP/2 sockets can exceed `MaxConnsPerHost`.** This is now spec **OQ-8**, and no decision has been taken.
- Setup: Go's HTTP/2 server with `MaxConcurrentStreams = 1`.
- **Measured:**
  - up to **2C** open sockets registered: 8 at C = 4; at C = 16, up to 24 with a healthy handler and up to 32 with a hanging one;
  - healthy and hanging handlers, both versions, 5 runs each;
  - the peak was the same for 4× more messages;
  - with a stream limit of 100 (≥ C), ≤ C.
- **Cause** (`transport.go` `closeLocked`, both versions): a retired HTTP/2 connection's `MaxConnsPerHost` slot is freed before that connection closes its own socket.
- LIB-N4 (finite, independent of N) held. The architecture's "sockets ≤ C" does not hold on HTTP/2.
- The registry tracks and closes these sockets but doesn't change their number.

**F5: cost of F2 against stream-limited HTTP/2 receivers.** This is now spec **OQ-7**, and no decision has been taken.
- Setup: a healthy Go HTTP/2 server with a 50 ms handler, 5 runs per cell.
- **With the one-shot body:**

  | Stream limit | C | Failed as category 2, 1.26.11 | Failed as category 2, 1.27.4 |
  | --- | --- | --- | --- |
  | 1 | 16 | mean 46, max 60 of 1 600 | mean 53, max 84 of 1 600 |
  | 2 | 16 | ≈ 20 | ≈ 20 |
  | any < C | 4 | 0–6 of 400 | 0–6 of 400 |
  | ≥ C | any | 0 | 0 |

- **With a replayable body:** 0 failures on 1.26 (it resends) and up to 6 on 1.27.
- **The receiver's handler count equalled the successes in all 120 runs**, so no failed attempt had been processed.
- **Errors:** `REFUSED_STREAM`, `PROTOCOL_ERROR`, "cannot retry … after Request.Body was written", "cannot rewind body after connection loss".
- **Mitigation tried:** `HTTP2Config.StrictMaxConcurrentRequests = true` made things worse (20–75 % failures, mostly by queueing past T), and sockets still slightly exceeded C. Rejected.

### Open questions for the owner (spec §9.2)

| Question | Recommendation |
| --- | --- |
| **OQ-7:** accept and document the F5 cost? | Yes: category 2, ~~safe to resubmit,~~ and advise C ≤ the receiver's stream limit. _(Corrected 2026-11-28: generic category 2 is **not** safe to resubmit, because it can follow processing. See the OQ-7 decision below.)_ |
| **OQ-8:** document "≤ C on HTTP/1; HTTP/2 observed ≤ 2C"? | Yes. The alternative is to spike a registry-enforced hard cap first. |

Neither blocks ticket 03.

### Scope and impact

- **Not changed:**
  - all 117 acceptance criteria and their single mapping;
  - LIB-T1 and LIB-NIL2 texts;
  - the public API;
  - runtime dependencies (none).
- No production Go files were created.
- Spike code stays in the scratchpad: `f1_test.go`–`f5_test.go`.
- **Tickets whose text predates spec revision 3** (not edited here):
  - 03 (LIB-NIL2 now `TestNil_EmptyBody` with HTTP/1 and HTTP/2 subtests, plus `TestNewAttemptRequest_OneShotBody`);
  - 06 (LIB-F6e gains the `TestNoReplay_*` tests);
  - 08 (the raw HTTP/2 receiver);
  - 09 (LIB-T1 wait bound is now 0, plus the registry and proxy tests).


**2026-11-28: OQ-7 decided and applied; OQ-8 spike run.** The ticket is reopened until OQ-8 is decided.

### OQ-7 decision (owner): HTTP/2 stream-limit refusals are category 2

- A receiver with a low effective concurrent-stream limit may refuse requests before processing them. Such refusals may surface as **category 2**, because the library can't always reliably tell them apart from other transport errors.
- There is **no automatic retry**, and delivery is reported as **unconfirmed**.
- Generic category 2 is **not** claimed safe to resubmit: it can also follow processing.
- **Guidance, not a guarantee:** configure C no higher than a known effective stream limit, where practical.
- All 117 criteria and the one-application-level-attempt semantics are unchanged.
- **Recorded in:**
  - `docs/requirements.md` (D3 decision note, §3.4);
  - `docs/architecture.md` (AD5 D3 note, AD13 docs list, R-A12);
  - ADR-0005 amendment 2;
  - spec §4.6 classification, §4.15 (`doc.go`, `README.md`), §5.11, §6 LIB-F6e and §9.1.
- **New spec test:** `TestHTTP2StreamLimit_UnconfirmedNeverDuplicated`.

**OQ-7 test prototype** (scratchpad `f6_test.go`):
- **Setup:**
  - Go HTTP/2 server with stream limits 1, 2 and 100, plus HTTP/1;
  - C ∈ {1, 2, 4, 16}; healthy and hanging handlers;
  - one-shot bodies;
  - a per-message ID counted by the handler;
  - run with and without the OQ-8 cap.
- **Results,** 1 344 runs per version (264 960 messages each):

  | Check | 1.26.11 | 1.27.4 |
  | --- | --- | --- |
  | Messages processed more than once | 0 | 0 |
  | Accounting (delivered + category 2 + other = sent; other = 0) | exact in every run | exact in every run |
  | Category 2 that had been processed, healthy receiver | 0 | 0 |
  | Category 2 that had been processed, hanging receiver | 39 211 of 44 160 sent | 39 241 of 44 160 sent |

- With a hanging receiver, ≈ 89 % of category-2 failures had been processed. That confirms category 2 must not be called safe to resubmit.
- The test asserts no particular number of refusals, and no HTTP/2 internal error type.

### OQ-8 spike: hard connection cap C (slot semaphore inside the registry)

**Prototype** (scratchpad `f6_test.go`, `capRegistry`):
- **Slot tokens:** a buffered channel of capacity **exactly C**.
  - A slot is reserved before every underlying dial.
  - A successful dial transfers its reservation to the tracked connection.
  - A failed dial releases it.
  - A late dial closes its socket, then releases.
  - A tracked connection releases its slot only after its underlying `Close` returned, inside `sync.Once`.
- **Slot wait:** `select` on four events:
  - a free slot;
  - net/http's dial context;
  - the **attempt context**, carried as a request-context value, because net/http's dial context is `WithoutCancel(req ctx)` in 1.26.11 and 1.27.4 and keeps values only;
  - the registry's closing channel.
  - There is no watcher goroutine and no timer.
- **Shutdown** in the required order:
  1. `open → closing` under the mutex;
  2. waiting and new dials are woken and refused;
  3. `CloseIdleConnections` outside the mutex;
  4. cancel in-flight dials;
  5. close the remaining tracked connections outside the mutex;
  6. wait until connections, reservations and tokens are zero;
  7. shutdown completes.

**Why the bound is strict.**
- Every socket comes from `DialContext`, including HTTP forward, `CONNECT` and SOCKS5 proxies, and there is no `DialTLSContext`.
- A socket exists only between a dial made while holding a token and the return of its `Close`, after which its token is released.
- So **sockets + reservations ≤ tokens ≤ C** at every instant. This holds by construction, not just by observation.

**Results** (macOS arm64; 1 056 capped matrix runs per version, plus uncapped controls; `-race` 3 rounds per version; long runs of 200 messages per worker):
- **Peak underlying open sockets:** never above C. Measured exactly 1, 2, 4 and 16. Uncapped controls reached 2 at C = 1, 6 at C = 4, and 25 at C = 16.
- **Peak sockets + in-flight reservations:** never above C. Peak reservations alone reached C.
- **Repeated HTTP/2 retirement** (stream limits 1 and 2): 0 violations.
- **Proxy paths** (`CONNECT` → HTTP/2; SOCKS5 → HTTP/1 and HTTP/2; C = 1, 2, 4): peak proxy sockets ≤ C, and 0 open after shutdown.
- **Deadlines:**
  - the longest `RoundTrip` was exactly T (5 s);
  - a slot waiter returned `DeadlineExceeded` at exactly its 1 s attempt deadline, with a detached dial context;
  - no dial was left waiting after any workload.
- **Shutdown:**
  - woke every waiter (`net.ErrClosed`);
  - closed a late dial's socket;
  - left 0 sockets, 0 reservations and 0 tokens;
  - refused a post-shutdown dial without dialing.
- **Stability:** no deadlock, no race report, every bubble exited, and 0 duplicates.

**Throughput cost.** Fake-time completion, mean category 2 over 10 runs:
- **Unaffected:** HTTP/1, and HTTP/2 with a stream limit ≥ C.
- **HTTP/2, limit 1:**
  - C = 4: 7.45 s instead of 2.5–3.5 s;
  - C = 16: 7.45–8.45 s instead of 3.5–4.4 s, with category 2 at ≈ 46–48 instead of ≈ 41–44 per 800.
- **HTTP/2, limit 2, C = 16:** unchanged at 3.5 s.
- **Cause:** net/http binds a request that needs a new connection to its own dial, so streams freed on existing connections don't reach it. The request then waits for a slot, up to T, and fails as category 2. It was never sent.
- **Untested:** whether a retired connection can hold its slot until `IdleConnTimeout` (30 s).

**Recommendation:** adopt the semaphore (spec §9.2 option A). It is the only option with a mathematically justified strict bound, and its cost is confined to the configuration that the OQ-7 guidance advises against.
- **Order conflict for the owner:** the spike's shutdown order sets `closing` **before** `CloseIdleConnections`. The F1 text recorded in the spec calls `CloseIdleConnections` first, as originally decided. Adoption would switch the whole registry to closing-first. _(Resolved 2026-11-28: closing-first everywhere, spec SD21.)_

**Ticket sync** (2026-11-28; criteria assignments and dependencies unchanged): tickets 03, 06, 08 and 09 were updated with the decided F1/F2/OQ-7 tests.
- **Not yet in any ticket:** OQ-8 slot-semaphore work, pending the decision.
- **Proposed new dependency** (not applied): 08 → 09. Ticket 09's HTTP/2 and HTTPS tests for LIB-T1 need ticket 08's in-memory TLS harness. _(Applied 2026-11-28: ticket 09 is blocked by 05, 06 and 08.)_


**2026-11-28: OQ-8 decided (strict-C semaphore approved); final experiment F7; ticket completed.**

### F7: retiring-connection slot lifetime

**Setup** (scratchpad `f7_test.go`, with `capRegistry` from `f6_test.go`):
- **Receiver:** a raw HTTP/2-over-TLS receiver that **never closes a socket itself** (worst case). It records each connection's open and close times, and which connection carried each request, identified by its unique body.
- **Transport:** production settings (`IdleConnTimeout = 30 s`, T = 5 s).
- **Scenario:**
  1. conn0 is retired;
  2. B needs a connection while conn0 may still hold its slot;
  3. probes run every 2 s until 47 s;
  4. the transport stays idle for 40 s;
  5. shutdown.
- **Matrix:** C ∈ {1, 2, 4} × {normal, interrupted} shutdown. 10 plain runs per toolchain (240 runs each), plus `-race` 5 rounds over F6 and F7.

| Retirement of conn0 | Transport stops using it for new requests | Socket and slot held after retirement, 1.26.11 | 1.27.4 |
| --- | --- | --- | --- |
| `GOAWAY` while idle | immediately | **30 s**: closed by `IdleConnTimeout`, 30 s after its last activity (10/10 runs) | closed immediately, ≈ 0 s (10/10) |
| `GOAWAY` with an active stream | immediately | until that stream ended at its attempt deadline: 4 s after `GOAWAY` | same |
| Stream-limit rejection (`MAX_CONCURRENT_STREAMS = 1`) | not retired: reused once its stream freed | normal use | same |
| Cancellation of the final active stream | not retired: reused | normal use | same |

**Effect on subsequent requests:**

| Scenario | 1.26.11 | 1.27.4 |
| --- | --- | --- |
| Idle `GOAWAY`, C = 1 | **11 consecutive requests** needing a new connection (B at 1.5 s, then P00–P09 from 7 s to 25 s) each waited for the slot until their **own** 5 s deadline and failed as category 2, never sent. P10 (27 s) waited 3 s and succeeded when conn0 closed at 30 s. 10/10 runs. | no failure |
| Idle `GOAWAY`, C = 2, 4 | no failure | no failure |
| `GOAWAY` with an active stream, C = 1 | B waited 3.5 s and succeeded on a new connection | same |
| Stream-limit, C = 1 | only B, already bound to its own dial, failed at its deadline; later requests reused conn0 | same |
| Interrupted shutdown | every waiter ended at the interrupt | same |

**Recorded measures:**
- **Maximum slot-hold time by a retired connection:** 30 s (Go 1.26.11, idle `GOAWAY`). Pooled connections in normal use hold their slot for as long as they are in use, as expected.
- **`IdleConnTimeout` closes retired connections:** yes. Without traffic it also closed the normally idle connections, 30 s after their last request.
- **Waiting requests never exceeded their own attempt deadlines:** the longest `RoundTrip` was exactly 5 s.
- **Slot released before the underlying `Close` returned:** never, in 0 of 480 runs.
- **Peak sockets and reservations:** peak underlying sockets ≤ C and peak sockets + reservations ≤ C in all 480 runs. Peak reservations were ≤ 1 here, because requests are sequential; F6 reached C.
- **Shutdown:** took 0 s in both modes and always left 0 sockets, 0 dials and 0 tokens.
- **Race and deadlock:**
  - no deadlock, and every bubble exited;
  - the race detector found one race, in the F6 unit-test harness (a slice appended in a test goroutine), not in the registry. It was fixed, and 5 `-race` rounds were clean on both versions.

**Trade-off, accepted (not mitigated by changing settings):**
- While k of the C slots are held by retiring connections, only C − k new connections can open. Requests that need one fail at their own deadline T, as category 2, unsent.
- The worst case observed is Go 1.26.11 with C = 1 and a receiver that sends `GOAWAY` on an idle connection without closing it: about 28.5 s with no new connection possible.
- `IdleConnTimeout` (30 s) and T (5 s) are unchanged.
- The strict-C invariant is unchanged.

### Final decisions recorded (2026-11-28)

- **OQ-7:** HTTP/2 stream-limit refusals are category 2.
  - There is no retry, and delivery is unconfirmed.
  - Generic category 2 is not "safe to resubmit".
  - Guidance (not a guarantee): C no higher than a known effective stream limit.
- **OQ-8:** a strict-C slot semaphore in the connection registry.
  - **Guarantee:** open sockets + in-flight dials ≤ C by construction.
  - **Mechanism:**
    - the slot wait observes the attempt context, carried as a request-context value (SD20), as well as the dial context and shutdown;
    - a slot is released only after the underlying `Close` returns;
    - there is no watcher goroutine.
  - **Shutdown is closing-first everywhere (SD21):** closing, wake and refuse waiters, `CloseIdleConnections` outside the mutex, cancel dials, close the rest, wait for zero. This supersedes the earlier F1 order.
  - **Trade-off:** slot retention by retiring HTTP/2 connections, recorded.
- **Where these are recorded:**
  - `docs/requirements.md`: the D3 note and §3.4;
  - `docs/architecture.md`: AD5 H3/H7, AD6 §7, invariants, R-A12 and R-A13;
  - ADR-0005 amendment 2, and ADR-0006;
  - spec §4.1, §4.5, §4.6, §4.8, SD20–SD21, §5.11, §6 LIB-N4/LIB-T1, §9.1, §9.3.
- **Tickets synchronised:** 03, 06, 08 and 09. Ticket 09 is now blocked by 05, 06 and 08.
- **Unchanged:** all 117 criteria, assigned exactly once; the public API; runtime dependencies.
