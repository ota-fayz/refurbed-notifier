# 11: Executable tracer bullet: `notify --url U < file` delivers and exits 0

**What to build:** An operator can run `notify --url U < file` (or pipe lines in) and have each line delivered through the library's public API at tick boundaries, then exit 0 by itself after EOF. This cuts through `main`/`run`, minimal `cli` (`--url`, defaults), a basic `input` line reader, the anchored `schedule`, the `app` event loop (no signals yet), and a minimal `report` summary. It also builds the subprocess test harness (`TestMain` re-exec, child-only hooks) that later executable tickets reuse.

**Blocked by:** 03 (Library tracer bullet: one message delivered end to end)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.9, §4.10, §4.11, §4.12, §4.13, §4.14, §5.4

## Acceptance criteria

- [x] **EXE-F1**: The executable sends notifications only through the library's public API. *Verified by:* compile + St `TestImports_PublicAPIOnly`
- [x] **EXE-F2**: Messages are read from standard input, both from a redirected file and from an interactive pipe. *Verified by:* S `TestSubprocess_StdinFileAndPipe`
- [x] **EXE-F3**: **Line splitting** (D21): all specified input vectors split into the expected messages, in order. *Verified by:* U `TestLineReader_Splitting` (all 11 vectors + `iotest.OneByteReader`)
- [x] **EXE-F4**: **Per-tick submission** (D15, D22): lines reach the library only at a tick boundary. *Verified by:* Us `TestLoop_SubmitsOnlyAtTicks`
- [x] **EXE-T1**: **First tick** (D22): no Notify before `start + I`; pending lines are submitted at `start + I`. *Verified by:* Us `TestLoop_FirstTickAtStartPlusI`
- [x] **EXE-E1**: **Natural completion** (D17): `notify --url U < file` with a healthy receiver exits by itself after every line is delivered. *Verified by:* S `TestSubprocess_NaturalCompletionExit0`
- [x] **EXE-X1**: **Exit 0** (D20): healthy receiver, valid input (including empty input), no signal. *Verified by:* S `TestSubprocess_Exit0`

## Done when

- [x] The subprocess harness (§5.4) is reusable by later tickets.
- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-28: implemented and verified locally; committed on main, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**What was built** (the spec §4.1 package layout; tracer-bullet scope). No library file changed.

| Package | Built here | Later ticket |
| --- | --- | --- |
| `main` / `run` | §4.9 steps in order: parse, reporter, `notifier.New` with `rep.Handle`, `effectiveSize`, `rep.Start`, run-phase hook, `app.Run`, `rep.Finalize`, exit code | signal registration (16); SIGPIPE sink (17) |
| `cli` | `--url` (required) and `-i`/`--interval` (default 5 s, > 0); check order flag errors → positional args → `--url` → interval; `ErrHelp`; `UsageError`; minimal usage text; `ContentType = text/plain; charset=utf-8` | the other flags, help, redaction, full usage (15) |
| `input` | `LineReader.Next` with the D21 splitting rules (one CR before LF dropped; a final line without LF kept with its CR; fresh, exactly sized line storage); EOF; read error with `PartialLineDiscarded`; `Run` (one record per credit; stop) | the size limit S, overlong / invalid UTF-8 records, the capacity-bounded `acc`, the P budget (14) |
| `schedule` | `FirstBoundaryAfter`, `Scheduler` (Begin / Complete / Stop) per §4.12 | its overrun and coalescing tests (12) |
| `app` | the event loop: credit, commit, anchored ticks; `runTick` stops at `ErrQueueFull` with the refused line first; defensive too-large and closed branches; one natural `Close` after EOF with nothing pending; `ExitCode(failures)` | signals, grace, `ExitCode`'s signal precedence (16, 17); retention-order and queue-full tests (12) |
| `report` | `Handle` (classify and count), non-blocking `Offer`, a single writer, spec-format detail lines with escaping, the summary | excerpt and cause bounds tests, suppression accounting, flush deadline, `Stats`, output-failure tests (13) |

**Tests:**

