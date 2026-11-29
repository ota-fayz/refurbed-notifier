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
