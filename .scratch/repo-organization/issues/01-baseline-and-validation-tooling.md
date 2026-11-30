# 01: Baseline and validation tooling

**What to build:** Capture the implementation baseline and build the read-only validation tools that every later ticket relies on: the inventory, the declaration fingerprints, the production and protected-file hashes, the `go list` snapshot, the initialization inventory and a dependency map. Prove that the tools detect the failures they exist to catch. Then run the full check set on both toolchains. Nothing in the repository changes, and nothing is committed.

**Blocked by:** None (can start immediately). See the open point under Scope, step 1.

**Status:** needs-triage

**Spec:** `.scratch/repo-organization/spec.md` §2, §8, §11.1, §11.2, §11.3, §11.5

**Commit:** none

## Scope

1. **Git baseline (spec §11.1, steps 1–4):**
   - `git rev-parse HEAD` and `git rev-parse main` both print `e294a998ab563669526e7fdf7e7186cb5ab5a825`, and the branch is `repo-organization` with no upstream.
   - `git diff --quiet main --` succeeds, and `git diff --cached --quiet` succeeds.
   - `git status --porcelain --untracked-files=all`: see the open point below.

   > **Open point for the maintainer.** Spec §11.1 step 4 expects exactly one line, `?? .scratch/repo-organization/spec.md`. It was written before these tickets existed, so the output now also lists the 17 files `?? .scratch/repo-organization/issues/NN-*.md`. Proposed reading: the output holds exactly the spec plus these 17 ticket files, and nothing else. This ticket does not start until the maintainer confirms that reading.

2. **Tools, built in the implementing session's scratchpad and never in the repository:**
   - **inventory:** `go test -list '.*'` for each of the 7 packages, sorted, with the package recorded (§11.3a);
   - **fingerprints:** exactly as in §11.3b. That means one entry per non-import top-level declaration and one per free-floating top-level comment group. Each entry hashes the exact bytes from the start of the doc comment to the end of the declaration's last line;
   - **protected hashes:** §11.3c, covering the 17 production files, `go.mod`, `scripts/lang-checks.sh`, `.github/workflows/ci.yml`, `GLOSSARY.md`, `docs/requirements.md`, `docs/adr/*`, `docs/agents/*`, `CLAUDE.md` and `.scratch/notifier/issues/*`, plus `README.md`, `docs/architecture.md` and `.scratch/notifier/spec.md`, which are tracked separately because tickets 15 and 16 change them;
   - **`go list` snapshot:** for each package, `GoFiles`, `TestGoFiles`, `XTestGoFiles`, `IgnoredGoFiles`, `InvalidGoFiles` and `CgoFiles` (§8);
   - **init inventory:** every `func init` (expected: none) and every package-level `var` in test files, with its fingerprint (§8);
   - **dependency map:** for a test-file declaration, the package-level identifiers it references and the file declaring each one. It is used to check that the harness files depend only on harness files, `export_test.go` and the standard library;
   - **check runner:** the §11.2 command set on `GOTOOLCHAIN=go1.26.11` and `GOTOOLCHAIN=go1.27.4`, followed by the structural comparisons against the baseline.

3. **Baseline source of truth.** The baseline is always computed from `git archive e294a99`, unpacked into the scratchpad. It never comes from the working tree, so it can be rebuilt at any time without touching the repository. `.scratch/repo-organization/` is excluded from every tool (§11.1).

4. **Tool self-tests, run only on a scratchpad copy and never on the working tree.** The tools must report each of these:
   - one byte changed inside a test function body (fingerprint mismatch);
   - one byte changed inside a doc comment (fingerprint mismatch);
   - a deleted helper declaration (fingerprint missing);
   - a duplicated declaration (multiset mismatch);
   - a deleted test function (fingerprint and inventory mismatch);
   - a changed production file (protected-hash mismatch);
   - a declaration moved byte-identically to another file of the same package, which must show **no** mismatch.