| Criterion | Test |
| --- | --- |
| EXE-F1 | `TestImports_PublicAPIOnly` (static), against the §4.1 dependency table: each package imports only its allowed module packages and names only its allowed library identifiers. `app` uses only `ErrQueueFull`/`ErrClosed`/`ErrMessageTooLarge` and never names `*notifier.Client`; `report` uses only the failure types; `cli` uses only `Config`/`Default*`; `input` and `schedule` don't import the library. |
| EXE-F2 | `TestSubprocess_StdinFileAndPipe`: a redirected file, and an `os.Pipe` that stays open while each line is confirmed read (`COMMITTED n`) across ticks, then EOF. Every line is received once and the exit status is 0. |
| EXE-F3 | `TestLineReader_Splitting`: all 11 D21 vectors, read whole and through `iotest.OneByteReader`. Also `TestLineReader_FreshLineStorage` and `TestLineReader_ReadError`. |
| EXE-F4 | `TestLoop_SubmitsOnlyAtTicks` (synctest): lines written at 0.2, 0.7, 1.3, 2.999, 3.0 and 5.5 s with I = 1 s are submitted at exactly 1, 1, 2, 3, 4 and 6 s, one call per line, in input order. |
| EXE-T1 | `TestLoop_FirstTickAtStartPlusI` (synctest): no `Notify` at I − 1 ms; all lines available at once are submitted at exactly start + I; a later line at start + 2I. Both loop tests assert exactly one `Close` after EOF. |
| EXE-E1 | `TestSubprocess_NaturalCompletionExit0`: 50 lines from a file; the process exits by itself with status 0; every line is received once; the summary shows `delivered=50` and `drain=completed`. |
| EXE-X1 | `TestSubprocess_Exit0`: empty input, one line, a final line without LF, blank lines; each exits 0 with a summary. |

**Subprocess harness** (reusable; spec §5.4, AD11 PK6, OQ-6):
- **Child branch.** `TestMain`'s child branch (`NOTIFY_SUBPROCESS=1`, arguments as JSON in `NOTIFY_ARGS`) sets `subprocessHooks` only there and calls `run` then `os.Exit`, never `m.Run`. It validates fd 3 first; harness errors exit with 125.
- **Hooks.** They write `READY` and `COMMITTED <n>` to fd 3, which the parent drains continuously, so a child with any number of commits never blocks.
- **Parent side:**
  - `startChild` with `fromFile`/`fromPipe`, where `child.stdin` is the pipe's write end;
  - `awaitHook` and `wait` with timeouts;
  - the full `ProcessState`, for later signal tests;
  - `summary()`;
  - kill-on-cleanup;
  - proxy variables removed.
- **Helpers:** a `collector` receiver and `writeInput`.

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build;
- `go test ./...`: the library ≈ 2.5 s, `cmd/notify` ≈ 0.7–0.8 s;
- `-race` × 3: `cmd/notify` ≈ 24 s, since the race-built child processes are slower;
- 20 repeated runs;
- LANG-1/2/3.

**Mutation check** (Go 1.26.11, temporary edits, all restored). 15 of the 17 real mutations were caught, and the no-op control passed:

| # | Mutation | Caught by |
| --- | --- | --- |
| 1 | every trailing CR stripped | Splitting |
| 2 | final line without LF dropped | Splitting |
| 3 | lone CR at EOF stripped | Splitting |
| 3b | line storage shared with the reader | FreshLineStorage, both loop tests, two subprocess tests |
| 4b | first tick at start + I/2 | both loop tests |
| 5 | lines submitted on commit, not at a tick | both loop tests |
| 6 | one line per tick | both loop tests |
| 7 | no natural close | all three subprocess tests (the child is killed after the wait bound); the in-process loop test then runs until the test timeout, because a loop that never closes keeps arming ticks |
| 8 | exit code always 0 | TestExitCode |
| 9 | wrong delivered count | NaturalCompletion |
| 10 | READY hook not called | the pipe subtest |
| 11 | `app` names `notifier.Client` | Imports |
| 12 | `input` imports the library | Imports |
| 12b | `Close` never called | both loop tests (`Close` count), two subprocess tests |

