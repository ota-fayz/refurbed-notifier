# 13: New `internal/app/harness_test.go` (commit 12 of 15)

**What to build:** Create `cmd/notify/internal/app/harness_test.go` and move the app package's shared fake-dependency infrastructure into it, byte-identical: the scripted fake Notifier family, `noDiagnostics`, `lines` and `assertCalls`. The tick-loop runner stays in `loop_test.go` with the tick tests (Q3, Q6).

**Blocked by:** 12 (`cmd/notify` general helpers into `harness_test.go`)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §3, §4 (Q3, Q6), §5.2, §6 (commit 12), §11.2

**Commit:** 12 of 15 (organization)

## Scope

The new file holds `package app`, an import block, and these declarations from `loop_test.go`, in their original relative order:
1. `type call`, `(call).String`, `type step`, `type script`, `perMessage`, `const maxCalls`;
2. `type fakeNotifier`, `newFakeNotifier`, and the methods `(*fakeNotifier).Notify`, `.Close`, `.CloseEnd`, `.Closes`, `.Calls`, `.MaxActive`;
3. `perTick`, `type noDiagnostics`, `(noDiagnostics).Offer`, `(noDiagnostics).DeliveryCounts`;
4. `lines`, `assertCalls`.

The new file gets no comment yet; ticket 14 adds it.

## Must not change

- **These stay in `loop_test.go`:**
  - `type loopRun` and its methods `write`, `eof`, `sleepUntil`, `assertClosedOnceAt`, `returned`;
  - `startLoop`, and `const I` with its trailing comment;
  - `fracI`;
  - `TestLoop_FirstTickAtStartPlusI`, `TestLoop_SubmitsOnlyAtTicks`, `TestExitCode`.
- `reported`, `runReported` and `assertStderrLines` stay in `input_test.go`.
- `app.go` and every other test file of the package.

## Acceptance criteria

- [ ] `harness_test.go` exists in `internal/app`, holds exactly the declarations listed above, and has no test function.
- [ ] In `internal/app/harness_test.go`: Among test-file declarations, a harness file references only declarations in harness files of its own package, plus `export_test.go` in the root. References to production code and imported packages are unrestricted. That covers the library, the package's own production code, other module packages the file already imports, and the standard library. This is checked with the dependency map.
- [ ] `git diff --stat HEAD~1` lists only `internal/app/harness_test.go` (added) and `internal/app/loop_test.go`.
- [ ] `internal/app` has 8 test files, and the repository 46. In `go list`, `app` has 1 production and 8 in-package test files.
- [ ] The inventory, the fingerprint multiset and the protected hashes are identical to the baseline. `TestImports_PublicAPIOnly` still parses only `app.go` in this directory.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Move the app fake Notifier into a new harness_test.go (repo-organization 13)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
