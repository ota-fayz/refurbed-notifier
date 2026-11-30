# 02: Pure renames (commit 1 of 15)

**What to build:** Give six test files their target names with `git mv`, changing no content, so git records 100 % renames and keeps their history.

**Blocked by:** 01 (Baseline and validation tooling)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §5, §6 (commit 1), §9, §11.2

**Commit:** 1 of 15 (organization)

## Scope

| `git mv` from | to |
| --- | --- |
| `tls_harness_test.go` | `harness_tls_test.go` |
| `h2raw_test.go` | `harness_h2_test.go` |
| `body_test.go` | `response_body_test.go` |
| `handler_bounds_test.go` | `handler_test.go` |
| `connclose_test.go` | `connections_test.go` |
| `cmd/notify/internal/report/failures_test.go` | `cmd/notify/internal/report/harness_test.go` |

## Must not change

- The content of any file. This includes the renamed files.
- Any other file name.

## Acceptance criteria

- [ ] `git diff -M --name-status HEAD~1 HEAD` shows exactly these 6 lines, each `R100`, and nothing else.
- [ ] The test-file counts are unchanged: root 31 and repository 54. `go list` matches the baseline except for the file names.
- [ ] The inventory is identical to the baseline.
- [ ] The fingerprint multiset is identical to the baseline.
- [ ] The protected hashes are identical to the baseline.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4 after the commit.
- [ ] The commit is made on `repo-organization`, with the title `Rename six test files to their organized names (repo-organization 02)` and a message ending in the line `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
