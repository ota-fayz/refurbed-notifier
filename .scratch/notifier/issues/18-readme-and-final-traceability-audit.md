# 18: README and final traceability audit

**What to build:** The `README.md` documents usage, the absence of an ordering contract, the SIGKILL limitation, and the read-error and partial-line behaviour (T1). A final audit confirms that every test named in spec §6 and §5.10 exists and passes on all four CI cells, and that all 117 acceptance criteria are verified.

**Blocked by:** 10 (Library hardening and package docs), 17 (Signal escalation, SIGPIPE and exit-code precedence)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.15, §5.8, §6

## Acceptance criteria

- [x] **LIB-O1**: **No ordering contract** (D8): the library and executable documentation say no ordering is guaranteed. *Verified by:* Doc `TestDocs_NoOrderingContract`
- [x] **EXE-G4**: **SIGKILL limitation is documented** (D24). *Verified by:* Doc `TestDocs_SIGKILLLimitation`

## Done when

- [x] Every test named in spec §6 and §5.10 exists under that exact name.
- [x] CI is green on all four cells.
- [x] All 117 acceptance criteria are ticked across tickets 01 to 18.
- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-29: implemented and verified locally; committed on main, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**Scope:**
- **`README.md`** (new) covers every item §4.15 lists:
  - build and run;
  - the flag table with defaults and maximums, checked against `--help` and `config.go`;
  - the D21 line contract with T1 (a partial line at a read error is discarded, and only the read error is counted);
  - ticks, EOF and backpressure (the pending budget);
  - ordering (LIB-O1, D8.5);
  - shutdown: both signals, grace, escalation, the third signal, the idle pipe, other signals and SIGPIPE;
  - the SIGKILL limitation (EXE-G4);
  - the supervisor caveat (G + F nominal, Docker's 10 s);
  - the exit-code table;
  - the output formats, excerpts, the 2048-record queue, F = 1 s and the summary;
  - credentials and HTTPS;
  - the D29 net/http logging caveat;
  - delivery semantics: no retries, `failed_transport` unconfirmed, redirects, the OQ-7 `--concurrency` guidance, proxies;
  - fixed limits and memory bounds.
- **`doc.go`:** unchanged. Its ordering statement (ticket 10) is the library half of LIB-O1.
- **`docs_test.go`** (new, root package). It checks that some paragraph of each document holds every required term, ignoring case and line breaks; what the statements say is left to review, as §6's "Doc" kind specifies.
  - `TestDocs_NoOrderingContract`: the package doc (from `go/parser`) has "no ordering is guaranteed" with dispatch, arrival, completion and handler calls. The README has the same, with input order and failure reports.
  - `TestDocs_SIGKILLLimitation`: the README has SIGKILL, "any other termination that cannot be caught", graceful shutdown, outcome reports and the summary.
- No runtime code changed.

**Red, then green:** both tests failed first, with `open README.md: no such file or directory` (the `doc.go` half already passed), and passed once the README was written.

**Mutation check** (temporary edits to `README.md` and `doc.go`, restored). The no-op control passed. All six removals were caught:
- the SIGKILL paragraph;
- the README's "no ordering is guaranteed";
- its failure-report order;
- its input-order wording;
- `doc.go`'s ordering statement;
- "any other termination that cannot be caught".

**Audit:**
- **Every test named in spec §6 and §5.10 exists under that exact name.** A script took every `Test…` name from the two sections and found a `func` for each in a `_test.go` file. That is 156 distinct names in §6 and 9 in §5.10, with none missing; the 22 in §5.11 are present too. No test function is defined twice.
- **None of them skips on CI.** The only skip in the suite is `testing.Short()` in `admission_test.go`, and CI runs `go test ./...` and `go test -race ./...` without `-short`.
- **Acceptance criteria:** 115 of 117 are ticked across tickets 01–17. The other two are this ticket's LIB-O1 and EXE-G4, which get ticked once CI is green. Every criterion is assigned exactly once (the check in ticket 17's comments).

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build;
- `go test ./...` and `-race ./...` on both versions;
- LANG-1/2/3 (`scripts/lang-checks.sh all`).

**Review** (standards and spec axes). Fixed:
- **README accuracy** (spec axis):
  - a usage error prints the usage to stderr, not just `notify:` lines;
  - net/http's own logging (D29) is outside the output and redaction claims;
  - "a full message is never printed" now reads "at most the first 64 bytes";
  - "never submitted twice" now reads "admitted at most once, so never sent twice", since a refused line is submitted again;
  - the read error mentions a discarded partial line only if there was one;
  - reading pauses when less than S + 64 of the budget is left, until lines leave the pending buffer;
  - the `go install …@latest` line was dropped.
- **Glossary terms:**
  - "stopping input" for "stops reading" on the first signal;
  - "pauses reading" for backpressure;
  - "the program writing to stdin" for "producer";
  - "diagnostics window F" for "flush window".
