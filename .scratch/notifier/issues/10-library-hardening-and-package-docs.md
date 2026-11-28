# 10: Library hardening and package docs

**What to build:** The library is ready for outside callers. Package documentation covers RoundTrip without redirects, Basic auth, the header limit, the defaults and maximums. A runnable `ExampleNew` uses only the public API. Notifier-owned code is proven silent, and a panicking handler crashes the process instead of being swallowed.

**Blocked by:** 04 (Configuration validation), 08 (HTTPS, HTTP/2, Basic auth and the header limit), 09 (Shutdown under deadlines)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.2, §4.15, §5.3

## Acceptance criteria

- [x] **LIB-F1**: The library is importable and usable by a program other than the bundled executable, with no dependency on it. *Verified by:* `ExampleNew` in external `notifier_test` (public API only) · CI LANG-1
- [x] **LIB-H4**: **Notifier-owned code is silent** (D13, D29): no output and no change to the global logger in any scenario. *Verified by:* Us `TestSilence_Capture` + St `TestSilence_Static` + U `TestSilence_GlobalLoggerUnchanged`
- [x] **LIB-X1**: **Handler panic is not swallowed** (D14): a panicking handler terminates the process with Go's panic output. *Verified by:* S `TestHandlerPanic_TerminatesProcess` (§5.3)

## Done when

- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-28: implemented and verified locally; committed on main, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**Scope.** No behaviour change. `doc.go` (comments only) is the package documentation; everything else is tests and harness.

**`doc.go`** (spec §4.15). It states every required item, checked against the code by the spec review:
- **Configuration:**
  - the defaults and maximums (5 s, C 16 / 64, Q 1 024 / 1 048 576, S 65 536 / 64 MiB, the content type), and the (Q + C) × S cap of 1 GiB;
  - `ErrInvalidConfig`;
  - L = 64 KiB and the 30 s idle timeout.
- **Admission:**
  - the order of admission errors: size, closed, queue full;
  - a zero `Client` returns `ErrClosed`;
  - zero-allocation refusals.
- **The handler:**
  - concurrent, must return promptly, must not call `Close`, runs on the workers;
  - its panics terminate the process.
- **Outcomes and delivery:**
  - 2xx is HTTP-level success; categories 1 and 2; the outcome may be unknown; no retries; no durability;
  - the one-shot body and transport retry note; not exactly-once;
  - dispatch, arrival, completion and handler order unspecified (LIB-O1; its test belongs to ticket 18).
- **HTTP behaviour:**
  - Basic auth from URL userinfo as an explicit header, with userinfo stripped, and the HTTPS advice;
  - RoundTrip with no redirects (every 3xx is category 1 with its code);
  - the 64 KiB response-header limit (category 2);
  - at most C sockets on HTTP/1, HTTP/2 and proxies, and abortive closing;
  - the retired-connection slot trade-off (OQ-8);
  - empty message bodies;
  - the OQ-7 stream-limit refusal, the duplicate risk, and the `MaxConcurrency` guidance.
