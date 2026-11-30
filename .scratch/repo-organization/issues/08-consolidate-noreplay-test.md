# 08: Consolidate `noreplay_test.go` by guarantee (commit 7 of 15)

**What to build:** Gather in `noreplay_test.go` every test of the guarantee "at most one attempt per admission" (D3, LIB-F6e), over both HTTP/1 and HTTP/2 (Q5). The tests come from `h2limits_test.go` and `handler_test.go`. `h2limits_test.go` is then deleted.

**Blocked by:** 07 (Consolidate `handler_test.go`)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §3, §4 (Q5), §5.1, §6 (commits 3–10, row 7), §11.2

**Commit:** 7 of 15 (organization)

## Scope

The declarations are appended to `noreplay_test.go` in this order:

| From | Declarations |
| --- | --- |
| `h2limits_test.go` | `processedCounts`, `TestHTTP2StreamLimit_UnconfirmedNeverDuplicated` |
| `handler_test.go` | `TestOneAttemptPerAdmission`, `assertOnePostEach`, `TestHTTP1_ReusedConnPreWriteFailureIsCat2` |

`assertOnePostEach` is used only by `TestOneAttemptPerAdmission`, so it moves with that test (§4.1). The emptied `h2limits_test.go` is deleted with `git rm`.

## Must not change

Every other declaration and every other file. In particular, `TestErrorStageSeparation`, `TestHandlerConcurrencyBound` and `TestNoGoroutinePerFailure` stay in `handler_test.go`.

## Acceptance criteria

- [ ] All 5 declarations are in `noreplay_test.go`. `h2limits_test.go` no longer exists, and `handler_test.go` no longer holds the 3 moved declarations.
- [ ] `git diff --stat HEAD~1` lists only `noreplay_test.go`, `h2limits_test.go` and `handler_test.go`.
- [ ] The root has 24 test files and the repository 47.
- [ ] The inventory, the fingerprint multiset and the protected hashes are identical to the baseline.
- [ ] In `git diff --color-moved HEAD~1`, the only changes are moved blocks, import-block edits and the deleted file's package clause and imports.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Group the no-replay tests in noreplay_test.go (repo-organization 08)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
