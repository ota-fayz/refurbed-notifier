# 04: Consolidate `config_test.go` (commit 3 of 15)

**What to build:** Move `TestConfig_ExplicitNoopHandler` (LIB-H2) from `payload_test.go` into `config_test.go`, next to LIB-H1 and LIB-H3, byte-identical.

**Blocked by:** 03 (Root shared infrastructure into the harness files)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §3, §5.1, §6 (commits 3–10, row 3), §11.2

**Commit:** 3 of 15 (organization)

## Scope

| Declarations | From | → |
| --- | --- | --- |
| `TestConfig_ExplicitNoopHandler` | `payload_test.go` | `config_test.go` |

The test is appended after `config_test.go`'s existing declarations. Only the import blocks of the two files change.

## Must not change

Every other declaration and every other file. `payload_test.go` stays in place; ticket 05 merges the rest of it.

## Acceptance criteria

- [ ] `TestConfig_ExplicitNoopHandler` is in `config_test.go` and no longer in `payload_test.go`.
- [ ] `git diff --stat HEAD~1` lists only `config_test.go` and `payload_test.go`.
- [ ] The test-file counts are unchanged (root 31). The inventory, the fingerprint multiset and the protected hashes are identical to the baseline.
- [ ] In `git diff --color-moved HEAD~1`, the only changes are one moved block and import-block edits.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Move TestConfig_ExplicitNoopHandler into config_test.go (repo-organization 04)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
