# 07: Consolidate `handler_test.go` (commit 6 of 15)

**What to build:** Merge the ErrorHandler tests from `failures_test.go` into `handler_test.go` (renamed from `handler_bounds_test.go` in ticket 02), then delete `failures_test.go`.

**Blocked by:** 06 (Consolidate `response_body_test.go`)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §3, §5.1, §6 (commits 3–10, row 6), §11.2

**Commit:** 6 of 15 (organization)

## Scope

| From | Declarations | → |
| --- | --- | --- |
| `failures_test.go` | `TestDeliveryError_OncePerFailure`, `TestNil_FailureLenZero`, `TestDuplicatePayloads` | `handler_test.go` (appended) |

The emptied `failures_test.go` is deleted with `git rm`.

## Must not change

- Every other declaration and every other file.
- `TestOneAttemptPerAdmission`, `assertOnePostEach` and `TestHTTP1_ReusedConnPreWriteFailureIsCat2` stay in `handler_test.go` until ticket 08.

## Acceptance criteria

- [ ] The 3 tests are in `handler_test.go`, and `failures_test.go` no longer exists.
- [ ] `git diff --stat HEAD~1` lists only these 2 files.
- [ ] The root has 25 test files and the repository 48.
- [ ] The inventory, the fingerprint multiset and the protected hashes are identical to the baseline.
- [ ] In `git diff --color-moved HEAD~1`, the only changes are moved blocks, import-block edits and the deleted file's package clause and imports.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Consolidate ErrorHandler tests into handler_test.go (repo-organization 07)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
