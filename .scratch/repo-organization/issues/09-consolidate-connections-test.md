# 09: Consolidate `connections_test.go` (commit 8 of 15)

**What to build:** Merge `TestConnectionBound` (the socket bound C) into `connections_test.go` (renamed from `connclose_test.go` in ticket 02), then delete `connbound_test.go`.

**Blocked by:** 08 (Consolidate `noreplay_test.go`)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §3, §5.1, §6 (commits 3–10, row 8), §11.2

**Commit:** 8 of 15 (organization)

## Scope

| From | Declarations | → |
| --- | --- | --- |
| `connbound_test.go` | `TestConnectionBound` | `connections_test.go` (appended) |

The emptied `connbound_test.go` is deleted with `git rm`.

## Must not change

- Every other declaration and every other file.
- `var transports` and `var (pathHTTP1, pathTLSHTTP1, pathTLSHTTP2 …)` stay in `connections_test.go`, untouched. Their initialization is resolved by dependency, not by file order (§8).

## Acceptance criteria

- [ ] `TestConnectionBound` is in `connections_test.go`, and `connbound_test.go` no longer exists.
- [ ] `git diff --stat HEAD~1` lists only these 2 files.
- [ ] The root has 23 test files and the repository 46.
- [ ] The inventory, the fingerprint multiset and the protected hashes are identical to the baseline.
- [ ] In `git diff --color-moved HEAD~1`, the only changes are one moved block, import-block edits and the deleted file's package clause and imports.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Consolidate connection tests into connections_test.go (repo-organization 09)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
