# 17: Final validation and handoff

**What to build:** Run the final checks of spec §11.4 over the whole branch, verify branch safety, write a review report, and stop for the maintainer. Nothing is committed, pushed or merged.

**Blocked by:** 16 (Status-line corrections)

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §8, §11.4, §11.5, §12

**Commit:** none

## Scope

1. **The full §11.2 check set**, plus `go test -count=1 -shuffle=on ./...` for 10 further seeds on go1.26.11 and go1.27.4. Each seed is printed and recorded.
2. **The init-order inventory again:** no `init()`, and the same package-level variables with unchanged fingerprints.
3. **`go list` matches spec §8**, and there are no ignored, invalid or cgo files.
4. **Final structure against spec §5:**
   - the root has 10 production and 22 test files;
   - the repository has 17 production and 46 test files;
   - the inventory has 171 names from `go test -list`, each in its original package; with `TestMain`, which `go test -list` excludes and its declaration fingerprint covers, there are 172 declared `Test*`/`Benchmark*`/`Example*` functions;
   - the fingerprint multiset equals the baseline plus exactly the 2 comments from ticket 14;
   - the production files are byte-identical.
5. **Declaration placement:** every declaration listed in spec §6 is in its target file, and every declaration listed as staying is in its original file (under its renamed name where ticket 02 applies). For every harness file: Among test-file declarations, a harness file references only declarations in harness files of its own package, plus `export_test.go` in the root. References to production code and imported packages are unrestricted. That covers the library, the package's own production code, other module packages the file already imports, and the standard library.
6. **Diff review:**
   - `git diff -M --stat main..repo-organization`;
   - `git diff -M --color-moved=dimmed-zebra main..repo-organization`. For tickets 02–14, changed lines may only be moved blocks, import blocks, the package clause and imports of the new file, and the 2 comments;
   - `git log --stat main..repo-organization` shows exactly 15 commits, in the spec §9 order, each with its kind kept separate.
7. **Branch safety (spec §11.4, item 5):**
   - `git rev-parse main` prints `e294a998ab563669526e7fdf7e7186cb5ab5a825`;
   - `git status -sb` shows `repo-organization` with no upstream;
   - `git diff --quiet HEAD --` succeeds, and `git diff --cached --quiet` succeeds;
   - every line of `git status --porcelain --untracked-files=all` starts with `?? .scratch/repo-organization/`;
   - `git log --name-only main..repo-organization -- .scratch/repo-organization/` prints nothing.
8. **Review report**, appended under `## Comments` here:
   - the results of steps 1–7;
   - the commit list;
   - the file-count tables;
   - any deviation, of which there must be none, otherwise the work stops under §11.5.

## Must not change

Anything tracked. This ticket only reads and reports, apart from its own `## Comments` entry.

## Acceptance criteria

- [ ] Steps 1–7 all pass. Every item in the spec §12 checklist except the last (CI after the push) is satisfied.
- [ ] The review report is written.

## Done when

- [ ] Work **stops** for the maintainer's review of the complete diff. Nothing is pushed or merged, and `main` is unchanged.
- [ ] Noted for the maintainer: local validation covers macOS with both toolchains. The Ubuntu half of the CI matrix runs only after the maintainer pushes. The last spec §12 item (green CI on {Ubuntu, macOS} × {1.26.x, 1.27.x}) stays open until then.

## Comments

**2026-11-30: final validation complete. All steps pass. Work stops here for the maintainer's review; nothing has been pushed or merged.**

1. **Check set and shuffles.**
   - §11.2 passed on go1.26.11 and go1.27.4: gofmt, vet, build, test, race, shuffle 1/42/20261130 and lang-checks, with 35 `ok` lines each.
   - 10 `-shuffle=on -v` runs per toolchain passed, all 7 packages each time. The 70 seeds per toolchain are recorded in the session scratchpad (`ro/logs/t17-shuffle-go1.26.11.log` and `ro/logs/t17-shuffle-go1.27.4.log`).
   - An earlier set of 10 go1.26.11 runs (made before an interruption) also passed, but its seeds were not printed because `-v` was missing. It is not counted.
2. **Init inventory:** identical to the baseline, with no `init()` and the same 13 package-level variables, byte-identical.
3. **`go list`:**
   - root 10/3/19, `cmd/notify` 2/8/0, `app` 1/8/0, `cli` 1/1/0, `input` 1/3/0, `report` 1/3/0, `schedule` 1/1/0;
   - no ignored, invalid or cgo files.
4. **Structure:**
   - the root has 10 production and 22 test files, exactly the §5.1 list;
   - the repository has 17 production files (byte-identical to `main`) and 46 test files;
   - the inventory has 171 names, identical to the baseline; there are 172 declared `Test*`/`Benchmark*`/`Example*` functions, including `TestMain`;
   - the fingerprints are the 534 baseline entries plus exactly the 2 approved comments, 536 in total.
5. **Placement:** every §6 target and every "stay" declaration was checked, and all are where they should be. The type-checked harness rule holds in all four harness locations.
6. **Diff review:**
   - 30 files changed;
   - in the skeleton diff, changes outside declarations are limited to import lines and the 2 comments;
   - `--color-moved` marks 2634 lines as moved. The only unmarked changed lines are package clauses and imports of deleted or added files, import edits, the 2 comments, and closing-brace lines in equal removed/added pairs;
   - the 15 commits are in §9 order. Commits 1–13 touch only `_test.go` files, 13 is comments only (2/0 and 2/0), 14 touches only `README.md`, and 15 only `docs/architecture.md` and `.scratch/notifier/spec.md`.
7. **Branch safety:**
   - `main` is still `e294a998ab563669526e7fdf7e7186cb5ab5a825`;
   - `repo-organization` has no upstream;
   - nothing tracked is uncommitted, and nothing is staged;
   - only `.scratch/repo-organization/` is untracked;
   - no planning file was committed.
8. **Code review** (`/code-review high`, the branch against `main`): no correctness findings. There is one nit. The new `Status: completed …` line in `.scratch/notifier/spec.md` is not one of the five triage labels in `CLAUDE.md`. That text is the one approved in spec §10.2, and all 18 existing tickets already use `completed`, so no change was made; it is left for the maintainer to decide.

**Still open:** spec §12's last item, a green CI run on {Ubuntu, macOS} × {Go 1.26.x, 1.27.x}, which happens only after the maintainer pushes.
