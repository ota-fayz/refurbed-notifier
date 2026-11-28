# 03: Library tracer bullet: one message delivered end to end

**What to build:** A caller can construct a client with a URL and a handler, call Notify, and see the receiver get a POST with the exact raw body, then call Close and have it return once everything queued is delivered. This cuts through every library layer: `Config` with defaults, the library-owned `Transport` used via `RoundTrip` (no `http.Client`), the credential-free target URL, the fixed pool of C workers, Notify as reserve then copy then handoff, a basic drain and body close, and a graceful Close that ends with `CloseIdleConnections` followed by connection-registry closure. _(Spec revision 3:)_ every request is built by `newAttemptRequest` with a one-shot body (`GetBody == nil`, never `http.NoBody`, empty messages included), and the transport's `DialContext` is the connection-registry wrapper (`registry.go`). The wrapper includes the C-slot semaphore: open sockets + in-flight dials ≤ C by construction, and the slot wait observes the attempt context carried as a request-context value (spec §4.6, SD20; OQ-8). The graceful Close runs the registry's closing-first shutdown (SD21). It also builds the in-memory receiver test harness (`dialContext` seam) that later library tickets reuse.

**Blocked by:** 01 (Module scaffolding and CI), 02 (Toolchain spikes S1–S4)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.1, §4.2, §4.4, §4.5, §4.6 (including step 2 and "Connection registry"), §4.7 (graceful path), §4.8, §5.3, §5.11

## Acceptance criteria

