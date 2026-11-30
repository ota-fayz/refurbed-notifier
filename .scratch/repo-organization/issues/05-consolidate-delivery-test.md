# 05: Consolidate `delivery_test.go` (commit 4 of 15)

**What to build:** Merge into `delivery_test.go` everything that verifies what the receiver gets: the rest of `payload_test.go`, plus `emptybody_test.go` and `https_test.go`. Then delete the three emptied files.

**Blocked by:** 04 (Consolidate `config_test.go`)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §3, §5.1, §6 (commits 3–10, row 4), §11.2

**Commit:** 4 of 15 (organization)

## Scope

The declarations are appended to `delivery_test.go` in this order, one source file at a time, each file's declarations kept in their original order:

| From | Declarations |
| --- | --- |
| `payload_test.go` | `TestDelivery_RawBody`, `TestSnapshot_CallerMutation`, `TestContentType` |
| `emptybody_test.go` | `type rawRequest`, `serveRawHTTP1`, `TestNil_EmptyBody`, `TestNewAttemptRequest_OneShotBody` |
| `https_test.go` | `TestBasicAuthFromUserinfo_HTTPS` |

After this, `payload_test.go`, `emptybody_test.go` and `https_test.go` hold no declarations and are deleted with `git rm`. The import block of `delivery_test.go` becomes the union of what its declarations need.

## Must not change

Every other declaration and every other file.

## Acceptance criteria

- [ ] All 8 declarations are in `delivery_test.go`, and the 3 source files no longer exist.
- [ ] `git diff --stat HEAD~1` lists only these 4 files.
- [ ] The root has 28 test files and the repository 51. In `go list`, the root has 3 in-package and 25 external test files.
- [ ] The inventory, the fingerprint multiset and the protected hashes are identical to the baseline.
- [ ] In `git diff --color-moved HEAD~1`, the only changes are moved blocks, import-block edits and the deleted files' package clauses and imports.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Consolidate delivery tests into delivery_test.go (repo-organization 05)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
