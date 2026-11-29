# 17: Signal escalation, SIGPIPE and exit-code precedence

**What to build:** A second shutdown signal interrupts the drain at once, whatever mix of SIGINT and SIGTERM, and a third does nothing. The first signal decides the exit code (130 or 143) over every outcome mix. An idle open stdin pipe never blocks shutdown (D28). SIGPIPE is absorbed while other signals keep Go's default behaviour. The end-to-end exact-accounting scenario passes.

**Blocked by:** 16 (Graceful shutdown on the first signal)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.9, §4.13, §4.14, §5.4

## Acceptance criteria

- [x] **EXE-S2**: **Second SIGINT** (D18): interrupts at once, well before G; a third has no further effect. *Verified by:* Us `TestLoop_SecondSignalEscalates` + S
- [x] **EXE-S6**: **Idle pipe does not block shutdown** (D28): with a pipe writer that stays open and silent, SIGINT and SIGTERM still exit 130 and 143. *Verified by:* S `TestSubprocess_IdlePipeDoesNotBlockShutdown` (SIGINT and SIGTERM; `COMMITTED k` sync; exit 130/143; not_submitted = k)
- [x] **EXE-G2**: **Mixed escalation** (D24): SIGINT then SIGTERM and SIGTERM then SIGINT each escalate; a third signal does nothing. *Verified by:* S `TestSubprocess_MixedEscalation` (4 sequences + third signal)
- [x] **EXE-G3**: **First signal decides the status** (D24): SIGINT then SIGTERM exits 130; SIGTERM then SIGINT exits 143. *Verified by:* S `TestSubprocess_FirstSignalDecidesStatus`
- [x] **EXE-G5**: **Other signals untouched, except SIGPIPE** (D24 amended, AD10 DR7): only SIGINT and SIGTERM shut down; SIGPIPE is absorbed. *Verified by:* S `TestSubprocess_OtherSignalsUntouched` (SIGQUIT → exit 2 with goroutine dump; SIGHUP → terminated by signal; SIGPIPE → no shutdown, exit unchanged)
- [x] **EXE-X4**: **Signal exit codes take precedence** (D20, D24): one SIGINT gives 130 and one SIGTERM gives 143 in every outcome mix. *Verified by:* S `TestSubprocess_SignalExitPrecedence` (a–d × INT/TERM)
- [x] **EXE-R2**: **Exact accounting** (D19): mixed scenarios (2xx, non-2xx, timeout, too large, SIGINT with pending, read error) give exact counters. *Verified by:* E `TestE2E_ExactAccounting` (2xx, 500, timeout, too-large, SIGINT with pending, read error)

## Done when

- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-29: the SIGPIPE sink is already installed (ticket 13).** With the owner's approval, ticket 13 brought `installSIGPIPESink()` forward into `main.go`, exactly as §4.9 and AD10 DR7 specify, because its EPIPE subprocess tests (EXE-R6, EXE-X5) need it. The subprocess harness child calls it first, as `main` does. This ticket still owns EXE-G5 and must verify it with `TestSubprocess_OtherSignalsUntouched`, the SIGPIPE case included. No criterion or box changed.

**2026-11-29: the signal state machine is already in place (ticket 16).** With the owner's approval, ticket 16 implemented all of §4.13's `onSignal` and `finish`, and `ExitCode(first, failures)`, with tests only for its own criteria:
- the second signal cancels with "second signal";
- the third and later are ignored;
- `finish` drains queued signals, which then only record the first type;
- 130 and 143 take precedence over any failure.

This ticket's tests run against that code. One gap from ticket 16's mutation check belongs here: removing `finish`'s drain of queued signals goes unnoticed today. It only matters when a signal is queued as `Close` returns, and EXE-X4 / EXE-G3 should cover that case: the first signal must still decide the status. No criterion or box changed.

