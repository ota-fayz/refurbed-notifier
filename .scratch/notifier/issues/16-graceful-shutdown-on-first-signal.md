# 16: Graceful shutdown on the first signal

**What to build:** On the first SIGINT or SIGTERM, the executable stops admitting input and calling Notify, then gives the library's drain the grace period G before interrupting. This also holds when the signal arrives after EOF or during the natural drain, and with grace 0 the first signal interrupts at once. Without a signal, the EOF drain has no deadline. A defensive client-closed result is counted, never retried.

**Blocked by:** 09 (Shutdown under deadlines), 14 (Bounded input handling), 15 (CLI flags, validation and credential redaction)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.9, §4.13, §4.14

## Acceptance criteria

- [ ] **EXE-F6**: **First shutdown signal** (D18, D24, D28): no further line is admitted to pending and no further Notify is made. *Verified by:* Us `TestLoop_FirstSignalStopsInput` (reader blocked on handoff and in Read; no Notify after)
- [ ] **EXE-S1**: **Grace period** (D18): after one SIGINT, the drain is interrupted at about G. *Verified by:* Us `TestLoop_GraceExpiry` + S `TestSubprocess_GracePeriod`
- [ ] **EXE-S3**: **Healthy receiver** (D18): with enough grace, one SIGINT lets every admitted message be delivered. *Verified by:* E `TestE2E_SignalHealthyReceiver` + S
- [ ] **EXE-S4**: **SIGINT during the EOF drain** (D18): bounds the remaining drain by G; a second interrupts at once. *Verified by:* Us `TestLoop_SignalDuringEOFDrain`
- [ ] **EXE-S5**: **Defensive client-closed** (D18): a closed error during shutdown counts the line as not submitted, never retried. *Verified by:* Us `TestLoop_DefensiveClientClosed`
- [ ] **EXE-E5**: **Signal after EOF** (D17, D18): a signal while lines are pending or the drain runs switches to the grace-bounded shutdown. *Verified by:* Us `TestLoop_SignalAfterEOF` (pending → not submitted; drain → grace)
- [ ] **EXE-G1**: **SIGTERM is graceful** (D24): EXE-F6 and EXE-S1 to S5 pass with SIGTERM in place of SIGINT. *Verified by:* Us (signal-parameterised variants of F6, S1–S5) + S 143
- [ ] **EXE-C3**: **Grace-period flag** (D23): `0` is accepted and the first SIGINT interrupts at once; negative gives exit 2. *Verified by:* U `TestCLI_GracePeriod` + Us `TestLoop_GraceZero`
- [ ] **EXE-E3**: **EOF drain has no deadline** (D17): after EOF, the program waits for every admitted attempt to time out and be reported. *Verified by:* E `TestE2E_EOFDrainNoDeadline` (hanging receiver, `--timeout` 200 ms)
- [ ] **EXE-L4**: **Invalid UTF-8** (D21): reported as invalid encoding with an escaped excerpt, not submitted, counted, exit 1 (or 130 with SIGINT). *Verified by:* U `TestLineReader_InvalidUTF8` + Us `TestLoop_InvalidEncodingCountedExit1` + S (exit 130 with SIGINT)

## Done when

- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