The two mutations that survive are expected and equivalent here:
- **First tick at exactly `start`** instead of `start + I`: nothing can be committed at that instant (the reader must hand over each line first), so that tick submits nothing and the next one is still at `start + I`.
- **Ticks relative to the previous tick** instead of anchored: identical while a tick takes no time. Anchoring under overrun is EXE-T2/T3 in ticket 12.

**Review** (standards and spec axes). Fixed:
- `NewRecord` aliased the cause string (now a copy);
- the summary hard-coded `too_large=0` while still exiting 1 for too-large lines (now counted);
- the harness's fd-3 channel could block a child with many commits (now drained continuously);
- the harness kept only the exit code (now the full `ProcessState`);
- pipes leaked if `Start` failed;
- the static check could panic if `input` or `schedule` imported the library;
- dead code removed;
- spec names (`maybeGrantCredit`, `maybeStartNaturalClose`, `effectiveSize`, `committedLines`, not reusing the spec's budget name `committed`);
- glossary wording;
- duplicated test code, and usage text built from `DefaultInterval`.

One Spec finding was a misreading: the transport detail line already renders as `delivery failed: no valid response: <cause>`, because the library's `TransportError` text starts with `notifier: no valid response: `.

**Deliberately deferred to their tickets:**
- `ExitCode`'s signal parameter (16/17);
- `Finalize` returning `Stats` (13);
- the `append`-free, capacity-bounded `acc` (14).

**Open spec question, for the owner before ticket 16** (resolved 2026-11-29; see the design clarification below). §4.1's dependency table lets `app` use only `ErrQueueFull`, `ErrClosed` and `ErrMessageTooLarge`, but §4.13 `finish` step 3 needs `errors.Is(closeErr, notifier.ErrInterrupted)`. `TestImports_PublicAPIOnly` follows §4.1 for now. Ticket 16 will need §4.1 to list `ErrInterrupted`, and the test to allow it.

**2026-11-29: CI green; ticket completed.**
- Commit on origin/main: `ed18a81`, "Build the executable tracer bullet: notify --url U < file (ticket 11)".
- GitHub Actions run #15 (attempt 1) for `ed18a81`: https://github.com/ota-fayz/refurbed-notifier/actions/runs/46205602565.
- All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- Checked, 10 boxes in all:
  - all 7 acceptance criteria: EXE-F1, EXE-F2, EXE-F3, EXE-F4, EXE-T1, EXE-E1, EXE-X1;
  - all 3 Done-when items.
- The local verification and the mutation results above are unchanged. That includes the two surviving equivalent mutations: the first tick at exactly `start`, and relative ticks, whose overrun coverage is EXE-T2/T3 in ticket 12.

**2026-11-29: design clarification. The `ErrInterrupted` dependency question is resolved; the ticket stays completed.** The owner approved the decision below. It is a documentation change only: no code, test, criterion or box changed.
- **What `app` may reference:** exactly four public `notifier` sentinels: `ErrQueueFull`, `ErrClosed`, `ErrMessageTooLarge` and `ErrInterrupted`.
- **Why `ErrInterrupted`:** it classifies the result of `Close`, so `finish` can tell whether the shutdown drain was interrupted (§4.13 `finish`, step 3).
- **Not a public API change:** `ErrInterrupted` is already part of the approved library API (§4.2).
- **The boundary stays strict:**
  - `app` gains nothing else;
  - it still never names `*notifier.Client`;
  - no other executable package gains any access to `notifier`.
- **Documents updated:**
  - spec §4.1: the `app` row of the executable package table, the dependency-direction block, and the AD11 PK4 clarification;
  - `docs/architecture.md`: the §1 system map and AD11's dependency direction;
  - ADR-0011: its dependency-direction list.
- **Left to ticket 16:**
  - `TestImports_PublicAPIOnly` still allows `app` only the three sentinels this ticket uses, because nothing references `ErrInterrupted` yet;
  - ticket 16 makes the first use, adds `ErrInterrupted` to the test's `app` rule, and verifies that use through the `app` shutdown tests.
