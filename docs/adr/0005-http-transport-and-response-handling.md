# The library owns a bounded HTTP transport; responses are drained to a fixed limit; error text never contains the URL

Status: accepted (AD5); **amended 2026-11-27** during the technical-specification review (see "Amendment" below: `Transport.RoundTrip` without `http.Client`; explicit Basic auth; `MaxResponseHeaderBytes`); **amended 2026-11-28** after the toolchain spikes (see "Amendment 2" below: non-replayable request bodies; transport-owned connection registry)

**What we decided:**
- **Ownership:** the library constructs and owns its own `http.Transport` and calls `Transport.RoundTrip` directly. **No `http.Client` is used** (amended). Callers can't inject clients or RoundTrippers.
- **Redirects:** never followed. `Transport.RoundTrip` has no redirect logic: every 3xx is returned as a response and its `Location` header is never parsed, so every valid non-2xx response, including a 3xx with a malformed `Location`, is category 1 with its exact status code (amended; previously `CheckRedirect` returned `http.ErrUseLastResponse`).
- **Credentials:** URL userinfo is removed from the request URL and sent as an explicit `Authorization: Basic …` header, precomputed at construction (amended; `RoundTrip` alone does not apply userinfo).
- **Connection limits:** `MaxConnsPerHost`, `MaxIdleConnsPerHost`, and `MaxIdleConns` are all set to `C`, with a finite idle timeout.
- **Response-header limit:** `MaxResponseHeaderBytes = 64 KiB` (amended; Go's default is 10 MiB per response). Larger headers fail the attempt as category 2. This is a transport-level bound, accounted separately from notifier-owned buffers (ADR-0006).
- **Deadline:** the per-attempt context is the **only** deadline.
- **Response body:** read up to a fixed application-level limit `L`, then always closed. A body-read failure before EOF or `L` is a category-2 failure.
- **Drain buffer:** draining uses an explicit read loop into **one fixed 8 KiB buffer owned by each worker**, reused across that worker's attempts. `io.Discard`'s `sync.Pool`-backed buffers are deliberately not used, because a dynamically sized pool can't give a strict bound. Drain scratch is therefore ≤ C × 8 KiB.
- **Error text:** never contains the URL.
- **Request body** (amendment 2): one-shot and non-replayable for every message, empty ones included (`GetBody == nil`, never `http.NoBody`). Once a body byte has been read, the transport can't send the request again.
- **Connection lifecycle** (amendment 2): a transport-owned **connection registry** wraps the dialer, tracks every connection and in-flight dial, and closes all of them before `Close` returns. It also holds a **C-slot semaphore**, so open sockets + in-flight dials ≤ C at every instant (OQ-8). It adds no goroutine.
- **Testing:** tests reach an in-memory receiver through an **unexported** dial hook, so the real production transport configuration is what gets tested.

**Why:** Go's `net/http` defaults contradict our requirements:
- redirects turn a POST into a GET (D4, LIB-F2);
- connections are unbounded, and only 2 idle connections per host are kept (LIB-N4, AC3);
- unbounded body reads (AC2);
- `*url.Error` text exposes the username (AC9).

Owning the client is the only way to *guarantee* what the requirements promise.

## Considered options

- **Public injection of `http.Client` / `RoundTripper`, or a public `DialContext`.** Rejected. Redirects and connection limits would become the caller's responsibility, and the public API would grow for testing convenience only.
- **`http.Client.Timeout`.** Rejected. It would add a second deadline beside the attempt context, which makes classification ambiguous.
- **"Headers 2xx = delivered, ignore the body."** Rejected. A reset mid-body would count as delivered, which contradicts LIB-F6g(c).
- **Keeping `*url.Error` in the cause chain, or stripping only the userinfo.** Rejected. The full URL can still carry secrets, for example in the query string.
- **`http.Client` with `CheckRedirect` returning `http.ErrUseLastResponse`** (the original choice, superseded 2026-11-27). Rejected. For 301/302/303/307/308, Go's `http.Client.Do` parses the `Location` header **before** it consults `CheckRedirect` (verified in Go 1.26.11 `client.go`). An unparsable `Location` makes `Do` return an error with the body already closed, so a non-2xx response would be misreported as category 2, contradicting D4 and LIB-F6f. Detecting that error by its text would be fragile.
- **Keeping Go's default 10 MiB response-header limit.** Rejected. It is bounded, but allows ≈ 640 MiB of transient header buffering at C = 64, which is out of proportion to every other bound (AC2).

## Amendment (2026-11-27, technical specification review)

**Trigger:** the specification review found the `Location`-parsing behaviour described above (spec OQ-1) and the unconstrained response-header size (spec OQ-4).

**Changes:**
1. Replace `http.Client.Do` with `Transport.RoundTrip`.
2. Strip userinfo from the request URL and set Basic `Authorization` explicitly. This mirrors `http.Client`'s rule: set when the URL has userinfo, with the password empty if absent.
3. Set `MaxResponseHeaderBytes = 64 << 10`. HTTP/2 applies it as a header-list limit with Go's padding of 10 × 32 B.

**Unchanged:** ownership of the transport, connection limits, the attempt context as the only deadline, the bounded drain, the safe error types, the dial-hook test seam, and the transport-retry analysis. `shouldRetryRequest` lives in `Transport.roundTrip`, so it applies identically when `RoundTrip` is called directly.

**Requirements:** none changed. D4, LIB-F2, LIB-F6f, and AC9 are now met by construction.

**Error text:** `Transport.RoundTrip` doesn't wrap errors in `*url.Error`, and none of its error texts include the request URL (verified in Go 1.26.11 `transport.go`). Stripping `*url.Error` stays as a defensive rule.

## Amendment 2 (2026-11-28, toolchain spikes; owner decisions F1 and F2)

**Trigger:** spike results recorded in ticket 02.
- **S3/F2:** Go's HTTP/2 client has its own retry rule. With a replayable body, it resends a POST the receiver has already read: after `REFUSED_STREAM`/`GOAWAY` on 1.26 and 1.27, and on 1.26 also after `RST_STREAM(PROTOCOL_ERROR)`, without limit (101 POSTs in 0 s of fake time).
- **S1/F1:** after an interrupted HTTP/2 attempt, `CloseIdleConnections` leaves the connection open until `IdleConnTimeout` (30 s). The cancelled stream is removed asynchronously, and `closeIfIdle` skips a connection that still has streams.

**Changes:**
1. **Non-replayable request body (F2).**
   - Construction: `Body = io.NopCloser(bytes.NewReader(msg))`, `ContentLength = int64(len(msg))`, `GetBody = nil`, for every message, empty ones included. Never `http.NoBody`.
   - After any body byte has been read, the transport can't send the request again on HTTP/1 or HTTP/2. HTTP/2 refuses with "cannot retry … after Request.Body was written", and HTTP/1 `rewindBody` returns `errCannotRewind`.
   - **What remains:** only retries where Go establishes that the request wasn't committed to a connection and no body byte was read: HTTP/2 `errClientConnUnusable`, and the no-cached-connection path, guarded by `rewindBody`.
   - **What is lost:**
     - the HTTP/1 reused-connection `nothingWrittenError` resend, which now surfaces as category 2;
     - the HTTP/2 `REFUSED_STREAM`/`GOAWAY` resends. _Accepted by the owner on 2026-11-28 (OQ-7):_ a receiver with a low effective concurrent-stream limit may refuse requests before processing them. Such refusals may surface as category 2, with no automatic retry, and delivery is reported as unconfirmed. Generic category 2 is not claimed safe to resubmit, because it can also follow processing. Guidance, not a guarantee: configure `C` no higher than a known effective stream limit.
   - An empty message keeps a non-nil body with `ContentLength == 0`, which Go treats as unknown length. HTTP/1 may then frame it as an empty chunked body. HTTP/2 sends an empty body. The receiver sees zero payload bytes. `Content-Length: 0` is not promised; LIB-NIL2 already allows "an equivalent empty body".
   - This bounds what is sent. It is **not** exactly-once delivery (D3).
2. **Connection registry (F1).**
   - **Wrapping and tracking:**
     - The transport's `DialContext` wraps the production dialer or the test hook.
     - Every returned `net.Conn` is wrapped and tracked, and every in-flight dial is tracked with a registry-owned cancel function, all under one mutex.
   - **Lifecycle:** one-way `open → closing`. Once closing:
     - new dials are refused;
     - a dial that returns afterwards closes its connection at once and returns an error.
   - **Strict C (OQ-8, decided 2026-11-28):**
     - a slot channel of capacity exactly C;
     - a slot is reserved before each underlying dial and transferred to the tracked connection on success;
     - it is released on a failed dial, or only after the underlying `Close` has returned;
     - the slot wait selects on the attempt context (carried as a request-context value, because net/http's dial context is `WithoutCancel`), the dial context and the registry's closing channel.
   - **Closure** (**closing-first**), after all workers and handlers have completed and before `Close` returns:
     1. `open → closing` under the mutex;
     2. wake and refuse waiting and new dials;
     3. `Transport.CloseIdleConnections` outside the mutex (idle connections close gracefully);
     4. cancel in-flight dials;
     5. close every remaining tracked connection outside the mutex;
     6. wait until connections, dials and slot tokens are zero.

     _(The first version of this amendment called `CloseIdleConnections` before closing. That order is superseded: slots freed by `CloseIdleConnections` must not let a woken dial start during shutdown.)_
   - **Concurrency:**
     - Closes happen outside the mutex.
     - `trackedConn.Close` is idempotent and safe under concurrent calls.
     - There is no watcher goroutine and no timer.

**Unchanged:**
- AD5 H7's guarantee and LIB-T1 (kept exactly; no post-`Close` cleanup window);
- AD1's limit of `C` application goroutines;
- ownership of the transport, connection limits, the deadline model, the drain and the error types;
- the public API.

**Requirements:** no criterion changed. D3 gets a dated clarification that supersedes its 2026-11-27 transport-retry note, which is kept as history (requirements §3.4).

**Consequences of amendment 2:**
- **Abortive close:** connections still active at closure are closed without TLS `close_notify`. Idle ones were closed through the transport first.
- **Hidden optional interfaces:** the wrapper hides `*net.TCPConn`'s optional interfaces (`ReaderFrom`, `CloseWrite`). Request writes go through `bufio`, and `CloseWrite` is used only for 101 upgrade bodies, so there is no functional effect.
- **Proxy paths:**
  - HTTP proxies, HTTPS through HTTP `CONNECT`, and SOCKS5 all dial through the wrapped `DialContext`.
  - The spike exercised only a plain HTTP proxy.
  - A 2026-11-28 harness-feasibility check, not product verification, showed that a standard-library-only, `synctest` harness can exercise `CONNECT` and SOCKS5, including through `ProxyFromEnvironment` in a child process.
  - The product tests for those paths are in the specification's test plan.
- **Socket bound:** on HTTP/2, open sockets were observed above `C` when the receiver limits concurrent streams. The transport frees a connection's per-host slot before the HTTP/2 connection closes its socket. On HTTP/1 it frees the slot just before `conn.Close()`. The registry as specified tracks and closes these sockets but doesn't change their number.
  - **OQ-8 (decided 2026-11-28):** the C-slot semaphore above makes open sockets + in-flight dials ≤ C hold by construction. Measured: 0 violations on both versions. Evidence: spec §9.3.
  - **Transport trade-off (slot retention):** a connection that the transport has retired keeps its slot until its socket closes.
    - On Go 1.26.11 an HTTP/2 connection that receives `GOAWAY` while idle stays open until `IdleConnTimeout`, 30 s after its last activity. On 1.27.4 it closes immediately.
    - At C = 1 on 1.26.11, requests needing a new connection meanwhile fail at their own deadline T, unsent (11 consecutive in the measurement).
    - At C ≥ 2 there were no failures in that scenario.
    - No request exceeds its attempt deadline. `IdleConnTimeout` and T are unchanged.
  - **Throughput cost** against HTTP/2 receivers whose stream limit is below C: some attempts wait for a slot until T, then fail as category 2, unsent (spec §9.3).
  - The observed 2C is not a bound and is not documented as one.

## Consequences

- An **implementation spike** must verify the following combination on Go 1.26 and 1.27:
  - `net.Pipe`-style in-memory connections;
  - `net/http`;
  - TLS / HTTP/2 where applicable;
  - `testing/synctest`.
  It isn't verified yet. The spec's spike S4 additionally verifies `MaxResponseHeaderBytes` enforcement for HTTP/1 and HTTP/2 on both Go branches.
  _Done 2026-11-27 (ticket 02): S1 and S4 verified on Go 1.26.11 and 1.27.4, with no fallback needed._
- **Closing the body early doesn't guarantee the connection is discarded.** Go 1.27's transport is reported to do its own bounded asynchronous cleanup drain after an HTTP/1 body is closed (documented as up to 256 KB or 50 ms; still to be verified). Our application-level limit `L` is distinct from that version-specific behaviour, and response handling must stay bounded on both supported versions. _Verified 2026-11-27 (S2): 256 KiB / 50 ms on 1.27.4; 1.26.11 always discards. Since amendment 2, the connection registry closes a connection still draining at shutdown._
- **No idempotency headers are ever sent**, so the transport never retries a POST after any of its bytes were written. The transport may still resend a POST on a new connection when a *reused* connection failed before **any** byte was written (verified in go1.25.5 and go1.26.11 source, `shouldRetryRequest`). The receiver can't have seen that first try, so D3's "one application-level attempt" holds.
  _Superseded by amendment 2 (2026-11-28); kept as history._ The sentence holds for HTTP/1 only, and only with a replayable body. Go's HTTP/2 client resends a fully-written POST. With the non-replayable body of amendment 2, no POST is resent after any body byte was read, and the HTTP/1 pre-write resend described above no longer happens.