- **`docs_test.go`:**
  - `assertSomeParagraphHas(t, source, …)`, renamed from `assertParagraph(t, name, …)`;
  - the shared ordering terms joined with `slices.Concat`;
  - "input order" in place of the weak "lines";
  - the CRLF handling removed.

Kept: Kubernetes' 30 s window (from architecture.md AD9) and "137 from a shell" for SIGKILL. Both are accurate and help readers set G.

**2026-11-29: repository structure review (read-only), then two test cleanups.**
- **Audit** (no files moved or renamed): 113 tracked files.
  - **Root:** the library, one package, with 10 production files matching spec §4.1 one for one, and 31 test files. 28 are black-box `notifier_test`; 3 are white-box `notifier` (`export_test.go` and the two in-package registry tests that spec §5.2 lists). 26 hold tests; 4 are support files with no tests (`harness_test.go`, `tls_harness_test.go`, `h2raw_test.go`, `export_test.go`), and 1 is the godoc example.
    - The root's file count is a consequence of Go, not a defect: a package's tests must sit in its directory. A `tests/` directory would be another package with only the public API. It would lose the `export_test.go` seams (the in-memory dial hook, the probes, the white-box registry tests), or else force test hooks into production code, against ADR-0011 ("no public interface or mock-only API") and AD5 H2.
    - ADR-0011 also rejects library sub-packages, because the admission mutex's invariants must stay in one package.
    - Merging the small single-test files would trade topical grouping for a lower count, so it was not done.
  - **`cmd/notify`:** `main.go` and `run.go` match spec §4.9. The 5 internal packages each have one source file with their tests beside it (ADR-0011 PK4). The 8 `package main` test files must be there: `TestMain` re-runs the test binary, and `subprocessHooks` is unexported in `main`.
  - **Test infrastructure, all intentional:**
    - the harnesses of spec §5.3/§5.4;
    - `input/export_test.go` (`AssemblyCap`, §5.2);
    - `report/failures_test.go` (real `Failure` fixtures, §5.4);
    - `withoutProxyVars` in both the root and `cmd/notify` (documented; test code can't be shared across packages).
    
    A reference scan found no unused functions, types or variables.
  - **Docs and process files, all intentional:**
    - the ADRs map one to one to AD1–AD11 (AD12 and AD13 have no ADR file, and the architecture document links none);
    - `scripts/lang-checks.sh` is used by CI;
    - `.scratch/` is the issue tracker, as CLAUDE.md says.
    
    Whether `CLAUDE.md`, `docs/agents/` and `.scratch/` ship with the handed-in assignment is the owner's packaging decision, not a structural defect.
  - **Temporary or generated files:** none tracked. The assignment PDF and three `.DS_Store` files are ignored by `.gitignore`, as intended.
- **Cleanups, commit `6948538`** (tests only, approved by the owner):
  1. The unused `MaxResponseHeaderBytes` test export was kept, not removed, because spec §4.8 lists it. The removal had been planned on the audit's claim that nothing referenced it, but the reference check found the spec listing, and the owner chose to keep it. `TestOversizedResponseHeaders` now sizes its cases from it: 2× and ¼× the limit, exactly the 128 KiB and 16 KiB it used before. All 8 subtests still run.
  2. `(*child).summary()` delegates to `summaryIn`, which stays for tests that read stderr without a child.
- **Verification:** gofmt, vet, build, `go test ./...` and `-race ./...` pass on Go 1.26.11 and 1.27.4.

**2026-11-29: CI green; ticket completed.**
- **Commits on origin/main:**
  - `ff79378`, "Add the README and doc presence tests; audit traceability (ticket 18)";
  - `6948538`, "Tidy two test helpers found by the repository structure audit".
  
  They were pushed together, so `ff79378` has no CI run of its own: run #30, on `6948538`, covers both.
- GitHub Actions run #30 (attempt 1): https://github.com/ota-fayz/refurbed-notifier/actions/runs/46305782011. The status was read from the GitHub API, not taken from the hand-off message, which arrived while the jobs were still running.
- All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x (job 141480667231)
  - ubuntu-latest / Go 1.27.x (job 141480667243)
  - macos-latest / Go 1.26.x (job 141480666985)
  - macos-latest / Go 1.27.x (job 141480667198)
- Checked, 7 boxes in all:
  - both acceptance criteria: LIB-O1 and EXE-G4;
  - all 5 Done-when items.
  
  On "every test named in spec §6 and §5.10 exists": 156 names in §6 and 9 in §5.10, none missing, and none skips on CI. "CI is green on all four cells": run #30. "All 117 acceptance criteria are ticked across tickets 01 to 18": see the final check below.
- **Final traceability check** (a script over `docs/requirements.md` §2, spec §6 and every ticket's acceptance criteria):
  - requirements §2 and spec §6 hold the same 117 criteria;
  - each is assigned to exactly one ticket, with none missing and none unknown;
  - all 117 are ticked;
  - all 18 tickets are `completed`. Ticket 02 (spikes) has no criteria.
