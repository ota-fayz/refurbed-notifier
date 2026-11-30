# 03: Root shared infrastructure into the harness files (commit 2 of 15)

**What to build:** Move the root package's general test infrastructure into `harness_test.go`, `harness_tls_test.go` and `harness_h2_test.go`, byte-identical, so that the harness files depend only on one another. Area-specific helpers stay where they are (refined Q3, A1).

**Blocked by:** 02 (Pure renames)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §3, §4 (Q3, A1), §6 (commit 2), §11.2

**Commit:** 2 of 15 (organization)

## Scope

Every move is byte-identical (§3.3). Each declaration moves with its doc comment, and methods move with their type. Moved declarations are appended after the target's existing declarations, with each source file's declarations kept together in their original order (§3.5).

| Declarations | From | → |
| --- | --- | --- |
| `type holdingReceiver`, `newHoldingReceiver`, `(*holdingReceiver).release`, `(*holdingReceiver).releaseAll`, `newHeldEnv`, `fillInFlight` | `admission_test.go` | `harness_test.go` |
| `slowReceiver` | `drain_parallel_test.go` | `harness_test.go` |
| `type blockingHandler`, `newBlockingHandler`, `(*blockingHandler).handle`, `(*blockingHandler).releaseAll`, `(*blockingHandler).stats` | `handler_test.go` | `harness_test.go` |
| `bubbleGoroutines`, `var clientFrames`, `assertNoClientGoroutines` | `connections_test.go` | `harness_test.go` |
| `http1OnlyTLS` | `connections_test.go` | `harness_tls_test.go` |
| `const h2Timeout`, `newEnvH2Raw` | `noreplay_test.go` | `harness_h2_test.go` |

Move each declaration by cutting its exact byte range, never by retyping it. Imports in the eight touched files are adjusted by hand as needed. `goimports` is not used, because it could choose a different package. Then run `gofmt`.

## Must not change

- **These stay where they are** (§6 commit 2, A1):
  - `closeAsync`, `wantInterrupted`, `failuresBy`, `settleReceiver`, `raceNotifyAgainstClose` (`shutdown_test.go`);
  - `sendOne`, `sendOneOn`, `headers`, `endless`, `wantByStatus`, `wantCategory2`, `bodyResult`, `drainLimit`, `attemptTimeout` (`response_body_test.go`);
  - `validConfig`, `countingDial` (`config_test.go`);
  - `reexecTest`, `withoutProxyVars` (`proxy_test.go`).
- The existing file comments of the harness files.
- Every other declaration, and every file not named in the table above.

## Acceptance criteria

- [ ] Every declaration in the table is in its target file, and nothing in the "stay" list moved.
- [ ] In `harness_test.go`, `harness_tls_test.go` and `harness_h2_test.go`: Among test-file declarations, a harness file references only declarations in harness files of its own package, plus `export_test.go` in the root. References to production code and imported packages are unrestricted. That covers the library, the package's own production code, other module packages the file already imports, and the standard library. This is checked with the dependency map.
- [ ] `git diff --stat HEAD~1` lists only the 8 files named in the table.
- [ ] The test-file counts are unchanged (root 31). The inventory is identical, the fingerprint multiset is identical, and the protected hashes are identical.
- [ ] In `git diff --color-moved=dimmed-zebra HEAD~1`, the only changes are moved blocks and import-block edits.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Move shared root test infrastructure into the harness files (repo-organization 03)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
- [ ] If any declaration would need an edit to move, it stays in place, and the work stops and is reported (§11.5).