**2026-11-29: implemented and verified locally; committed on main, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**Scope:** tests only. Tickets 13 and 16 had already built the behaviour (the SIGPIPE sink, the §4.13 state machine, `ExitCode`), and no production line changed. The seams are the ones ticket 16 agreed (§5.2): `app.Run` under `synctest` with the fake Notifier and an injected signal channel; the `app` E2E tests with the real client in real time; and subprocess `notify` with real signals after `READY`.

**Tests:**

| Criterion | Test |
| --- | --- |
| EXE-S2 | `TestLoop_SecondSignalEscalates`, all 8 sequences of first × second × third signal. G = 10I, a drain that would take 100I, and a fake `Close` that takes I to return once interrupted. The first signal at 1.5I stops input (one line not submitted). The second at 2.5I interrupts at once: Close returns at 3.5I, long before G would end at 11.5I. The third at 3I, while Close is still returning, changes nothing: `cause="second signal"`, and the status and `shutdown=` are the first signal's. The S half is `TestSubprocess_MixedEscalation`'s SIGINT-SIGINT(-SIGINT) cases. |
| EXE-S6 | `TestSubprocess_IdlePipeDoesNotBlockShutdown`, SIGINT and SIGTERM. `-i 1h` and `--grace-period 1m`; one write of `one\ntwo\nthree\npartial` (under PIPE_BUF, so one 64 KiB Read takes it all before `one` is committed); `COMMITTED 3`; then the signal, with the writer still open. The result is exit 130/143 and the exact summary `not_submitted=3` with everything else 0: the partial line is not counted. The receiver gets no notification. |
| EXE-G2 | `TestSubprocess_MixedEscalation`: the 4 sequences, each with no third signal, a third SIGINT, or a third SIGTERM (12 runs). A stuck drain (below) and G = 1m. The test confirms the child is still running 300 ms after the first signal, then that it exits within 3 s of the second. The exact summary has `cause="second signal"` and the first signal's status. |
| EXE-G3 | `TestSubprocess_FirstSignalDecidesStatus`: SIGINT→SIGTERM exits 130, SIGTERM→SIGINT exits 143, and `shutdown=` names the first. |
| EXE-G5 | `TestSubprocess_OtherSignalsUntouched`, each signal in the run phase. SIGQUIT gives exit 2, `SIGQUIT: quit` and a goroutine dump (with `GOTRACEBACK=single` pinned), and no summary. SIGHUP terminates the child by SIGHUP, with no summary. A SIGPIPE sent by kill: the child keeps running, a later line is delivered, then exit 0 and `shutdown=none`. A SIGPIPE raised by writing to a broken stderr: a later line is still committed and sent, and the exit is 1, as with a working stderr. |
| EXE-X4 | `TestSubprocess_SignalExitPrecedence`, (a)–(d) × SIGINT/SIGTERM, each asserting the status and the exact summary. (a) Two notifications in flight at a 200 receiver: `delivered=2`, completed. (b) The same at a 500 receiver: `failed_status=2`. (c) A stuck drain with G = 300 ms: `failed_transport=1 not_attempted=1 not_submitted=1`, the grace cause. (d) A stuck drain with the same signal twice: the same counts, `cause="second signal"`. |
| EXE-R2 | `TestE2E_ExactAccounting`, real client, exact summary lines. *2xx, non-2xx, timeout, too large, read error:* ok-1, ok-2, fail-1, hang-1, a 65 537-byte line, ok-3, an incomplete line, then `iotest.ErrReader`, with C = Q = 4 and a 200 ms timeout. Expected: `delivered=3 failed_status=1 failed_transport=1 not_attempted=0 too_large=1 … read_errors=1`, admitted 5, exit 1, and the read-error line flags the discarded partial line. *SIGINT with pending:* C = Q = 1, a receiver that never answers, and five lines. Once all five are committed and the library has refused one, exactly two are admitted and three pending. SIGINT with G = 200 ms gives `failed_transport=1 not_attempted=1 not_submitted=3`, the grace cause, admitted 2, exit 130. In both, delivered + cat 1 + cat 2 + not attempted = admitted. |

