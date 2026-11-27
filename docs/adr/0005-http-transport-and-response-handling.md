# The library owns a bounded HTTP transport; responses are drained to a fixed limit; error text never contains the URL

Status: accepted (AD5); **amended 2026-11-27** during the technical-specification review (see "Amendment" below: `Transport.RoundTrip` without `http.Client`; explicit Basic auth; `MaxResponseHeaderBytes`)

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

## Consequences

- An **implementation spike** must verify the following combination on Go 1.26 and 1.27:
  - `net.Pipe`-style in-memory connections;
  - `net/http`;
  - TLS / HTTP/2 where applicable;
  - `testing/synctest`.
  It isn't verified yet. The spec's spike S4 additionally verifies `MaxResponseHeaderBytes` enforcement for HTTP/1 and HTTP/2 on both Go branches.
- **Closing the body early doesn't guarantee the connection is discarded.** Go 1.27's transport is reported to do its own bounded asynchronous cleanup drain after an HTTP/1 body is closed (documented as up to 256 KB or 50 ms; still to be verified). Our application-level limit `L` is distinct from that version-specific behaviour, and response handling must stay bounded on both supported versions.
- **No idempotency headers are ever sent**, so the transport never retries a POST after any of its bytes were written. The transport may still resend a POST on a new connection when a *reused* connection failed before **any** byte was written (verified in go1.25.5 and go1.26.11 source, `shouldRetryRequest`). The receiver can't have seen that first try, so D3's "one application-level attempt" holds.