- **Shutdown and logging:**
  - the D29 caveat (net/http may log; the global logger is never modified);
  - `Close` semantics (shared, escalation, earliest deadline wins, no handler after return, may outlast its deadline, the interrupted result carrying the triggering context's error);
  - `Close(nil)`.

**Tests:**

| Criterion | Test |
| --- | --- |
| LIB-F1 | `ExampleNew` (external `notifier_test`, public API only): a real `httptest` receiver, two messages delivered, `Close`, then `Notify` → "notifier: client closed"; verified output. `go list -deps .` shows the root package imports nothing from `cmd/`; CI LANG-1 checks the standard-library-only closure. |
| LIB-H4 | `TestSilence_Capture`: `os.Stdout`/`os.Stderr` swapped for a pipe, `log.SetOutput` to a buffer, `slog.SetDefault` to a capturing handler, all restored on every path. It asserts nothing was written; that the global logger is unchanged while the client runs (against the swapped state) and after restoring (against the original); for three scenarios. |
| LIB-H4 | `TestSilence_Static`: every non-test `.go` file is parsed. Fails on imports of `log`/`log/slog`; on `fmt.Print*`/`fmt.Fprint*` and `os.Stdout`/`os.Stderr`, resolving aliased imports; and on the `print`/`println` builtins. Checks that the core files were read. |
| LIB-H4 | `TestSilence_GlobalLoggerUnchanged`: outside a bubble; log flags, prefix and writer, and `slog.Default()`, are identical before and after deliveries, failures, `Close` and an invalid `New`. |
| LIB-X1 | `TestHandlerPanic_TerminatesProcess`: see below. |

**`TestSilence_Capture` scenarios:**
- deliveries, category 1, and a timeout over HTTP/1;
- an interrupted shutdown with a not-attempted message over HTTP/2;
- refusals (queue full, too large, closed, each asserted), invalid configuration, `Close(nil)`, repeated `Close`, and a zero `Client`.

The test receivers use their own discarding error log, so only notifier-owned output is captured. Scenarios that make net/http log on its own are avoided (D29).

**`TestHandlerPanic_TerminatesProcess` details:**
- It re-executes the test binary with `NOTIFIER_PANIC_CHILD=1` and `GOTRACEBACK=single`, bounded at 30 s.
- The child writes `NOTIFY_RETURNED` after `Notify` returns nil, then blocks; its handler panics with `notifier-panic-marker`.
- The parent asserts exit status 2, `NOTIFY_RETURNED`, `panic: notifier-panic-marker`, a goroutine trace including `(*Client).worker(`, and no "recovered".

Spec §5.3 now names this test `TestHandlerPanic_TerminatesProcess`, with `-test.run=^TestHandlerPanic_TerminatesProcess$`. That matches §6, this ticket and the code. It originally said `TestHandlerPanic`; the discrepancy was resolved by commit `195d96d` (documentation only).

**Harness:**
- `newEnvHTTP`: newEnv with HTTP/1 server options;
- `reexecTest`: the shared re-exec helper, now used by the proxy and panic tests.

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build;
- `go test ./...` (≈ 2.5 s);
- `-race` × 3 (≈ 55 s);
- 20 repeated runs (≈ 45 s);
- ticket 10's tests 50 times;
- LANG-1/2/3.

**Mutation check** (Go 1.26.11, temporary edits, all restored). All 10 were caught, each by clean failures, and the no-op control passed:

| # | Mutation | Caught by |
| --- | --- | --- |
| 1 | `log.Printf` on every outcome | Capture, Static |
| 2 | `fmt.Fprintln(os.Stderr)` on `Close(nil)` | Capture, Static |
| 3 | `slog.Info` on every attempt | Capture, Static |
| 4 | `New` calls `log.SetFlags(0)` | GlobalLoggerUnchanged, Static. Capture can't see this one, because its own slog swap already sets the flags to 0. |
| 4b | `Notify` calls `log.SetPrefix` | Capture (the during-run check), GlobalLoggerUnchanged, Static |
| 5 | the `println` builtin in `Notify` | Static only: `println` writes to fd 2 directly, bypassing `os.Stderr` |
| 6 | handler panic recovered | the panic test: "the child did not terminate within 30 s" |
| 7 | handler run off the worker goroutine | the panic test: no `(*Client).worker` frame |
| 8 | `Notify` admits after `Close` | `ExampleNew` output |
| 9 | printing through an aliased `fmt` import | Static |

**Review** (standards and spec axes). Fixed:
- three `doc.go` overclaims:
  - the size check comes first only for a `Client` made by `New`;
  - the interrupted result carries the triggering context's error;
  - the budget wording;
- glossary terms ("payload", "not delivered", "sent", and "drain" for the response limit);
- the HTTP/1 env rebuilt by hand;
- unasserted refusals in the capture scenario;
- the static check's alias blind spot and a magic file count;
- a misleading comment;
- duplicated re-exec code;
- names shadowing the harness `receiver` type;
- a spec ID in user-facing example docs.

**2026-11-28: CI green; ticket completed.**
- Commits on origin/main:
  - `69c0336`, "Document the package and prove silence and panic behaviour (ticket 10)";
  - `195d96d`, "Spec 5.3: name the panic test TestHandlerPanic_TerminatesProcess" (documentation only; it resolves the §5.3 naming discrepancy above).
- Both were pushed together, so the CI run for the head commit covers both: GitHub Actions run #13 (attempt 1) for `195d96d`, https://github.com/ota-fayz/refurbed-notifier/actions/runs/46179671864.
- All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- Checked, 5 boxes in all:
  - all 3 acceptance criteria: LIB-F1, LIB-H4, LIB-X1;
  - both Done-when items.
- The local verification and the mutation results above are unchanged.

