# 18: README and final traceability audit

**What to build:** The `README.md` documents usage, the absence of an ordering contract, the SIGKILL limitation, and the read-error and partial-line behaviour (T1). A final audit confirms that every test named in spec §6 and §5.10 exists and passes on all four CI cells, and that all 117 acceptance criteria are verified.

**Blocked by:** 10 (Library hardening and package docs), 17 (Signal escalation, SIGPIPE and exit-code precedence)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.15, §5.8, §6

## Acceptance criteria

- [ ] **LIB-O1**: **No ordering contract** (D8): the library and executable documentation say no ordering is guaranteed. *Verified by:* Doc `TestDocs_NoOrderingContract`
- [ ] **EXE-G4**: **SIGKILL limitation is documented** (D24). *Verified by:* Doc `TestDocs_SIGKILLLimitation`

## Done when

- [ ] Every test named in spec §6 and §5.10 exists under that exact name.
- [ ] CI is green on all four cells.
- [ ] All 117 acceptance criteria are ticked across tickets 01 to 18.
- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
