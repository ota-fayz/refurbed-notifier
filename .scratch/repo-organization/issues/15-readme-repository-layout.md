# 15: README Repository layout section (commit 14 of 15)

**What to build:** Append the approved "Repository layout" section to the end of `README.md`, exactly as spec §10.1 gives it, including the maintainer's wording for the `harness*_test.go` row. This commit is separate from all code organization (safety requirement 4).

**Blocked by:** 14 (Orientation comments in two harness files)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §4 (Q7), §7 (docs tests), §10.1, §11.2

**Commit:** 14 of 15 (docs)

## Scope

- Append one blank line, then the `## Repository layout` heading and its table, byte for byte as in spec §10.1, after the current last line of `README.md`.
- The `harness*_test.go` row reads: "Shared test infrastructure, in each package that has it. These files contain no ordinary test functions; `cmd/notify/harness_test.go` also defines `TestMain`."

## Must not change

- Any existing line of `README.md`, including its introduction.
- Every other file. No Go file and no other document changes.

## Acceptance criteria

- [ ] `git diff HEAD~1` shows only added lines at the end of `README.md`, with 0 deletions, and no other file.
- [ ] The added text equals spec §10.1 byte for byte (the content of the fenced block).
- [ ] The docs tests stay meaningful (spec §7):
  - no paragraph of the new section contains any of "no ordering is guaranteed", "dispatch", "arrival", "completion", "SIGKILL", "outcome reports" or "graceful shutdown" (checked case-insensitively, as `docs_test.go` reads the text);
  - `TestDocs_NoOrderingContract` and `TestDocs_SIGKILLLimitation` pass.
- [ ] The inventory, the fingerprint multiset (baseline plus the 2 comments from ticket 14) and the protected hashes (except `README.md`) are unchanged.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Add a Repository layout section to the README (repo-organization 15)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
