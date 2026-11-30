# 11: Move `TestParallelDelivery` into `admission_test.go` (commit 10 of 15)

**What to build:** Move `TestParallelDelivery` (LIB-N5) into `admission_test.go`, next to the other LIB-N concurrency tests, and delete the emptied `drain_parallel_test.go`. This completes the root structure of spec §5.1.

**Blocked by:** 10 (Move `TestClose_FullDrain` into `shutdown_test.go`)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §3, §5.1, §6 (commits 3–10, row 10), §8, §11.2

**Commit:** 10 of 15 (organization)

## Scope

| From | Declarations | → |
| --- | --- | --- |
| `drain_parallel_test.go` | `TestParallelDelivery` | `admission_test.go` (appended) |

The emptied `drain_parallel_test.go` is deleted with `git rm`. Its helper `slowReceiver` already moved in ticket 03.

## Must not change

Every other declaration and every other file.

## Acceptance criteria

- [ ] `TestParallelDelivery` is in `admission_test.go`, and `drain_parallel_test.go` no longer exists.
- [ ] `git diff --stat HEAD~1` lists only these 2 files.
- [ ] The root has 22 test files and the repository 45.
- [ ] The root's test files are exactly the 22 of spec §5.1: `export` `harness` `harness_tls` `harness_h2` `admission` `adversarial` `classification` `config` `connections` `delivery` `docs` `example` `handler` `noreplay` `panic` `proxy` `registry` `registry_shutdown` `registry_client` `response_body` `shutdown` `silence` (each with the `_test.go` suffix).
- [ ] In `go list`, the root has 10 production, 3 in-package and 19 external test files, and no ignored, invalid or cgo files.
- [ ] The inventory, the fingerprint multiset and the protected hashes are identical to the baseline.

## Done when

- [ ] The full §11.2 check set passes on go1.26.11 and go1.27.4.
- [ ] The commit is made with the title `Move TestParallelDelivery into admission_test.go (repo-organization 11)` and a message ending in `Claude-Session: https://claude.ai/code/session_01DJy5y59UABWJYEPdVMoy4Q`.
- [ ] Nothing is pushed. `main` is still at `e294a99`.
