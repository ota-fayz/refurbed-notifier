# 17: Signal escalation, SIGPIPE and exit-code precedence

**What to build:** A second shutdown signal interrupts the drain at once, whatever mix of SIGINT and SIGTERM, and a third does nothing. The first signal decides the exit code (130 or 143) over every outcome mix. An idle open stdin pipe never blocks shutdown (D28). SIGPIPE is absorbed while other signals keep Go's default behaviour. The end-to-end exact-accounting scenario passes.

**Blocked by:** 16 (Graceful shutdown on the first signal)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.9, §4.13, §4.14, §5.4

## Acceptance criteria

- [ ] **EXE-S2**: **Second SIGINT** (D18): interrupts at once, well before G; a third has no further effect. *Verified by:* Us `TestLoop_SecondSignalEscalates` + S
- [ ] **EXE-S6**: **Idle pipe does not block shutdown** (D28): with a pipe writer that stays open and silent, SIGINT and SIGTERM still exit 130 and 143. *Verified by:* S `TestSubprocess_IdlePipeDoesNotBlockShutdown` (SIGINT and SIGTERM; `COMMITTED k` sync; exit 130/143; not_submitted = k)
- [ ] **EXE-G2**: **Mixed escalation** (D24): SIGINT then SIGTERM and SIGTERM then SIGINT each escalate; a third signal does nothing. *Verified by:* S `TestSubprocess_MixedEscalation` (4 sequences + third signal)
- [ ] **EXE-G3**: **First signal decides the status** (D24): SIGINT then SIGTERM exits 130; SIGTERM then SIGINT exits 143. *Verified by:* S `TestSubprocess_FirstSignalDecidesStatus`
- [ ] **EXE-G5**: **Other signals untouched, except SIGPIPE** (D24 amended, AD10 DR7): only SIGINT and SIGTERM shut down; SIGPIPE is absorbed. *Verified by:* S `TestSubprocess_OtherSignalsUntouched` (SIGQUIT → exit 2 with goroutine dump; SIGHUP → terminated by signal; SIGPIPE → no shutdown, exit unchanged)
- [ ] **EXE-X4**: **Signal exit codes take precedence** (D20, D24): one SIGINT gives 130 and one SIGTERM gives 143 in every outcome mix. *Verified by:* S `TestSubprocess_SignalExitPrecedence` (a–d × INT/TERM)
- [ ] **EXE-R2**: **Exact accounting** (D19): mixed scenarios (2xx, non-2xx, timeout, too large, SIGINT with pending, read error) give exact counters. *Verified by:* E `TestE2E_ExactAccounting` (2xx, 500, timeout, too-large, SIGINT with pending, read error)

## Done when

- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.

## Comments

**2026-11-29: the SIGPIPE sink is already installed (ticket 13).** With the owner's approval, ticket 13 brought `installSIGPIPESink()` forward into `main.go`, exactly as §4.9 and AD10 DR7 specify, because its EPIPE subprocess tests (EXE-R6, EXE-X5) need it. The subprocess harness child calls it first, as `main` does. This ticket still owns EXE-G5 and must verify it with `TestSubprocess_OtherSignalsUntouched`, the SIGPIPE case included. No criterion or box changed.

**2026-11-29: the signal state machine is already in place (ticket 16).** With the owner's approval, ticket 16 implemented all of §4.13's `onSignal` and `finish`, and `ExitCode(first, failures)`, with tests only for its own criteria:
- the second signal cancels with "second signal";
- the third and later are ignored;
- `finish` drains queued signals, which then only record the first type;
- 130 and 143 take precedence over any failure.

This ticket's tests run against that code. One gap from ticket 16's mutation check belongs here: removing `finish`'s drain of queued signals goes unnoticed today. It only matters when a signal is queued as `Close` returns, and EXE-X4 / EXE-G3 should cover that case: the first signal must still decide the status. No criterion or box changed.
