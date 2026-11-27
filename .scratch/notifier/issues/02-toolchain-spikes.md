# 02: Toolchain spikes S1–S4

**What to build:** Evidence, on Go 1.26.x and 1.27.x, for the four toolchain assumptions the test strategy depends on. Each result, and any fallback taken, is recorded in this ticket's Comments so later tickets can rely on it. Throwaway spike code is not merged.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §5.5, §5.6

## Done when

- [x] S1: `net.Pipe` plus `http.Transport` (HTTP/1, and TLS plus HTTP/2 with test roots) under `synctest`: the bubble exits cleanly and fake time drives the attempt deadline. On failure, record the real-time loopback fallback (§5.6).
- [x] S2: Go 1.27 asynchronous body cleanup after an early `Body.Close` (size and time limits); record the LIB-T1 wait bound.
- [x] S3: the D3 transport retry rule (`shouldRetryRequest`) is unchanged on 1.27. On a change, flag it to the requirements owner.
- [x] S4: `MaxResponseHeaderBytes = 64 KiB` is enforced on HTTP/1 and HTTP/2 (TLS): headers well above fail as category 2, well below succeed. On failure, record the version qualification.
- [x] Results recorded under `## Comments`.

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
- **Not covered.** HTTPS through a CONNECT proxy and SOCKS proxies were not exercised; they use the same `DialContext`, so they are covered by construction. Linux was not run.
- **Side effect.** With the registry, the LIB-T1 wait bound from S2 (50 ms, the 1.27 drain) is no longer needed: shutdown closes a draining connection directly.
- **Recommendation.** Adopt the registry. It keeps LIB-T1 and AD5 H7 as written, for HTTP/2 too, with no post-Close cleanup window. A bounded 30 s window (option (a) above) is not needed.

### Harness rules added by these experiments (tickets 03, 07, 08, 09)

4. `net.Pipe` is unbuffered. A raw receiver must write from a separate goroutine and keep reading, or client and receiver block writing to each other. The client then waits on a mutex, which `synctest` does not count as durable, so the test hangs instead of reporting a deadlock.
5. A "never answers" `http.Server` handler must end with `panic(http.ErrAbortHandler)` after its context ends. Returning normally lets net/http write a 200, which a TLS client can still read after its own `close_notify`. This happened once in 100 runs.