- [x] **LIB-F2**: Every request targets exactly the configured URL; 3xx responses are never followed (including malformed or absent `Location`). *Verified by:* Us `TestDelivery_TargetsConfiguredURL` (Request-URI, Host, no userinfo in the request line); Us `TestRedirect_NeverFollowed` (301/302/303/307/308 with valid absolute, relative, **malformed** (`http://[::1`, `%zz`), and absent `Location`: one request seen, no dial or request to the Location)
- [x] **LIB-F4**: Every request uses method `POST`. *Verified by:* Us `TestDelivery_MethodPOST`
- [x] **LIB-F5**: **Raw body** (D10): non-UTF-8 bytes, `\r\n`, NUL and the empty message arrive byte-identical. *Verified by:* Us `TestDelivery_RawBody` (non-UTF-8, `\r\n`, NUL, empty)
- [x] **LIB-P1**: **Snapshot** (D10): overwriting the caller's slice after Notify returns changes neither the sent body nor the handler payload. *Verified by:* Us `TestSnapshot_CallerMutation` (body and handler payload unchanged)
- [x] **LIB-P2**: **Content-Type** (D10): default `application/octet-stream`; a configured valid media type is sent unchanged. *Verified by:* Us `TestContentType`
- [x] **LIB-NIL2**: **nil vs empty, body** (D25): both produce a POST with an empty body: zero payload bytes at the receiver. `Content-Length: 0` or an empty chunked body are both accepted, and neither is required. *Verified by:* Us `TestNil_EmptyBody` (`HTTP1` subtest here; the `HTTP2` subtest lands with ticket 08's TLS harness) + U `TestNewAttemptRequest_OneShotBody`
- [x] **LIB-H2**: **Explicit no-op handler** (D13): construction succeeds and the client delivers normally. *Verified by:* Us `TestConfig_ExplicitNoopHandler`
- [x] **LIB-L2**: **Full drain** (D6): with a healthy receiver and a non-expiring context, Close returns only after every admitted message is delivered. *Verified by:* Us `TestClose_FullDrain`
- [x] **LIB-N5**: With per-request latency `d`, more than one request is in flight at once (parallel delivery). *Verified by:* Us `TestParallelDelivery` (more than 1 in flight; fake elapsed ≈ ⌈N/C⌉·d ≪ N·d)

## Done when

- [x] The in-memory receiver harness (§5.3) is reusable by later tickets and its bubbles exit cleanly.
- [x] The registry unit tests pass: `TestRegistry_RejectsDialsAfterClosing`, `TestTrackedConn_CloseIdempotentConcurrent`, `TestRegistry_SlotWaitHonoursAttemptDeadline`, `TestRegistry_SlotReleasedAfterUnderlyingClose`, `TestRegistry_ShutdownWaitsForAcceptedDialCalls`. `BenchmarkRegistry_DialClose`'s B/op is recorded against the ≤ 256 B estimate (spec §5.11).
- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-28: implemented; local verification done; CI pending.**

**Scope.** The library core is built as specified in spec §4.2–§4.8:
- `config.go`: the full `validate` from §4.3;
- `errors.go` and `failure.go`;
- `client.go`: `Notify` as `reserve` then `handoff`;
- `worker.go`;
- `transport.go`: the transport settings table, `splitCredentials`, `attempt` with the SD20 attempt-context value, `newAttemptRequest`, `drain` and `classify`;
- `registry.go`: the C-slot semaphore and the closing-first `shutdown`;
- `shutdown.go`: the `Close` steps 1–6;
- `hooks.go` and `export_test.go`.

Code paths owned by later tickets exist now, but their tests do not:
- validation details (04);
- failure classification (06, 07);
- interruption (09).

**Tests.**

| Criterion or check | Test |
| --- | --- |
| LIB-F4 | `TestDelivery_MethodPOST` |
| LIB-F2 | `TestDelivery_TargetsConfiguredURL`, `TestRedirect_NeverFollowed` (25 cases) |
| LIB-F5 | `TestDelivery_RawBody` |
| LIB-P1 | `TestSnapshot_CallerMutation` |
| LIB-P2 | `TestContentType` (default, configured, and invalid rejected) |
| LIB-NIL2 | `TestNil_EmptyBody/HTTP1` (both nil and empty sent as an empty chunked body) and `TestNewAttemptRequest_OneShotBody` |
| LIB-H2 | `TestConfig_ExplicitNoopHandler` |
| LIB-L2 | `TestClose_FullDrain` |
| LIB-N5 | `TestParallelDelivery` |
| Registry | `TestRegistry_RejectsDialsAfterClosing`, `TestTrackedConn_CloseIdempotentConcurrent`, `TestRegistry_SlotWaitHonoursAttemptDeadline`, `TestRegistry_SlotReleasedAfterUnderlyingClose` |

- Every graceful close is checked with `assertClosedClean`: zero registry entries and zero open in-memory connections.
- The `HTTP2` subtest of `TestNil_EmptyBody` lands with ticket 08.

**Benchmark.** `BenchmarkRegistry_DialClose`: **168 B/op, 4 allocs/op** on both Go 1.26.11 and 1.27.4 (macOS arm64). That is within the ≤ 256 B-per-entry estimate (ADR-0006, AD6 §7).

**Local verification.** On Go 1.26.11 and 1.27.4, all of these pass:
- gofmt, `go vet`, build, `go test ./...`;
- `go test -race` (3 runs);
- 20 repeated plain runs;
- LANG-1/2/3.

CI (four cells) has not run yet.

**Mutation check** (temporary edits, all restored). Each of these made its test fail:
- removing the snapshot copy;
- setting `GetBody`;
- using `NoBody` for empty messages;
- releasing the slot before the underlying `Close`;
- a slot wait that ignores the attempt context;
- a configured Content-Type that is ignored;
- a single worker;
- a wrong Basic value;
- `Close` returning when the first worker exits. `TestClose_FullDrain` was strengthened, with one slow message, to catch this.

One mutation was not caught: keeping the userinfo in the request URL. net/http never writes userinfo onto the HTTP/1 wire, so no receiver can see it. The credential-free URL is defence in depth (SD12). Credentials in error text are covered by EXE-C2's tests in tickets 08 and 15.

**Code review** (standards and spec axes): no hard violation and no behavioural contradiction of the spec.
- **Fixed:**
  - the glossary wording;
  - `cmp.Or` instead of a local helper;
  - a shared slot-release helper;
  - the `dialFunc` hook type;
  - clearer harness names;
  - shared harness wiring and an `onlyRequest` helper;
  - the `assertClosedClean` helper;
  - the dial-refusal mode in the harness (spec §5.3);
  - the credential precomputation moved to `transport.go` (spec §4.1);
  - one snapshot allocation in `shutdown`.
- **Kept, deliberately:**
  - the `trackedConn.Close` shape (spec §4.6);
  - the `errNoResponse` guard in `newTransportError`, which prevents a nil cause.

**2026-11-28: registry shutdown-accounting correction** (from owner review).
- **The bug:** a `DialContext` call that passed the closing check, but had not yet reserved a slot, was invisible to `shutdown`. `shutdown` could therefore return before that accepted call had settled. Slot waiters had the same gap.
- **The fix:** a mutex-protected `activeDialCalls` counter.
  - It is incremented in the same critical section as the closing check, and decremented exactly once on every return path.
  - `drained` now also requires it to be zero.
  - Refused calls are never counted.
- **Test:** `TestRegistry_ShutdownWaitsForAcceptedDialCalls`, with two subtests. It forces both orderings through an in-package `onDialStage` test hook, which is nil in production. Both subtests fail when the counter is removed from `checkDrained`.
- **Spec:** §4.1 and §4.6 are updated to match.

**2026-11-28: final review, CI green, ticket completed.**

**Final review** (all production files, against spec §4.2–§4.8, the architecture, and ADR-0002/0003/0005/0011).

The registry correction (`4adc888`) passes all ten points:
1. `activeDialCalls` is incremented in the same critical section as the closing check.
2. A single deferred call decrements it exactly once on every return path.
3. `checkDrained` requires `activeDialCalls == 0`.
4. `shutdown` can't return while an accepted call is still running or waiting for a slot.
5. Open sockets + in-flight dials ≤ C.
6. A slot is released only after the underlying `Close` returns.
7. Shutdown is closing-first.
8. No new goroutine, public API or dependency.
9. `trackedConn.Close` runs once, under `sync.Once`.
10. No double release or double decrement, and no lock cycle: `mu` is never held across a dial, a `Close`, a `cancel` or a wait.

Issues found and fixed in `599e3c0`:
- A base dialer returning `(nil, nil)` would have had a nil connection tracked, and its later `Close` would panic. It is now an error, and the slot is released. Regression test: `TestRegistry_NilConnFromDialerIsAnError`.
- The stale placeholder sentence in `doc.go` was corrected.

**Scope of tickets 04–09 is unchanged.** Code paths for their criteria already exist: full validation (04), failure classification (06, 07) and interruption (09). None of their criteria is checked off here. Each of those tickets still owns its tests, and any fix those tests turn up.

**Commits:**
- `77195c2`: documentation, spec revision 3;
- `c4c955e`: implementation;
- `4adc888`: `activeDialCalls` correction;
- `599e3c0`: review fix.

All are on origin/main.

**Local verification** (Go 1.26.11 and 1.27.4, macOS arm64): all of these pass:
- gofmt, vet, build, `go test ./...`;
- `-race` × 5;
- 50 repeated runs;
- 50 race runs of the registry tests;
- LANG-1/2/3.

**Mutation evidence:** all 11 mutations are still caught. The one known blind spot is unchanged: userinfo in the request URL can't be seen at an HTTP/1 receiver.

**Benchmark:** `BenchmarkRegistry_DialClose` is 168 B/op and 4 allocs/op.

**CI:** GitHub Actions run #2 for `599e3c0`, https://github.com/ota-fayz/refurbed-notifier/actions/runs/46126768799. All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
- ubuntu-latest / Go 1.26.x
- ubuntu-latest / Go 1.27.x
- macos-latest / Go 1.26.x
- macos-latest / Go 1.27.x

