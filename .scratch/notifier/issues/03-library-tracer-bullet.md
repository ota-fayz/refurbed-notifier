# 03: Library tracer bullet: one message delivered end to end

**What to build:** A caller can construct a client with a URL and a handler, call Notify, and see the receiver get a POST with the exact raw body, then call Close and have it return once everything queued is delivered. This cuts through every library layer: `Config` with defaults, the library-owned `Transport` used via `RoundTrip` (no `http.Client`), the credential-free target URL, the fixed pool of C workers, Notify as reserve then copy then handoff, a basic drain and body close, and a graceful Close that ends with `CloseIdleConnections` followed by connection-registry closure. _(Spec revision 3:)_ every request is built by `newAttemptRequest` with a one-shot body (`GetBody == nil`, never `http.NoBody`, empty messages included), and the transport's `DialContext` is the connection-registry wrapper (`registry.go`). The wrapper includes the C-slot semaphore: open sockets + in-flight dials ≤ C by construction, and the slot wait observes the attempt context carried as a request-context value (spec §4.6, SD20; OQ-8). The graceful Close runs the registry's closing-first shutdown (SD21). It also builds the in-memory receiver test harness (`dialContext` seam) that later library tickets reuse.

**Blocked by:** 01 (Module scaffolding and CI), 02 (Toolchain spikes S1–S4)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.1, §4.2, §4.4, §4.5, §4.6 (including step 2 and "Connection registry"), §4.7 (graceful path), §4.8, §5.3, §5.11

## Acceptance criteria

- [ ] **LIB-F2**: Every request targets exactly the configured URL; 3xx responses are never followed (including malformed or absent `Location`). *Verified by:* Us `TestDelivery_TargetsConfiguredURL` (Request-URI, Host, no userinfo in the request line); Us `TestRedirect_NeverFollowed` (301/302/303/307/308 with valid absolute, relative, **malformed** (`http://[::1`, `%zz`), and absent `Location`: one request seen, no dial or request to the Location)
- [ ] **LIB-F4**: Every request uses method `POST`. *Verified by:* Us `TestDelivery_MethodPOST`
- [ ] **LIB-F5**: **Raw body** (D10): non-UTF-8 bytes, `\r\n`, NUL and the empty message arrive byte-identical. *Verified by:* Us `TestDelivery_RawBody` (non-UTF-8, `\r\n`, NUL, empty)
- [ ] **LIB-P1**: **Snapshot** (D10): overwriting the caller's slice after Notify returns changes neither the sent body nor the handler payload. *Verified by:* Us `TestSnapshot_CallerMutation` (body and handler payload unchanged)
- [ ] **LIB-P2**: **Content-Type** (D10): default `application/octet-stream`; a configured valid media type is sent unchanged. *Verified by:* Us `TestContentType`
- [ ] **LIB-NIL2**: **nil vs empty, body** (D25): both produce a POST with an empty body: zero payload bytes at the receiver. `Content-Length: 0` or an empty chunked body are both accepted, and neither is required. *Verified by:* Us `TestNil_EmptyBody` (`HTTP1` subtest here; the `HTTP2` subtest lands with ticket 08's TLS harness) + U `TestNewAttemptRequest_OneShotBody`
- [ ] **LIB-H2**: **Explicit no-op handler** (D13): construction succeeds and the client delivers normally. *Verified by:* Us `TestConfig_ExplicitNoopHandler`
- [ ] **LIB-L2**: **Full drain** (D6): with a healthy receiver and a non-expiring context, Close returns only after every admitted message is delivered. *Verified by:* Us `TestClose_FullDrain`
- [ ] **LIB-N5**: With per-request latency `d`, more than one request is in flight at once (parallel delivery). *Verified by:* Us `TestParallelDelivery` (more than 1 in flight; fake elapsed ≈ ⌈N/C⌉·d ≪ N·d)

## Done when

- [ ] The in-memory receiver harness (§5.3) is reusable by later tickets and its bubbles exit cleanly.
- [ ] The registry unit tests pass: `TestRegistry_RejectsDialsAfterClosing`, `TestTrackedConn_CloseIdempotentConcurrent`, `TestRegistry_SlotWaitHonoursAttemptDeadline`, `TestRegistry_SlotReleasedAfterUnderlyingClose`. `BenchmarkRegistry_DialClose`'s B/op is recorded against the ≤ 256 B estimate (spec §5.11).
- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