**Harness:**
- The fake `Close` gained `windDown`.
- The E2E helper counts commits, and `startWrappedE2E` lets a test watch the real client (via `queueFullCounter`).
- Subprocess helpers:
  - `shutdownSignal` (named, as in `app`) and `otherSignal`.
  - `awaitStderr`, `exited`, `signalIfRunning` and `withEnv`.
  - `startStuckDrain`: C = Q = 1, `--timeout 1m`, a receiver that never answers, and `-i 300ms`. It is deterministic without sleeping. Lines one and two are written long before the first tick, which submits both. Line three is written only after one reaches the receiver, so after that tick began. The loop commits no line during a tick, so `COMMITTED 3` means two are admitted and three is pending.
  - `firstSignalHandled`: sends the signal and waits for its "1 pending line(s) not submitted" line before a second signal is sent. Two pending signals could otherwise be delivered in signal-number order, not in the order sent.

**Verification** (Go 1.26.11 and 1.27.4, macOS arm64): all of these pass:
- gofmt, vet, build;
- `go test ./...` and `-race ./...` on both versions;
- `go test ./...` 3 times;
- the new `app` tests 10 times and the new subprocess tests 5 times, under `-race`, on both versions;
- LANG-1/2/3.

No test process was left afterwards.

**Mutation check** (temporary edits to `app.go`, `run.go`, `report.go` and the harness, all restored). Each mutation was run against the new tests at both seams after the review changes:

| Mutation | Caught by |
| --- | --- |
| a third signal handled as a first | SecondSignalEscalates, MixedEscalation (third of the other kind) |
| the second signal ignored | SecondSignalEscalates, MixedEscalation, SignalExitPrecedence (d) |
| the latest signal decides the status | SecondSignalEscalates, MixedEscalation, FirstSignalDecidesStatus |
| the second signal's cause given as the grace period's | SecondSignalEscalates |
| failures decide before the signal | SignalExitPrecedence (b, c, d), E2E_ExactAccounting |
| pending lines not counted at the signal | E2E_ExactAccounting, the stuck-drain subprocess tests |
| the read error not counted | E2E_ExactAccounting |
| `delivered` not subtracting not attempted | E2E_ExactAccounting |
| not attempted classified as category 2 | E2E_ExactAccounting |
| the reader joined before Run returns | IdlePipeDoesNotBlockShutdown (and the `app` E2E) |
| SIGQUIT and SIGHUP put on the shutdown channel, or ignored | OtherSignalsUntouched (SIGQUIT, SIGHUP) |
| SIGPIPE put on the shutdown channel | OtherSignalsUntouched (SIGPIPE from a broken stderr) |
| no SIGPIPE sink in the child | ClosedStderr, DiagnosticsDoNotChangeStatus (ticket 13) |

