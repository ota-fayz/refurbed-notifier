# 16: Graceful shutdown on the first signal

**What to build:** On the first SIGINT or SIGTERM, the executable stops admitting input and calling Notify, then gives the library's drain the grace period G before interrupting. This also holds when the signal arrives after EOF or during the natural drain, and with grace 0 the first signal interrupts at once. Without a signal, the EOF drain has no deadline. A defensive client-closed result is counted, never retried.

**Blocked by:** 09 (Shutdown under deadlines), 14 (Bounded input handling), 15 (CLI flags, validation and credential redaction)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.9, §4.13, §4.14

## Acceptance criteria

- [x] **EXE-F6**: **First shutdown signal** (D18, D24, D28): no further line is admitted to pending and no further Notify is made. *Verified by:* Us `TestLoop_FirstSignalStopsInput` (reader blocked on handoff and in Read; no Notify after)
- [x] **EXE-S1**: **Grace period** (D18): after one SIGINT, the drain is interrupted at about G. *Verified by:* Us `TestLoop_GraceExpiry` + S `TestSubprocess_GracePeriod`
- [x] **EXE-S3**: **Healthy receiver** (D18): with enough grace, one SIGINT lets every admitted message be delivered. *Verified by:* E `TestE2E_SignalHealthyReceiver` + S
- [x] **EXE-S4**: **SIGINT during the EOF drain** (D18): bounds the remaining drain by G; a second interrupts at once. *Verified by:* Us `TestLoop_SignalDuringEOFDrain`
- [x] **EXE-S5**: **Defensive client-closed** (D18): a closed error during shutdown counts the line as not submitted, never retried. *Verified by:* Us `TestLoop_DefensiveClientClosed`
- [x] **EXE-E5**: **Signal after EOF** (D17, D18): a signal while lines are pending or the drain runs switches to the grace-bounded shutdown. *Verified by:* Us `TestLoop_SignalAfterEOF` (pending → not submitted; drain → grace)
- [x] **EXE-G1**: **SIGTERM is graceful** (D24): EXE-F6 and EXE-S1 to S5 pass with SIGTERM in place of SIGINT. *Verified by:* Us (signal-parameterised variants of F6, S1–S5) + S 143
- [x] **EXE-C3**: **Grace-period flag** (D23): `0` is accepted and the first SIGINT interrupts at once; negative gives exit 2. *Verified by:* U `TestCLI_GracePeriod` + Us `TestLoop_GraceZero`
- [x] **EXE-E3**: **EOF drain has no deadline** (D17): after EOF, the program waits for every admitted attempt to time out and be reported. *Verified by:* E `TestE2E_EOFDrainNoDeadline` (hanging receiver, `--timeout` 200 ms)
- [x] **EXE-L4**: **Invalid UTF-8** (D21): reported as invalid encoding with an escaped excerpt, not submitted, counted, exit 1 (or 130 with SIGINT). *Verified by:* U `TestLineReader_InvalidUTF8` + Us `TestLoop_InvalidEncodingCountedExit1` + S (exit 130 with SIGINT)

## Done when

- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-29: implemented and verified locally; committed on main, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**Decisions by the owner (2026-11-29):**
- **The whole §4.13 signal state machine is implemented here, with tests only for this ticket's criteria.**
  - The first SIGINT or SIGTERM stops input, counts the pending lines as not submitted, starts the one `Close` if the natural drain hasn't, and arms G. With G = 0 it cancels at once.
  - The second cancels with "second signal".
  - Later signals are ignored.
  - `finish` drains the signals still queued, which then only record the first type.
  - `ExitCode(first, failures)` gives 130 for SIGINT and 143 for SIGTERM, ahead of any failure.
  - Ticket 17 adds its escalation, precedence, idle-pipe and SIGPIPE tests against this code.
- **Seams:**
  - `app.Run` under `synctest` with an injected signal channel and the fake Notifier, whose `Close` drains for a scripted time or until its context is cancelled (§5.4);
  - the `app` E2E tests with the real client in real time;
  - subprocess `notify` with real signals sent after `READY`;
  - pure units.
- **`TestCLI_GracePeriod`:** ticket 15's `TestCLI_GracePeriodParsing` was renamed to the §6 name, with no other change. Ticket 15's completed text, which names the old test, stays as written.

