# 14: Orientation comments in two harness files (commit 13 of 15)

**What to build:** Add a one-line file comment to the two harness files that have none. The other four harness files already have one, which stays unchanged (A4).

**Blocked by:** 13 (New `internal/app/harness_test.go`)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §4.1 (A4), §6 (commit 13), §11.2, §11.3b

**Commit:** 13 of 15 (comments)

## Scope

Each comment goes on its own line after the package clause, with one blank line before it and the existing blank line before the import block after it. It attaches to no declaration and is not a package doc comment.

| File | Exact line |
| --- | --- |
| `cmd/notify/internal/app/harness_test.go` | `// Shared test infrastructure: the scripted fake Notifier and common assertions. No tests.` |
| `cmd/notify/internal/report/harness_test.go` | `// Shared test infrastructure: real notifier.Failure values from a real client. No tests.` |

## Must not change

- Any declaration, import or other line of these two files.
- The file comments of `harness_test.go`, `harness_tls_test.go`, `harness_h2_test.go` and `cmd/notify/harness_test.go`.
- Every other file.

## Acceptance criteria

- [ ] `git diff --numstat HEAD~1` shows exactly `2	0` for each of the 2 files (the blank line and the comment), and nothing else.
- [ ] The fingerprint multiset equals the baseline plus exactly these 2 free-floating comment groups, with the exact text above. No declaration's fingerprint changes.
- [ ] The inventory and the protected hashes are identical to the baseline. `go list` matches spec §8.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Add orientation comments to two harness files (repo-organization 14)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