5. **Baseline values to record and confirm:**
   - 172 declared `Test*`/`Benchmark*`/`Example*` functions, including `TestMain`, and 171 inventory names from `go test -list` across 7 packages (it excludes `TestMain`, which stays covered by its declaration fingerprint);
   - 17 production files;
   - 54 test files;
   - the `go list` counts: root 10/3/28, `cmd/notify` 2/8/0, `app` 1/7/0, `cli` 1/1/0, `input` 1/3/0, `report` 1/3/0, `schedule` 1/1/0, with no ignored, invalid or cgo files;
   - no `init()` functions;
   - exactly 8 free-floating comment groups (§11.3b).

6. **Full check set (§11.2) on the unchanged branch, on both toolchains.** It must pass.

## Must not change

Anything in the repository. The only files this ticket may write are in the scratchpad, plus a `## Comments` entry appended to this ticket.

## Acceptance criteria

- [ ] The git baseline holds (step 1, using the reading the maintainer confirms).
- [ ] Every tool exists, and each self-test in step 4 gives the expected result.
- [ ] The baseline values match step 5 exactly.
- [ ] The full check set passes on go1.26.11 and go1.27.4.
- [ ] The repository is unchanged: `git diff --quiet main --` and `git diff --cached --quiet` still succeed.

## Done when

- [ ] The baseline records and tool locations are noted under `## Comments` here, together with the self-test results and the check-set output summary for both toolchains.
- [ ] Any failure stops the work (§11.5) and is reported. Nothing is worked around.

## Comments

**2026-11-30: baseline captured and tools verified; repository unchanged. One discrepancy is open (inventory count), and ticket 02 does not start until the maintainer rules on it.**

- **Git baseline:**
  - HEAD and `main` are both `e294a998ab563669526e7fdf7e7186cb5ab5a825`, and the branch is `repo-organization` with no upstream.
  - `git diff --quiet main --` and `git diff --cached --quiet` succeed.
  - The untracked files are exactly the spec plus these 17 tickets (the maintainer's approved reading of §11.1 step 4).
- **Tools,** in the session scratchpad under `ro/tools/`:
  - `fpbin` (fingerprints and init/var inventory);
  - `hdepsbin` (type-checked harness dependency map);
  - `mvdeclbin` (byte-exact declaration mover that also rebuilds import blocks);
  - `snap.sh` (inventory, fingerprints, `go list`, protected hashes, file sets);
  - `compare.sh`;
  - `check.sh` (§11.2 on a given toolchain).
- **The baseline comes from `git archive e294a99`** into the scratchpad, and the working tree snapshot is identical to it.
- **Self-tests,** on scratchpad copies:
  - a body byte, a doc-comment byte, a deleted helper, a duplicated declaration and a deleted test were each detected (fingerprints; the deleted test also in the inventory, root 97 → 96);
  - a production change was detected by the protected hashes;
  - a byte-identical move with `mvdeclbin` showed no mismatch, passed vet, and left the inventory unchanged.
- **Baseline values:**
  - 17 production files and 54 test files;
  - `go list` root 10/3/28, `cmd/notify` 2/8/0, `app` 1/7/0, `cli` 1/1/0, `input` 1/3/0, `report` 1/3/0, `schedule` 1/1/0, with no ignored, invalid or cgo files;
  - no `init()`; 13 package-level test vars; 8 free-floating comment groups; 534 fingerprint entries.
- **Discrepancy:** the inventory (`go test -list`) has **171** names, not 172. The source declares 172 `func Test*/Benchmark*/Example*` functions. The extra one is `TestMain` (`cmd/notify/harness_test.go`), which `go test -list` does not report because it is not a test. Step 5's "172 inventory names" therefore cannot match as written.
- **The full §11.2 check set passed** on go1.26.11 and go1.27.4 (gofmt, vet, build, test, race, shuffle 1/42/20261130, lang-checks all).