**Scope:**
- **`app`:** `Deps.Signals` and `Deps.Grace`; the shutdown context (`context.WithCancelCause`) under which the one `Close` runs; `onSignal`, `takeSignal`, the grace timer and `finish` as in §4.13; and the `ExitCode` above.
  - Each tick takes a signal that has arrived before every `Notify` and stops once input has stopped.
  - The events case, credit grants and ticks are all off while stopping.
  - The reader is released through `stop` and never joined.
- **`run`:** §4.9 step 6. A capacity-2 channel gets SIGINT and SIGTERM, is never stopped, and is registered after `notifier.New` succeeds, so pre-run errors keep Go's default signal action. `Grace` comes from `--grace-period`.
- **`report`:** `Snapshot.Signal`, `Interrupted` and `Cause`. The summary ends with `shutdown=none|SIGINT|SIGTERM drain=completed|interrupted`, plus `cause="grace period expired"` or `cause="second signal"` when interrupted.
- **`TestImports_PublicAPIOnly`:** `ErrInterrupted` is added to `app`'s rule, as the spec's import clarification says this ticket does.
- **One fix found while planning the mutations:** §4.13's `maybeGrantCredit` requires `!stopping`, and that guard was missing. Nothing observable changed, because the events case was already off while stopping, but the reader could get one more credit after the signal.

**Tests:**

| Criterion | Test |
| --- | --- |
| EXE-F6 | `TestLoop_FirstSignalStopsInput`, run with SIGINT and with SIGTERM. *Reader blocked in Read:* five lines, two admitted at I, a signal at 1.5I. Only the three calls of tick I happen, Close is called once at 1.5I, and the two lines written after the signal are never committed. The output is "3 pending line(s) not submitted", `not_submitted=3`, and exit 130 or 143. *Reader blocked handing over a line:* the signal arrives while tick I's slow `Notify(a)` runs and the reader holds `c`. The tick stops before `b`, `c` is never committed, and `not_submitted=1`. `TestLoop_NoLineCommittedAfterSignal`: a line read after the signal, while the drain still runs, is never committed. It runs 32 times per signal because the reader's choice between handing over and stopping is a `select`. |
| EXE-S1 | `TestLoop_GraceExpiry`: with G = 2I and a drain that would take 10I, a signal at 1.5I gets Close interrupted at exactly 3.5I, `drain=interrupted cause="grace period expired"`. `TestSubprocess_GracePeriod`: a receiver that never answers, `--grace-period 500ms`, and SIGINT or SIGTERM. The child exits by itself with 130 or 143, between G and G + 3 s after the signal, with the grace cause. |
| EXE-S3 | `TestE2E_SignalHealthyReceiver`: the real client (Q = 4, C = 2) and a receiver taking 200 ms per message. 20 lines, then SIGINT as the first request arrives. The result is exit 130 and a completed drain; every admitted message is received, and the rest is not submitted. `TestSubprocess_SignalHealthyReceiver`, the S half: 5 lines delivered, then SIGINT or SIGTERM. The result is 130 or 143, every line received once, `delivered=5`, `drain=completed`. |
| EXE-S4 | `TestLoop_SignalDuringEOFDrain`. EOF, then a natural drain that would take 10I from I. A signal at 2I with G = 2I interrupts that same Close at 4I, with no second Close. With G = 5I, a second signal at 2.5I interrupts it at once, `cause="second signal"`. Both signals are tested. |
| EXE-S5 | `TestLoop_DefensiveClientClosed`: the library refuses `b` with `ErrClosed`. `b` is called once and never retried, the tick goes on to `c`, and `not_submitted=1`. Then a signal; both signals are tested. |
| EXE-E5 | `TestLoop_SignalAfterEOF`, both signals. *Lines pending:* EOF with three lines and one admitted per tick; a signal at 1.5I makes "2 pending line(s) not submitted", and Close starts at the signal and completes within G. *Drain running:* the natural drain from I that would take 10I is interrupted at 1.5I + G. |
| EXE-G1 | Every Us test above runs with SIGINT and with SIGTERM, with exit 130 or 143 and `shutdown=` naming the signal. The S tests also send SIGTERM and expect 143. |
| EXE-C3 | `TestCLI_GracePeriod`: the default is 8s, 0 and 250ms are accepted, -1s and `soon` are rejected. `TestRun_Exit2Cases` (ticket 15) covers a negative value giving exit 2. `TestLoop_GraceZero`: with G = 0, the drain is interrupted at the signal, with the grace cause. |
| EXE-E3 | `TestE2E_EOFDrainNoDeadline`: the real client (C = 1, `RequestTimeout` 200 ms), a receiver that never answers, three lines and EOF, no signal. Run returns only after the three attempts have timed out one after another (≥ 600 ms). All three are reported as category 2, `drain=completed`, exit 1. |
| EXE-L4 | `TestLineReader_InvalidUTF8`: a lone continuation byte, truncated two- and three-byte sequences, an overlong NUL, a surrogate, above U+10FFFF, and 0xFF after valid text. Each gives length and offset exactly; the excerpt is the first 64 bytes; valid text, U+FFFD included, is a line. `TestLoop_InvalidEncodingCountedExit1`: `invalid UTF-8 at byte 3; excerpt "bad\xff\x22"`, never submitted, `invalid_encoding=1`, exit 1. `TestSubprocess_InvalidEncodingThenSIGINT`: the line is counted and reported, then SIGINT, so exit 130. |

