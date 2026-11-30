# 16: Status-line corrections (commit 15 of 15)

**What to build:** Replace the three stale status lines with the exact text in spec §10.2: lines 3 and 1166 of `docs/architecture.md` and line 3 of `.scratch/notifier/spec.md`. Factual status only (Q8).

**Blocked by:** 15 (README Repository layout section)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §4 (Q8), §10.2, §11.2

**Commit:** 15 of 15 (docs)

## Scope

| File | Line | Change |
| --- | --- | --- |
| `docs/architecture.md` | 3 | the `Status:` line, replaced by the §10.2 text |
| `docs/architecture.md` | 1166 | the closing "Architecture Design is complete…" line, replaced by the §10.2 text |
| `.scratch/notifier/spec.md` | 3 | `Status: ready-for-agent` → the §10.2 text |

Before editing, confirm that each old line matches spec §10.2 exactly. If one doesn't, stop and report (§11.5).

## Must not change

- Any other line of these two files. That includes the Date line, the revision-scope notes, the decisions, the requirements, the acceptance criteria and the historical reasoning.
- `docs/requirements.md`, `docs/adr/`, `GLOSSARY.md`, `.scratch/notifier/issues/` and every other file.

## Acceptance criteria

- [ ] `git diff --numstat HEAD~1` shows exactly `2	2	docs/architecture.md` and `1	1	.scratch/notifier/spec.md`, and nothing else.
- [ ] The new lines equal spec §10.2 byte for byte.
- [ ] The inventory, the fingerprint multiset and the protected hashes (except these two files and `README.md`) are unchanged.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Correct stale status lines in the architecture and spec (repo-organization 16)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
