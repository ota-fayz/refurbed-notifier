# 10: Move `TestClose_FullDrain` into `shutdown_test.go` (commit 9 of 15)

**What to build:** Move `TestClose_FullDrain` (LIB-L2, the shutdown drain) from `drain_parallel_test.go` into `shutdown_test.go`, byte-identical.

**Blocked by:** 09 (Consolidate `connections_test.go`)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §3, §5.1, §6 (commits 3–10, row 9), §11.2

**Commit:** 9 of 15 (organization)

## Scope

| From | Declarations | → |
| --- | --- | --- |
| `drain_parallel_test.go` | `TestClose_FullDrain` | `shutdown_test.go` (appended) |

`drain_parallel_test.go` stays for now. It still holds `TestParallelDelivery`, which ticket 11 moves.

## Must not change

Every other declaration and every other file.

## Acceptance criteria

- [ ] `TestClose_FullDrain` is in `shutdown_test.go` and no longer in `drain_parallel_test.go`.
- [ ] `git diff --stat HEAD~1` lists only these 2 files.
- [ ] The root still has 23 test files and the repository 46.
- [ ] The inventory, the fingerprint multiset and the protected hashes are identical to the baseline.
- [ ] In `git diff --color-moved HEAD~1`, the only changes are one moved block and import-block edits.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Move TestClose_FullDrain into shutdown_test.go (repo-organization 10)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