**Also:**
- `TestExitCode` covers the signal statuses. `TestRender_Summary` covers no signal, SIGINT completed, SIGTERM with the grace expired, and SIGINT with a second signal.
- `TestSubprocess_NoCredentialsInOutput` (ticket 15) now runs the real graceful shutdown in its SIGINT case, with no edit.

**Harness:**
- `startSigLoop`: `Run` on a pipe with the fake Notifier, the real Reporter and an injected signal channel. Its wait for `Run` is bounded by an hour of fake time, so a run that ignores the signal fails instead of hanging.
- The fake's `Close` drains for a scripted fake time or returns an error matching `notifier.ErrInterrupted` and the context's cause.
- `startPiped` and `child.signal` for the subprocess tests. The E2E helpers sit in `e2e_test.go`.

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build;
- `go test ./...`;
- `-race` × 3;
- 20 repeated runs;
- the `app` tests 10 times under `-race`;
- the signal subprocess tests 5 times;
- LANG-1/2/3.

No test process was left afterwards.

**Mutation check** (Go 1.26.11, temporary edits to `app.go`, `run.go` and `report.go`, all restored, all `./cmd/notify/...` tests). All 19 effective mutations were caught, and the no-op control passed.

| # | Mutation | Caught by |
| --- | --- | --- |
| A1 | pending not counted as not submitted | FirstSignalStopsInput, SignalAfterEOF, E2E_SignalHealthyReceiver |
| A2 | no not-submitted record | FirstSignalStopsInput, SignalAfterEOF |
| A4 | no signal check inside a tick | FirstSignalStopsInput |
| A5 | the signal does not start Close | FirstSignalStopsInput, E2E_SignalHealthyReceiver, the four signal subprocess tests |
| A6 | grace 0 means no deadline | GraceZero |
| A7 | grace twice as long | GraceExpiry, SignalAfterEOF, SignalDuringEOFDrain |
| A8 | grace expiry does not cancel | GraceExpiry, SignalAfterEOF, SignalDuringEOFDrain, Subprocess_GracePeriod |
| A9 | second signal ignored | SignalDuringEOFDrain |
| A10 | a signal during the natural drain starts a second Close | SignalAfterEOF, SignalDuringEOFDrain |
| A11 | SIGTERM exits 130 | ExitCode and every SIGTERM variant |
| A12 | failures decide the status before the signal | ExitCode, FirstSignalStopsInput, DefensiveClientClosed, SignalAfterEOF, E2E_SignalHealthyReceiver, two subprocess tests |
| A13 | no drain cause | GraceExpiry, GraceZero, SignalAfterEOF, SignalDuringEOFDrain, Subprocess_GracePeriod |
| A14 | an interrupted drain reported as completed | the same five |
| A15 | the natural drain has a deadline | E2E_EOFDrainNoDeadline and five more |
| A16+A17 | events received and credits granted after the signal (together) | NoLineCommittedAfterSignal |
| R1 | the grace period not passed to the loop | Subprocess_GracePeriod, Subprocess_SignalHealthyReceiver |
| R2 | only SIGINT handled | Subprocess_GracePeriod, Subprocess_SignalHealthyReceiver |
| P1 | the summary names SIGTERM "SIGINT" | Render_Summary and every SIGTERM variant |
| P2 | the summary omits the cause | Render_Summary and five more |

