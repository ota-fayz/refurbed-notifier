# 01: Module scaffolding and CI

**What to build:** A buildable Go module (`go 1.26`, standard library only) with the module path the spec names, an empty library package and an empty `cmd/notify` main package, a `.gitignore`, and a CI workflow on {ubuntu-latest, macos-latest} x {1.26.x, 1.27.x}. Each job runs gofmt, vet, build, test, race, and the three LANG checks. CI is green on the empty packages.

**Blocked by:** None (can start immediately)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.1, §5.8, §5.9

## Acceptance criteria

- [x] **LANG-1**: **Standard-library-only runtime** (D27): `go list -deps` lists only standard-library and module packages. *Verified by:* CI `go list -deps` check
- [x] **LANG-2**: **Test-only dependencies stay test-only** (D27). *Verified by:* CI `go.mod` check
- [x] **LANG-3**: **Supported toolchains** (D27): `go 1.26` directive; CI on the latest 1.26 and 1.27 patches. *Verified by:* CI

## Done when

- [x] CI runs all eight steps of spec §5.8 in order and passes on all four cells.
- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-27, implementation.** Module `github.com/ota-fayz/refurbed-notifier` (`go 1.26`, no requires), placeholder `notifier` and `cmd/notify` packages, `.gitignore`, `.github/workflows/ci.yml` (spec §5.8 steps 1-8 on {ubuntu-latest, macos-latest} x {1.26.x, 1.27.x}), and `scripts/lang-checks.sh` (`lang1`, `lang2`, `lang3`, `all`).

- Verified locally on macOS with Go 1.26.11 and Go 1.27.4: gofmt, vet, build, test, race and LANG-1/2/3 all pass.
- `scripts/lang-checks.sh` was exercised against broken module copies. Each of these fails with the offending item named: wrong go directive; a production import of a third-party module; a direct or `// indirect` require with no justification; a justification without an AC ID; a justification naming only a longer path. A justified test-only dependency passes, and its own transitive requirements are not demanded. A `go.work` file doesn't change the LANG-3 result.
- Not yet verified: the GitHub Actions run itself (not pushed), including the Ubuntu cells, where `awk` is mawk. LANG-1, LANG-2, LANG-3 and the CI item stay unticked until a green CI run on all four cells.

**2026-11-27, CI verification.** GitHub Actions run #1 for commit `2bb64b5` succeeded on all four matrix jobs: Ubuntu / Go 1.26.x, Ubuntu / Go 1.27.x, macOS / Go 1.26.x, macOS / Go 1.27.x. That closes the open items above, including the Ubuntu (mawk) cells. LANG-1, LANG-2, LANG-3 and the four-cell CI requirement are checked off, and the ticket is completed.

