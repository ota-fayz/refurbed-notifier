# Technical Specification: repository organization (test-file structure)

Status: needs-triage (draft for the maintainer's review; `/to-tickets` and implementation are gated on explicit approval)

Date: 2026-11-30

Branch: `repo-organization`, local only, created from `main` at `e294a998ab563669526e7fdf7e7186cb5ab5a825`. It has no upstream.

Binding inputs:
- the design discussion of 2026-11-30, decisions Q1–Q9 and the maintainer's seven safety requirements (§3);
- `docs/adr/0011-module-package-and-test-boundaries.md`;
- `docs/architecture.md` (AD11, AD12);
- `.scratch/notifier/spec.md` (§3 file table, §5.3, §5.4, §6);
- `CLAUDE.md` and `docs/agents/issue-tracker.md` (location of specs and tickets).

This specification and any tickets made from it are not part of the commit sequence in §9. The maintainer decides whether and when to commit them.

---

## 1. Goal and scope

Make the repository easier to navigate for an experienced Go engineer by reorganizing **test files only**. The changes are:
- clearer test-file names;
- consolidation of small test files by the behaviour they verify;
- one rule for where shared test infrastructure lives;
- a short Repository layout section in the README;
- a correction of stale status lines in two documents.

**Behaviour is the absolute priority.** The application, the library, their public API and every test must behave exactly as they do at the baseline commit. If a step creates doubt about behaviour or coverage, that step is not taken.

### 1.1 Non-goals

- No change to any production source file, its contents or its name.
- No new package, directory or test-only exported API. No generic `tests/` directory.
- No change to `go.mod`, `scripts/`, `.github/`, `GLOSSARY.md`, `docs/requirements.md` or `docs/adr/`. In `docs/agents/` and `CLAUDE.md` nothing changes either, and the historical tickets in `.scratch/notifier/issues/` stay as they are.
- No refactoring: no identifier is renamed, and no declaration's source is edited. This includes the production function `drain`.
- No test is removed, rewritten, simplified, weakened, renamed or split. The same applies to every helper, fixture, benchmark, example and assertion.
- No push, merge, rebase or reset, and no change to `main`.

---

## 2. Baseline (verified 2026-11-30)

| Item | Value |
| --- | --- |
| Commit | `e294a99` on `main`, clean, equal to `origin/main` |
| Local toolchains | go1.26.11 (default); go1.27.4 in the module cache |
| Shuffled run | `go test -count=1 -shuffle=on ./...` passed for all 7 packages |
| Declared `Test*`/`Benchmark*`/`Example*` functions | 172, including `TestMain`; `go test -list` reports 171 names (it excludes `TestMain`, which stays covered by its declaration fingerprint) |
| Production files | 17 (§2.1) |
| Test files | 54 (§2.2) |
| `init()` functions | none, in production or test code |
| Build constraints | none in any Go file (§8) |

### 2.1 Production files: 17, all unchanged

| Package | Files |
| --- | --- |
| root `notifier` (10) | `client.go` `config.go` `doc.go` `errors.go` `failure.go` `hooks.go` `registry.go` `shutdown.go` `transport.go` `worker.go` |
| `cmd/notify` (2) | `main.go` `run.go` |
| `cmd/notify/internal` (5) | `app/app.go` `cli/cli.go` `input/linereader.go` `report/report.go` `schedule/schedule.go` |

### 2.2 Test files: 54

| Package | Count | Files |
| --- | --- | --- |
| root, `package notifier` | 3 | `export_test` `registry_test` `registry_shutdown_test` |
| root, `package notifier_test` | 28 | `admission` `adversarial` `body` `classification` `config` `connbound` `connclose` `delivery` `docs` `drain_parallel` `drain` `emptybody` `example` `failures` `h2limits` `h2raw` `handler_bounds` `harness` `https` `noreplay` `panic` `payload` `proxy` `registry_client` `retention` `shutdown` `silence` `tls_harness` |
| `cmd/notify` | 8 | `credentials` `diagnostics` `exit` `harness` `imports` `main` `run` `signals` |
| `internal/app` | 7 | `e2e` `input` `loop` `pending` `retention` `signal` `ticks` |
| `internal/cli` | 1 | `cli` |
| `internal/input` | 3 | `bounds` `export` `linereader` |
| `internal/report` | 3 | `failures` `render` `reporter` |
| `internal/schedule` | 1 | `schedule` |

The file names omit the `_test.go` suffix.

---

## 3. Hard constraints

1. **Do not break anything that works.** Production behaviour, public API, concurrency semantics, HTTP, delivery, error handling and shutdown stay unchanged.
2. **ADR-0011 holds.** There is one module and a single root `package notifier`. Every root-package file stays in the root directory (Q1).
3. **Declarations move only when their source stays byte-identical** (Q2, safety requirements 2 and 5).
   - A top-level declaration moves as a whole.
   - Its doc comment and any trailing line comment move with it.
   - If a move would need any change to the declaration, it stays where it is.
4. **Only import blocks change.** They are the only lines of existing test source that may change: imports are added or removed as declarations leave or arrive, and `gofmt` runs. If two imports would need the same local name, the declaration does not move.
5. **Each source file's declarations stay together in a merged file.** They keep their original relative order and are appended after the target's existing declarations.
6. **Test names are fixed.** Every test, benchmark and example keeps its name, including all 161 names referenced by `.scratch/notifier/spec.md`.
7. **Organization, README and status-line changes go in separate commits** (safety requirement 4).
8. **Nothing is pushed or merged.** Work stops after local validation for the maintainer's review (safety requirement 7).

---

## 4. Decisions

| ID | Decision |
| --- | --- |
| Q1 | Every file of `package notifier` stays at the root, with no subdirectories. Go requires a package's tests to sit in its directory. `export_test.go` seams exist only in the root test binary. Some tests also read files from the package directory (§7). |
| Q2 | Whole declarations may move between files of the same package, byte-identical (§3.3). |
| Q3 | Shared, general infrastructure lives in harness files: network, receivers, test environment, handler fixtures, goroutine checks, child-process plumbing. Helpers specific to one area stay with that area, even when other files use them. The two-or-more-files rule is not applied mechanically. |
| Q4 | Harness files use the `harness_` prefix, so they sort together. |
| Q5 | No-replay and no-retry tests are grouped by the guarantee they verify (D3, LIB-F6e), across HTTP/1 and HTTP/2, in `noreplay_test.go`. |
| Q6 | The same principle applies to `cmd/notify` and its internal packages, without merging their behaviour-focused test files. |
| Q7 | A short "Repository layout" section is added to the end of `README.md` (§10.1). |
| Q8 | The stale status lines in `docs/architecture.md` and `.scratch/notifier/spec.md` are corrected, status only (§10.2). |
| Q9 | Specs and tickets stay under `.scratch/`, following the project convention. Historical tickets are not edited. |

### 4.1 Amendments found while writing this specification (need approval)

A read-only dependency analysis of the planned moves found three facts. The design approved earlier listed slightly different details for these points.

| ID | Approved earlier | Fact | Amendment |
| --- | --- | --- | --- |
| A1 | `reexecTest` and `withoutProxyVars` move from `proxy_test.go` to `harness_test.go` | `withoutProxyVars` removes `proxyChildEnv`, a proxy-only constant declared in `proxy_test.go`, from the child's environment. Moving it would make the harness depend on a behaviour file, or would drag a proxy-specific constant into the harness. | **Both stay in `proxy_test.go`.** This follows the refined Q3 rule: they are tied to the proxy tests, even though `panic_test.go` also uses `reexecTest`. |
| A2 | `(*child).exited` and any other `child` method used outside its file move to `cmd/notify/harness_test.go` | The methods `signal`, `signalIfRunning`, `exited`, `awaitStderr` and `firstSignalHandled` in `signals_test.go` are used only by `signals_test.go`. The earlier report of cross-file use was a text-match false positive. | **No `child` method moves.** |
| A3 | `exitStatus` moves to `cmd/notify/harness_test.go` | `exitStatus` references `exitTimeout`, which `main_test.go` declares in a two-constant group with `testInterval`. Both are general subprocess settings: `exitTimeout` is used by 4 files and `testInterval` by 5. | **The whole `const ( testInterval …; exitTimeout … )` group moves, byte-identical**, together with `exitStatus`. |
| A4 | Commit 13 adds orientation comments to all 6 harness files | `harness_test.go`, `tls_harness_test.go`, `h2raw_test.go` and `cmd/notify/harness_test.go` already have a file-level comment after the package clause. | **Commit 13 adds comments only to the 2 harness files that have none:** `internal/app/harness_test.go` (new) and `internal/report/harness_test.go` (renamed). Existing comments are not changed. |

The analysis also confirmed one detail inside the approved design. `assertOnePostEach` is used only by `TestOneAttemptPerAdmission`, so it moves with that test into `noreplay_test.go` (commit 7).

---

## 5. Target structure

### 5.1 Root package: 10 production files (unchanged) and 22 test files

| File | Role | Built from |
| --- | --- | --- |
| `export_test.go` | Test seams (`package notifier`) | unchanged |
| `harness_test.go` | In-memory network, receivers, `env`, shared fixtures and checks | itself, plus §6 commit 2 |
| `harness_tls_test.go` | In-memory TLS, certificates, `newEnvHTTPS`, `streamLimit` | renamed from `tls_harness_test.go`, plus `http1OnlyTLS` |
| `harness_h2_test.go` | Raw HTTP/2 receiver and its environment | renamed from `h2raw_test.go`, plus `h2Timeout` and `newEnvH2Raw` |
| `admission_test.go` | Budget, refusals, precedence, concurrency (LIB-Q, LIB-N, LIB-P, LIB-C1) | itself, plus `TestParallelDelivery` |
| `adversarial_test.go` | LIB-X2 robustness | unchanged |
| `classification_test.go` | Status and transport classification, attempt timeout | unchanged |
| `config_test.go` | Configuration (LIB-H1–H3, validation) | itself, plus `TestConfig_ExplicitNoopHandler` |
| `connections_test.go` | Socket bound C; no connection left after Close | renamed from `connclose_test.go`, plus `connbound_test.go` |
| `delivery_test.go` | What the receiver gets: method, URL, body, Content-Type, nil body, Basic auth | itself, plus `payload_test.go` (minus 1), `emptybody_test.go` and `https_test.go` |
| `docs_test.go` | Documentation presence | unchanged |
| `example_test.go` | `ExampleNew` | unchanged |
| `handler_test.go` | ErrorHandler calls, handler concurrency bound, stage separation | renamed from `handler_bounds_test.go` (minus 2 tests), plus `failures_test.go` |
| `noreplay_test.go` | At most one attempt per admission, HTTP/1 and HTTP/2 | itself, plus `h2limits_test.go`, `TestOneAttemptPerAdmission`, `assertOnePostEach` and `TestHTTP1_ReusedConnPreWriteFailureIsCat2` |
| `panic_test.go` | LIB-X1 handler panic (re-exec) | unchanged |
| `proxy_test.go` | Proxy paths (re-exec) | unchanged (A1) |
| `registry_test.go`, `registry_shutdown_test.go` | White-box registry tests | unchanged |
| `registry_client_test.go` | Black-box registry tests | unchanged |
| `response_body_test.go` | Reading, draining and not retaining response bodies (LIB-B1–B8) | renamed from `body_test.go`, plus `drain_test.go` and `retention_test.go` |
| `shutdown_test.go` | Close, drain, interrupt, escalation (LIB-L, LIB-C2) | itself, plus `TestClose_FullDrain` |
| `silence_test.go` | LIB-H4 | unchanged |

**Removed (9):** `connbound` `drain` `drain_parallel` `emptybody` `failures` `h2limits` `https` `payload` `retention`

**Renamed (5):** `tls_harness` → `harness_tls` · `h2raw` → `harness_h2` · `body` → `response_body` · `handler_bounds` → `handler` · `connclose` → `connections`

That gives 31 − 9 = 22 test files.

### 5.2 `cmd/notify` and internal packages

| Package | Change | Test files |
| --- | --- | --- |
| `cmd/notify` | General helpers move into the existing `harness_test.go` (commit 11) | 8 → 8 |
| `internal/app` | New `harness_test.go` with the fake Notifier family (commit 12) | 7 → 8 |
| `internal/report` | `failures_test.go` renamed to `harness_test.go`, with no content change | 3 → 3 |
| `internal/input`, `internal/cli`, `internal/schedule` | unchanged | 3, 1, 1 |

### 5.3 Totals

| | Before | After |
| --- | --- | --- |
| Production files | 17 | 17 (byte-identical) |
| Test files | 54 | 46 |
| Declared `Test*`/`Benchmark*`/`Example*` functions, including `TestMain` | 172 | 172 (same names, byte-identical) |
| Names reported by `go test -list`, excluding `TestMain` (covered by its fingerprint) | 171 | 171 (same names, same packages) |

---

## 6. Declaration moves, commit by commit

All moves are byte-identical (§3.3). Methods move with their type. In the tables below, "→" names the target file. A file name in parentheses is the file's name at that point in the sequence.

### Commit 1: pure renames with `git mv`, zero content change

| From | To |
| --- | --- |
| `tls_harness_test.go` | `harness_tls_test.go` |
| `h2raw_test.go` | `harness_h2_test.go` |
| `body_test.go` | `response_body_test.go` |
| `handler_bounds_test.go` | `handler_test.go` |
| `connclose_test.go` | `connections_test.go` |
| `cmd/notify/internal/report/failures_test.go` | `cmd/notify/internal/report/harness_test.go` |

### Commit 2: root shared infrastructure into the harness files

| Declarations | From | → |
| --- | --- | --- |
| `type holdingReceiver`, `newHoldingReceiver`, `(*holdingReceiver).release`, `(*holdingReceiver).releaseAll`, `newHeldEnv`, `fillInFlight` | `admission_test.go` | `harness_test.go` |
| `slowReceiver` | `drain_parallel_test.go` | `harness_test.go` |
| `type blockingHandler`, `newBlockingHandler`, `(*blockingHandler).handle`, `(*blockingHandler).releaseAll`, `(*blockingHandler).stats` | `handler_test.go` | `harness_test.go` |
| `bubbleGoroutines`, `var clientFrames`, `assertNoClientGoroutines` | `connections_test.go` | `harness_test.go` |
| `http1OnlyTLS` | `connections_test.go` | `harness_tls_test.go` |
| `const h2Timeout`, `newEnvH2Raw` | `noreplay_test.go` | `harness_h2_test.go` |

After commit 2, this holds for the root harness files: Among test-file declarations, a harness file references only declarations in harness files of its own package, plus `export_test.go` in the root. References to production code and imported packages are unrestricted. That covers the library, the package's own production code, other module packages the file already imports, and the standard library. Today `harness_test.go` uses `slowReceiver` from `drain_parallel_test.go`; this commit removes that backwards dependency.

**Kept with their area, although shared (Q3):**

| Declarations | Stay in |
| --- | --- |
| `closeAsync`, `wantInterrupted`, `failuresBy`, `settleReceiver`, `raceNotifyAgainstClose` | `shutdown_test.go` |
| `sendOne`, `sendOneOn`, `headers`, `endless`, `wantByStatus`, `wantCategory2`, `type bodyResult`, `const drainLimit`, `const attemptTimeout` | `response_body_test.go` |
| `validConfig`, `countingDial` | `config_test.go` |
| `reexecTest`, `withoutProxyVars` (A1) | `proxy_test.go` |

### Commits 3–10: root consolidation, one target per commit

| # | Target | Declarations moved in | Source files deleted |
| --- | --- | --- | --- |
| 3 | `config_test.go` | `TestConfig_ExplicitNoopHandler` (from `payload_test.go`) | none |
| 4 | `delivery_test.go` | from `payload_test.go`: `TestDelivery_RawBody`, `TestSnapshot_CallerMutation`, `TestContentType`<br>from `emptybody_test.go`: `type rawRequest`, `serveRawHTTP1`, `TestNil_EmptyBody`, `TestNewAttemptRequest_OneShotBody`<br>from `https_test.go`: `TestBasicAuthFromUserinfo_HTTPS` | `payload_test.go`, `emptybody_test.go`, `https_test.go` |
| 5 | `response_body_test.go` | from `drain_test.go`: `type scriptedReader`, `type readStep`, `(*scriptedReader).Read`, `TestDrain_ErrorAtLimitCompletesDrain`, `TestDrain_ErrorBeforeLimitIsCat2`, `type countingReader`, `(*countingReader).Read`, `TestDrain_ReadsAtMostL`<br>from `retention_test.go`: `TestRedirect_BodyClosedNoLeak`, `const canary`, `var canaryAsBytes`, `TestNoBodyRetention`, `TestAttempt_ClearsEntireDrainScratch` | `drain_test.go`, `retention_test.go` |
| 6 | `handler_test.go` | `TestDeliveryError_OncePerFailure`, `TestNil_FailureLenZero`, `TestDuplicatePayloads` (from `failures_test.go`) | `failures_test.go` |
| 7 | `noreplay_test.go` | from `h2limits_test.go`: `processedCounts`, `TestHTTP2StreamLimit_UnconfirmedNeverDuplicated`<br>from `handler_test.go`: `TestOneAttemptPerAdmission`, `assertOnePostEach`, `TestHTTP1_ReusedConnPreWriteFailureIsCat2` | `h2limits_test.go` |
| 8 | `connections_test.go` | `TestConnectionBound` (from `connbound_test.go`) | `connbound_test.go` |
| 9 | `shutdown_test.go` | `TestClose_FullDrain` (from `drain_parallel_test.go`) | none |
| 10 | `admission_test.go` | `TestParallelDelivery` (from `drain_parallel_test.go`) | `drain_parallel_test.go` |

Every test moves exactly once. Commit 3 takes `TestConfig_ExplicitNoopHandler` out of `payload_test.go` before commit 4 merges the rest. Commit 7 moves two tests out of `handler_test.go` after commit 6 has filled it.

### Commit 11: `cmd/notify` general helpers into `harness_test.go`

| Declarations | From |
| --- | --- |
| `const ( testInterval …; exitTimeout … )` (A3), `sortedLines` | `main_test.go` |
| `exitStatus`, `counter`, `summaryIn`, `awaitReceived` | `diagnostics_test.go` |
| `hangingReceiver`, `fileInput` | `exit_test.go` |

**Stay where they are:**
- `brokenStderr`, in `diagnostics_test.go` (diagnostics output);
- every `child` method in `signals_test.go` (A2);
- `withCredentials`, `assertNoCredentials`, `authHeaders` and `finished`, in `credentials_test.go`;
- `notifyUntilExit`, in `main_test.go`;
- `failureCounters`, in `exit_test.go`;
- every helper in `run_test.go` and `signals_test.go`.

`harness_test.go` already calls `summaryIn` from `diagnostics_test.go`; this commit removes that backwards dependency.

### Commit 12: new `cmd/notify/internal/app/harness_test.go`

This commit adds a package clause, the needed imports, and these declarations from `loop_test.go`, in their original relative order:
- `type call`, `(call).String`, `type step`, `type script`, `perMessage`, `const maxCalls`;
- `type fakeNotifier`, `newFakeNotifier`, and the methods `Notify`, `Close`, `CloseEnd`, `Closes`, `Calls` and `MaxActive`;
- `perTick`, `type noDiagnostics` with its methods `Offer` and `DeliveryCounts`, `lines` and `assertCalls`.

**Stay in `loop_test.go`, with the tick tests:**
- the tick-loop runner: `type loopRun` and its methods `write`, `eof`, `sleepUntil`, `assertClosedOnceAt` and `returned`;
- `startLoop`, `const I` (with its trailing comment) and `fracI`;
- `TestLoop_FirstTickAtStartPlusI`, `TestLoop_SubmitsOnlyAtTicks` and `TestExitCode`.

**Stay in `input_test.go`:** `reported`, `runReported` and `assertStderrLines` (diagnostics-specific).

### Commit 13: orientation comments (A4)

Each comment goes after the package clause, with one blank line before and after it. It attaches to no declaration and is not a package doc comment.

| File | Comment |
| --- | --- |
| `cmd/notify/internal/app/harness_test.go` | `// Shared test infrastructure: the scripted fake Notifier and common assertions. No tests.` |
| `cmd/notify/internal/report/harness_test.go` | `// Shared test infrastructure: real notifier.Failure values from a real client. No tests.` |

The existing file comments of `harness_test.go`, `harness_tls_test.go`, `harness_h2_test.go` and `cmd/notify/harness_test.go` are not changed.

### Commits 14 and 15: documentation (§10)

---

## 7. Tests that inspect source, files or names

These tests read files, source code or stack frames. The plan keeps each one meaningful, not merely passing.

| Test | What it inspects | Why its coverage is unchanged |
| --- | --- | --- |
| `TestSilence_Static` | Globs `*.go` in the root, skips `_test.go`, and parses each production file for `log`/`log/slog` imports, `fmt.Print*`/`Fprint*`, `os.Stdout`/`os.Stderr`, and the `print`/`println` builtins. Requires that `client`, `config`, `registry`, `shutdown`, `transport` and `worker.go` were checked. | Its input is exactly the 10 production files, which stay byte-identical. Every new or renamed file ends in `_test.go`. The 6 required files still exist. |
| `TestImports_PublicAPIOnly` (`cmd/notify`) | Globs `internal/*` plus `.`. Each directory needs a rule, and at least one production file must be parsed. Checks module imports and `notifier.X` selectors in production files. | No directory is added, and test files are out of scope by design. The same 7 production files are parsed. |
| `TestRegistry_NoGoroutineAdded` | `static` parses `"registry.go"` (no `go` statements, no `time`). The profile subtest flags goroutines created by `connRegistry`, `trackedConn` or `/registry.go:`. | It names an unchanged production file. |
| `TestDocs_NoOrderingContract`, `TestDocs_SIGKILLLimitation` | Parse the package comment of `"doc.go"`, read `"README.md"`, split on blank lines, and require one paragraph that holds every listed term. | `doc.go` is unchanged. The new README section (§10.1) contains none of the required term sets ("no ordering is guaranteed", "dispatch", "arrival", "completion", "SIGKILL", "outcome reports", "graceful shutdown"). So the Ordering and Shutdown paragraphs stay the only matches, and a later loss of either would still fail the test. |
| Stack-frame checks: `clientFrames`, `testOrReceiverFrames`, `checkHandlerStacks`, the panic test's `(*Client).worker` | Package-qualified function names, never test file names. | A move within a package keeps qualified names. `clientFrames` moves byte-identical. |
| Re-exec by name: `reexecTest` (proxy, panic) and the `cmd/notify` harness (`-test.run=^$` plus an environment marker) | Test names | Names are unchanged. |
| `cmd/notify/harness_test.go` `os.Open(in.file)` | Temporary input files the test creates | Not source code. |

The only comment that names another test file is `registry_client_test.go:20`. It names `registry_test.go` and `registry_shutdown_test.go`, and both keep their names. "Below" and "above" in comments refer to limits, not file positions.

---

## 8. Build constraints and initialization order

- **No file-level constraints anywhere.** No Go file has `//go:build`, `// +build`, any `//go:` directive, `import "C"`, `//line` or `//export`. `go list` reports empty `IgnoredGoFiles`, `InvalidGoFiles` and `CgoFiles` for all 7 packages.
- **No OS or architecture suffixes.** No current file name has one. The new names end in `h2`, `tls`, `body`, `harness` or `connections`, none of which is in `go tool dist list`.
- **Package clauses match within every move.** Root moves are all `notifier_test`; `cmd/notify` moves stay in `main` and `app` moves in `app`. The white-box files are not touched.
- **Imports can't clash.** The only named import in any test file is `notifier`, with the same path everywhere. `math/rand/v2` (`connclose`, `shutdown`) and `crypto/rand` (`tls_harness`) never meet in a merge.
- **Initialization order is unaffected.**
  - There are no `init()` functions.
  - Every package-level test variable is a literal or a side-effect-free expression: `allClientStates`, `admissionResult`, `validationRows`, `proxyCases`, `transports`, `pathHTTP1`/`pathTLSHTTP1`/`pathTLSHTTP2`, `clientFrames`, `testOrReceiverFrames`, `canaryAsBytes` (`fmt.Sprint` of a constant), `shutdownSignals` (×2), `readers` and `errWrite`.
  - Go orders initialization by dependency, and by file name only between independent declarations. Without side effects, a move can't change the initialized values.
  - `TestMain` exists only in `cmd/notify/harness_test.go` and is not moved.
- **Expected `go list` after commit 13:**

  | Package | Production | In-package tests | External tests |
  | --- | --- | --- | --- |
  | root | 10 | 3 | 19 |
  | `cmd/notify` | 2 | 8 | 0 |
  | `internal/app` | 1 | 8 | 0 |
  | `internal/cli` | 1 | 1 | 0 |
  | `internal/input` | 1 | 3 | 0 |
  | `internal/report` | 1 | 3 | 0 |
  | `internal/schedule` | 1 | 1 | 0 |

  Ignored, invalid and cgo files stay empty for every package.

---

## 9. Commit sequence: exactly 15 commits, all on `repo-organization`

| # | Kind | Commit |
| --- | --- | --- |
| 1 | organization | Pure renames (§6 commit 1) |
| 2 | organization | Root shared infrastructure into harness files |
| 3 | organization | `config_test.go` |
| 4 | organization | `delivery_test.go` |
| 5 | organization | `response_body_test.go` |
| 6 | organization | `handler_test.go` |
| 7 | organization | `noreplay_test.go` |
| 8 | organization | `connections_test.go` |
| 9 | organization | `shutdown_test.go` |
| 10 | organization | `admission_test.go` (deletes `drain_parallel_test.go`) |
| 11 | organization | `cmd/notify` helpers into `harness_test.go` |
| 12 | organization | New `internal/app/harness_test.go` |
| 13 | comments | Orientation comments in 2 harness files |
| 14 | docs | README Repository layout section |
| 15 | docs | Status lines in `docs/architecture.md` and `.scratch/notifier/spec.md` |

Rules for the sequence:
- One commit per row.
- Commit 1 contains only renames, so git still recognises them as renames.
- Commits 14 and 15 touch only the files named.
- No commit is made on `main`.

---

## 10. Documentation changes (exact)

### 10.1 Commit 14: `README.md`

This section is appended at the end of the file. Nothing else in the README changes.

```markdown
## Repository layout

| Path | Contents |
| --- | --- |
| `*.go` at the root | The library, `package notifier`: one package whose responsibilities are split across files (`config.go`, `client.go`, `worker.go`, `transport.go`, `registry.go`, `shutdown.go`, …). |
| `*_test.go` at the root | The library's tests, one file per behaviour, such as `admission_test.go`, `delivery_test.go`, `response_body_test.go` and `shutdown_test.go`. |
| `harness*_test.go` | Shared test infrastructure, in each package that has it. These files contain no ordinary test functions; `cmd/notify/harness_test.go` also defines `TestMain`. |
| `export_test.go` | Test-only access to unexported code, compiled only into that package's tests. |
| `cmd/notify/` | The command: `main.go` and `run.go`, plus tests that re-run the test binary as the command in a child process. |
| `cmd/notify/internal/` | The command's private packages: `cli` (flags), `input` (line reading), `schedule` (ticks), `report` (diagnostics) and `app` (the event loop). |
| `docs/requirements.md` | Requirements: decisions D1–D29 and the acceptance criteria. |
| `docs/architecture.md` | Architecture decisions AD1–AD13 and their traceability. |
| `docs/adr/` | Architecture decision records. |
| `GLOSSARY.md` | Domain terms. |
| `.scratch/notifier/` | The technical specification (`spec.md`) and the implementation tickets (`issues/`). |
| `docs/agents/`, `CLAUDE.md` | Conventions for coding agents working in this repository. |
| `scripts/lang-checks.sh`, `.github/workflows/ci.yml` | Dependency and Go-version checks, and CI on Ubuntu and macOS with Go 1.26.x and 1.27.x. |
```

### 10.2 Commit 15: status lines (the only edits to these files)

`docs/architecture.md`, line 3:

```diff
-Status: **Architecture design complete** (2026-11-27). AD1–AD13 are agreed and **binding**, including the dated amendments listed below. `/to-spec` has completed. **Technical Specification revision 2** (`.scratch/notifier/spec.md`) has been drafted and is **awaiting final approval**. `/to-tickets` has **not** been run and is gated on that explicit approval.
+Status: **Architecture design complete** (2026-11-27). AD1–AD13 are agreed and **binding**, including the dated amendments listed below. `/to-spec` and `/to-tickets` have completed. **Technical Specification revision 3** (`.scratch/notifier/spec.md`) is implemented: tickets 01–18 (`.scratch/notifier/issues/`) are completed, the last on 2026-11-29 after green CI run #30.
```

`docs/architecture.md`, line 1166:

```diff
-**Architecture Design is complete; AD1–AD13 remain binding.** `/to-spec` has completed. Technical Specification revision 2 (`.scratch/notifier/spec.md`) has been drafted and is awaiting final approval. `/to-tickets` has not been run and is gated on explicit approval.
+**Architecture Design is complete; AD1–AD13 remain binding.** `/to-spec` and `/to-tickets` have completed. Technical Specification revision 3 (`.scratch/notifier/spec.md`) is implemented: tickets 01–18 are completed.
```

`.scratch/notifier/spec.md`, line 3:

```diff
-Status: ready-for-agent
+Status: completed (revision 3 implemented through tickets 01–18; the last completed 2026-11-29 after green CI run #30)
```

The spec never records a formal approval of revision 3, so the new status says "implemented", not "approved". `completed` is the status string all 18 tickets use. The Date line, the revision-scope notes and all reasoning stay as they are.

---

## 11. Validation

The validation tools live outside the repository, in the session scratchpad, and are never committed. §11.3 describes them precisely enough to rebuild.

### 11.1 Baseline, before commit 1

**Planning artifacts.** `.scratch/repo-organization/` is the one directory allowed to hold planning artifacts: this specification, and any tickets made from it later.
- Its contents stay untracked and uncommitted unless the maintainer explicitly asks otherwise.
- They are excluded from the implementation baseline, the inventory, the declaration fingerprints and the production hashes (§11.3). It holds no Go files, and the tools work only on tracked files (`git ls-files`) and the files the 15 commits touch.

Steps:
1. `git rev-parse HEAD` and `git rev-parse main` both print `e294a998ab563669526e7fdf7e7186cb5ab5a825`, and the current branch is `repo-organization`.
2. `git diff --quiet main --` succeeds: no tracked file differs from `main`.
3. `git diff --cached --quiet` succeeds: nothing is staged.
4. `git status --porcelain --untracked-files=all` prints exactly one line, `?? .scratch/repo-organization/spec.md`. Ignored files (the assignment PDF and `.DS_Store`, per `.gitignore`) are not reported and play no part.
5. Record the inventory (§11.3a), the fingerprints (§11.3b), the production hashes (§11.3c) and `go list` (§8).
6. Run the full check set (§11.2) on both toolchains. It must pass before any change.

### 11.2 After every commit (1–15)

On `GOTOOLCHAIN=go1.26.11` **and** `GOTOOLCHAIN=go1.27.4`:
1. `gofmt -l .` prints nothing.
2. `go vet ./...`
3. `go build ./...`
4. `go test -count=1 ./...`
5. `CGO_ENABLED=1 go test -count=1 -race ./...`
6. `go test -count=1 -shuffle=N ./...` for N in 1, 42 and 20261130.
7. `scripts/lang-checks.sh all`

Then the structural checks:
- **Inventory:** identical to the baseline (§11.3a).
- **Fingerprints:** an identical multiset (§11.3b).
- **Production:** byte-identical (§11.3c).
- **Untouched files:** `git diff --stat main` must list only the files this specification names, up to that commit.

### 11.3 Tools

- **(a) Inventory.** For each of the 7 packages, take `go test -list '.*'` and sort it. The union must equal the baseline: 171 names, each in the same package as before. These are the 172 declared `Test*`/`Benchmark*`/`Example*` functions minus `TestMain`, which `go test -list` excludes and the declaration fingerprints cover.
- **(b) Declaration fingerprints.**
  - Scope: every `_test.go` file from `git ls-files` (and, after a commit, the files in the tree). Parse each with `go/parser` and `ParseComments`.
  - **One entry per top-level declaration other than an import.**
    - Key: directory, package clause, kind (`func`/`method`/`type`/`var`/`const`), receiver type and name(s).
    - Value: SHA-256 of the exact source bytes, from the start of the doc comment (or the declaration, if it has none) to the end of the line on which the declaration ends. This includes trailing line comments such as `const I = time.Second // …`.
  - **One entry per free-floating top-level comment group.** The value is the SHA-256 of its bytes. There are 8 today: the file comments of `harness_test`, `tls_harness_test`, `h2raw_test`, `cmd/notify/harness_test`, `export_test`, `docs_test` and `registry_client_test`, plus the comment on `const I` in `loop_test` (on its line).
  - **The pass rule:** the after-multiset equals the baseline multiset, ignoring file names. Two kinds of addition are allowed: after commit 13, exactly the 2 new comment groups (§6, commit 13); and the new file's package clause and imports, which aren't declarations.
  - This proves that no test, helper, benchmark, example, assertion or `testing.Short()` skip was dropped, duplicated or edited.
- **(c) Production hashes.** SHA-256 of the 17 production files, `go.mod`, `scripts/lang-checks.sh`, `.github/workflows/ci.yml`, `GLOSSARY.md`, `docs/requirements.md`, `docs/adr/*`, `docs/agents/*`, `CLAUDE.md` and `.scratch/notifier/issues/*` must all equal the baseline. The same holds for `README.md`, `docs/architecture.md` and `.scratch/notifier/spec.md` until their own commit.

### 11.4 Final checks, after commit 15

1. The §11.2 set again, with `-shuffle=on` for 10 further seeds (the seeds are printed and recorded) on both toolchains.
2. The init-order inventory (§8) again: no `init()`, and the same package-level variables, unchanged.
3. `go list` matches §8.
4. Review the diff:
   - `git diff -M --stat main..repo-organization`;
   - `git diff -M --color-moved=dimmed-zebra main..repo-organization` (for commits 1–13, changed lines may only be moved blocks, import blocks, package clauses of new files and the 2 comments);
   - `git log --stat main..repo-organization` must show 15 commits.
5. Branch safety:
   - `git rev-parse main` prints `e294a998ab563669526e7fdf7e7186cb5ab5a825`;
   - `git status -sb` shows `repo-organization` with no upstream;
   - `git diff --quiet HEAD --` succeeds: no tracked file has an uncommitted change. HEAD is used here, not `main`, because the branch now holds the 15 commits;
   - `git diff --cached --quiet` succeeds: nothing is staged;
   - every line of `git status --porcelain --untracked-files=all` starts with `?? .scratch/repo-organization/`. Only untracked planning artifacts may remain, including any tickets created later; any other line fails the check;
   - no file under `.scratch/repo-organization/` was committed: `git log --name-only main..repo-organization -- .scratch/repo-organization/` prints nothing.
6. **Stop.** Report the results and wait for the maintainer's review. Nothing is pushed.

**Limit:** local validation covers macOS with both toolchains. The Ubuntu half of the CI matrix runs only when the maintainer pushes. The work is complete only after that CI run is green.

### 11.5 Stop conditions

Work stops, and is reported without any workaround, if:
- any check in §11.2 fails;
- a move would need an edit to a declaration (it then stays in place, per §3.3);
- an import would clash;
- the inventory or fingerprints differ;
- any file outside this specification changes.

A failing or flaky test is never fixed by editing it. Nothing is reset or discarded without the maintainer's instruction.

---

## 12. Done when

- [ ] The root has 10 production files and the 22 test files of §5.1. The repository has 46 test files and the same 17 production files, byte-identical.
- [ ] All 172 declared `Test*`/`Benchmark*`/`Example*` functions, including `TestMain`, are present. `go test -list` reports the same 171 names in the same packages; it excludes `TestMain`, which stays covered by its declaration fingerprint. The fingerprint multiset equals the baseline plus exactly the 2 comments of commit 13.
- [ ] Every declaration listed in §6 is in its target file. Every declaration listed as staying is still in its original file (under its renamed file name where commit 1 applies).
- [ ] Among test-file declarations, a harness file references only declarations in harness files of its own package, plus `export_test.go` in the root. References to production code and imported packages are unrestricted. That covers the library, the package's own production code, other module packages the file already imports, and the standard library.
- [ ] `go list` matches §8, with no ignored, invalid or cgo files.
- [ ] §11.2 passes after every commit on go1.26.11 and go1.27.4. §11.4 passes at the end.
- [ ] `README.md` differs from `main` only by the §10.1 section. `docs/architecture.md` and `.scratch/notifier/spec.md` differ only by the §10.2 lines. No other document differs.
- [ ] There are exactly 15 commits on `repo-organization`, in the §9 order, with the kinds separated.
- [ ] `main` is still at `e294a99`. Nothing was pushed or merged.
- [ ] After the maintainer pushes, CI is green on {Ubuntu, macOS} × {Go 1.26.x, Go 1.27.x}.
