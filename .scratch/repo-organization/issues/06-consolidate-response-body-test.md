# 06: Consolidate `response_body_test.go` (commit 5 of 15)

**What to build:** Merge the response-body drain and retention tests into `response_body_test.go`, then delete `drain_test.go` and `retention_test.go`. After this, no test file name uses "drain" for the response body. That word belongs to the shutdown phase in `GLOSSARY.md`.

**Blocked by:** 05 (Consolidate `delivery_test.go`)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §3, §5.1, §6 (commits 3–10, row 5), §11.2

**Commit:** 5 of 15 (organization)

## Scope

The declarations are appended to `response_body_test.go` in this order:

| From | Declarations |
| --- | --- |
| `drain_test.go` | `type scriptedReader`, `type readStep`, `(*scriptedReader).Read`, `TestDrain_ErrorAtLimitCompletesDrain`, `TestDrain_ErrorBeforeLimitIsCat2`, `type countingReader`, `(*countingReader).Read`, `TestDrain_ReadsAtMostL` |
| `retention_test.go` | `TestRedirect_BodyClosedNoLeak`, `const canary`, `var canaryAsBytes`, `TestNoBodyRetention`, `TestAttempt_ClearsEntireDrainScratch` |

The emptied `drain_test.go` and `retention_test.go` are deleted with `git rm`.

## Must not change

- Every other declaration and every other file.
- `var canaryAsBytes` (a side-effect-free initializer, §8) moves byte-identically. Its initialization depends only on `const canary`, which moves with it.

## Acceptance criteria

- [ ] All 13 declarations are in `response_body_test.go`, and the 2 source files no longer exist.
- [ ] `git diff --stat HEAD~1` lists only these 3 files.
- [ ] The root has 26 test files and the repository 49. In `go list`, the root has 23 external test files.
- [ ] The inventory, the fingerprint multiset and the protected hashes are identical to the baseline.
- [ ] In `git diff --color-moved HEAD~1`, the only changes are moved blocks, import-block edits and the deleted files' package clauses and imports.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Consolidate response-body tests into response_body_test.go (repo-organization 06)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
