# 12: `cmd/notify` general helpers into `harness_test.go` (commit 11 of 15)

**What to build:** Move the general subprocess-test helpers of `cmd/notify` into the existing `harness_test.go`, byte-identical. After this, the harness no longer depends on `diagnostics_test.go` (it calls `summaryIn`). No behaviour-focused test file is merged (Q6).

**Blocked by:** 11 (Move `TestParallelDelivery` into `admission_test.go`)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §3, §4 (Q6, A2, A3), §5.2, §6 (commit 11), §11.2

**Commit:** 11 of 15 (organization)

## Scope

The declarations are appended to `cmd/notify/harness_test.go` in this order:

| From | Declarations |
| --- | --- |
| `main_test.go` | the whole `const ( testInterval …; exitTimeout … )` group (A3), `sortedLines` |
| `diagnostics_test.go` | `exitStatus`, `counter`, `summaryIn`, `awaitReceived` |
| `exit_test.go` | `hangingReceiver`, `fileInput` |

The const group moves as one declaration, byte-identical, including both trailing line comments.

## Must not change

- **These stay where they are:**
  - `brokenStderr` (`diagnostics_test.go`);
  - every `child` method in `signals_test.go`: `signal`, `signalIfRunning`, `exited`, `awaitStderr`, `firstSignalHandled` (A2);
  - `withCredentials`, `assertNoCredentials`, `authHeaders`, `finished` (`credentials_test.go`);
  - `notifyUntilExit` (`main_test.go`);
  - `failureCounters` (`exit_test.go`);
  - every helper in `run_test.go` and `signals_test.go`.
- `TestMain`, `childMain` and the existing file comment of `harness_test.go`.
- `imports_test.go`, `credentials_test.go`, `run_test.go`, `signals_test.go`, the production files `main.go` and `run.go`, and every other file.

## Acceptance criteria

- [ ] All 8 declarations (the const group counts as one) are in `cmd/notify/harness_test.go`.
- [ ] In `cmd/notify/harness_test.go`: Among test-file declarations, a harness file references only declarations in harness files of its own package, plus `export_test.go` in the root. References to production code and imported packages are unrestricted. That covers the library, the package's own production code, other module packages the file already imports, and the standard library. This is checked with the dependency map.
- [ ] `git diff --stat HEAD~1` lists only `harness_test.go`, `main_test.go`, `diagnostics_test.go` and `exit_test.go` under `cmd/notify/`.
- [ ] `cmd/notify` still has 8 test files, and the repository 45.
- [ ] The inventory, the fingerprint multiset and the protected hashes are identical to the baseline. `TestImports_PublicAPIOnly` still parses the same 7 production files.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4. This includes the real-signal subprocess tests.
- [ ] The commit is made with the title `Move general cmd/notify test helpers into harness_test.go (repo-organization 12)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