**Findings:**
- **A20 (removing `finish`'s drain of queued signals) can't be caught at the agreed seams.** It is recorded here rather than tested.
  - A test was tried: a fake `Close` that queues signals just before it returns. The mutation survived.
  - During the natural drain, the loop is always parked in its `select`, whose `Signals` case is always enabled. A send to a buffered channel goes straight to a parked receiver, so any signal sent before `Close` returns takes `onSignal`'s first-signal path, which is already tested.
  - The drain matters only between the `select` taking `closeResult` and `finish`'s `takeSignal` loop. In that window only `stopGraceTimer` and `closeReturned = true` run, and no seam is called, so no fake or real signal can be ordered into it.
  - Any test would rest on a scheduling race, against §5.1's exactness rule. The spec reviewer agreed.
  - The drain stays, as §4.13 `finish` step 2 requires. No criterion or box changed.
- **On macOS, a SIGPIPE sent by kill never reaches `signal.Notify` channels.** A standalone probe on Go 1.26.11 showed this, while a SIGPIPE raised by a write does reach them.
  - So the kill-sent case alone could not catch "SIGPIPE starts shutdown" on macOS. That is why EXE-G5 also tests a write-raised SIGPIPE, which catches it on macOS.
  - On Linux, Go delivers kill-sent SIGPIPE to `Notify` channels, so the kill-sent case should catch it too. This was not verified locally: the Docker daemon was not running.
- **One sleep remains**, in the broken-stderr SIGPIPE case: 200 ms so the failure detail's write raises SIGPIPE before the second line. That write is not observable, because stderr is broken. A wait that is too short makes the case prove less; it can never make it fail wrongly.

**Review** (standards and spec axes). Fixed:
- `startStuckDrain`'s 100 ms sleep, which the exact counts depended on, replaced by the commit-ordering sync above;
- the IdlePipe sleep removed (the single write is read at once);
- EXE-S2's three-of-a-kind sequences added at both seams;
- `shutdownSignal` named in `main`'s tests too, with `signalName` and `exitFor` dropped;
- `otherSignal` no longer depends on the slice order;
- the stuck-drain summary shared by MixedEscalation and X4 (c, d), and the X4 (a, b) summaries built by one helper;
- `startWrappedE2E` takes a plain wrapper, so `*notifier.Client` is no longer named;
- `summaryOf` lost its unused `t`;
- "notifications" for "requests" in the new text.

Kept:
- `awaitStderr` beside `awaitHook` (different sources; the hooks need their EOF handling);
- `drain` and `windDown` as two fake options;
- the read-error line check in E2E_ExactAccounting (it pins the flag on the discarded partial line).

**2026-11-29: CI green; ticket completed.**
- Commit on origin/main: `ee0dc9e`, "Test signal escalation, SIGPIPE and exit-code precedence (ticket 17)".
- GitHub Actions run #28 (attempt 1) for `ee0dc9e`: https://github.com/ota-fayz/refurbed-notifier/actions/runs/46292682122. Status and results were read from the GitHub API, not taken from the hand-off message, which arrived while the jobs were still running `go test -race`.
- All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x (job 141439631667)
  - ubuntu-latest / Go 1.27.x (job 141439631437)
  - macos-latest / Go 1.26.x (job 141439631671)
  - macos-latest / Go 1.27.x (job 141439631624)
- Checked, 9 boxes in all:
  - all 7 acceptance criteria: EXE-S2, EXE-S6, EXE-G2, EXE-G3, EXE-G5, EXE-X4, EXE-R2;
  - both Done-when items.
- **Mutation results unchanged:**
  - All 14 mutations in the table above were caught, at both seams where both apply. Rows "SIGQUIT and SIGHUP put on the shutdown channel, or ignored" are two mutations in one row.
  - **No-op control** (Go 1.26.11, run 2026-11-29 after the commit, before marking completed, because the first mutation check had not included one): a no-op statement added to `app.go` (`onSignal`) and `run.go` (after the signal channel is made), then the new `app` and subprocess tests run. Both packages passed, and both files were restored.
- **A20 stays a documented testing limitation:** removing `finish`'s drain of queued signals can't be caught at the agreed seams. The reasons are in the finding above:
  - the parked loop's `select` takes any signal sent before `Close` returns;
  - the drain matters only in a window where no seam runs.
  
  The drain stays as §4.13 `finish` step 2 requires.
- **SIGPIPE sent by kill:**
  - *macOS:* such a SIGPIPE never reaches `signal.Notify` channels (local probe, Go 1.26.11). So the kill-sent case of `TestSubprocess_OtherSignalsUntouched` cannot catch "SIGPIPE starts shutdown" there; the broken-stderr case catches it on macOS.
  - *Linux CI:* the whole test, both SIGPIPE cases included, passes on both ubuntu cells. That shows the absorbed SIGPIPE starts no shutdown on Linux.
  - *Not verified:* that the kill-sent case would also catch the mutation on Linux. CI runs the unmutated code, and no Linux mutation run was made (the Docker daemon was not running locally).
- **Traceability check** (2026-11-29, a script over `docs/requirements.md` §2, spec §6 and every ticket's acceptance criteria):
  - Requirements §2 and spec §6 hold the same 117 criteria.
  - Each of the 117 is assigned to exactly one ticket, with none missing and none unknown. Ticket 02 (spikes) has no criteria.
  - Ticket 17 holds the 7 above.