**Not counted:**
- **Equivalent alone (A3, A16, A17, A18, A19):** keeping pending after the signal, the events case or credit grants without `!stopping`, not releasing the reader, ticks after the signal. §4.13 layers these guards, and each alone is redundant: the others, and the tick's own stopping check, keep any line from being committed or sent after the signal. The pair where the real bug lies, A16+A17 (a line committed after the signal would be counted nowhere), was a survivor until `TestLoop_NoLineCommittedAfterSignal`. The first version of that test let `Close` return at once, so `Run` ended before the late line arrived. It now keeps the drain running.
- **For ticket 17 (A20):** not draining queued signals at `finish`. It only matters when a signal is queued at the moment `Close` returns. Then `finish` must still record the first signal, so the exit status is 130 or 143, not 0 or 1. No ticket-16 criterion covers that case. It is EXE-X4 and EXE-G3 (the first signal decides the status in every outcome mix), and it is noted in ticket 17.

**Review** (standards and spec axes). Fixed:
- one `assertStderrLines` for both loop harnesses, and `assertExit` instead of nine copies;
- `takeSignal` used by `runTick` and `finish`;
- each signal's summary name passed through `eachSignal`;
- `signals` renamed `signalCount`;
- the fake's unused `closeErr` removed;
- the E2E tests moved into `e2e_test.go`, and `TestLoop_InvalidEncodingCountedExit1` beside the other `runReported` tests;
- doc comments, "receiver" for "server", and a 200 ms receiver so the S3 test's pending lines don't depend on timing.

Kept:
- the signal switches in `ExitCode` and the summary, which sit in different packages, and `report` can't import `app`;
- `Interrupted` plus `Cause`, which is the spec's `Snapshot`;
- the 32 repetitions, because a `select`'s choice can't be controlled and the mutation check showed one run misses the bug.

The spec review found no deviation. Its notes:
- S3's E2E test sends only SIGINT; the subprocess test covers SIGTERM.
- The tick loop's extra stopping guard is harmless.
- The cause is filtered to the two sentinels, the only two there are.
- S5's `ErrClosed` comes before the signal, because the loop makes no `Notify` after stopping.

**2026-11-29: CI green; ticket completed.**
- Commit on origin/main: `a71ff61`, "Shut down gracefully on the first SIGINT or SIGTERM (ticket 16)".
- GitHub Actions run #26 (attempt 1) for `a71ff61`: https://github.com/ota-fayz/refurbed-notifier/actions/runs/46289119032.
- All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- Checked, 12 boxes in all:
  - all 10 acceptance criteria: EXE-F6, EXE-S1, EXE-S3, EXE-S4, EXE-S5, EXE-E5, EXE-G1, EXE-C3, EXE-E3, EXE-L4;
  - both Done-when items.
- The local verification and the mutation results above are unchanged: all 19 effective mutations caught, and the no-op control passed. A3, A16, A17, A18 and A19 are each equivalent alone (layered guards); their real-bug pair, A16+A17, is caught.
- **Mutation A20 is deferred to ticket 17.**
  - *What A20 does:* removes `finish`'s drain of queued signals. It goes unnoticed today.
  - *The race:* a SIGINT or SIGTERM can be queued on the signal channel at the instant the drain completes, when `Close` returns. If the loop's `select` takes `Close`'s result first, only `finish`'s drain can see that signal. Without the drain, the run would exit 0 or 1 instead of 130 or 143, and the summary would say `shutdown=none`.
  - *Why the tests miss it:* which of the two ready cases the `select` takes can't be controlled, and no ticket-16 criterion covers a signal arriving at drain completion.
  - *Where it belongs:* EXE-X4 and EXE-G3 (the first signal decides the status in every outcome mix). Ticket 17's Comments record this, so its tests must cover the case.
