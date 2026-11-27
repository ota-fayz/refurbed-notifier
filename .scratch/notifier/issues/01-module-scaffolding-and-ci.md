# 01: Module scaffolding and CI

**What to build:** A buildable Go module (`go 1.26`, standard library only) with the module path the spec names, an empty library package and an empty `cmd/notify` main package, a `.gitignore`, and a CI workflow on {ubuntu-latest, macos-latest} x {1.26.x, 1.27.x}. Each job runs gofmt, vet, build, test, race, and the three LANG checks. CI is green on the empty packages.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.1, §5.8, §5.9

## Acceptance criteria

- [ ] **LANG-1**: **Standard-library-only runtime** (D27): `go list -deps` lists only standard-library and module packages. *Verified by:* CI `go list -deps` check
- [ ] **LANG-2**: **Test-only dependencies stay test-only** (D27). *Verified by:* CI `go.mod` check
- [ ] **LANG-3**: **Supported toolchains** (D27): `go 1.26` directive; CI on the latest 1.26 and 1.27 patches. *Verified by:* CI

## Done when

- [ ] CI runs all eight steps of spec §5.8 in order and passes on all four cells.
- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
