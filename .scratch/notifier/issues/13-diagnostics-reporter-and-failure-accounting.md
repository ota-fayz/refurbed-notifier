# 13: Diagnostics reporter and failure accounting

**What to build:** Every delivery failure is counted exactly and offered to the bounded reporter, which renders it as a bounded, escaped detail for stderr. Detail messages are best effort. The queue holds D = 2048 records with a drop-newest policy, so when it is full, further details are suppressed instead of printed, and the handler never waits on stderr. Details can also be suppressed by write errors, short writes, or the final flush window (F = 1 s). The counts are exact: details emitted + details suppressed = details offered. Stdout stays empty. The final summary is always attempted on stderr as one write after the detail queue drains, with write errors ignored. It is subject to the same best-effort I/O limits, so a closed or failing stderr can still prevent it from appearing. A closed or failing stderr changes neither outcomes nor the exit status.

**Blocked by:** 06 (Delivery failures reach the handler), 11 (Executable tracer bullet: `notify --url U < file` delivers and exits 0)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.14

## Acceptance criteria

- [ ] **EXE-R1**: **Handler unaffected by stderr** (D19): with an unread stderr pipe, handler calls never wait and every request reaches the receiver. *Verified by:* Us `TestReporter_HandlerNeverWaits` (writer blocked forever; M Handle calls return; counts exact) + S `TestSubprocess_UnreadStderr` (all M requests reach the receiver)
- [ ] **EXE-R3**: **No double-counting of details** (D19): details emitted + suppressed (enqueue, write and flush suppression) = failure reports offered to the reporter, each counted once. Not every detail is guaranteed to be printed. *Verified by:* U `TestReporter_DetailAccounting` (queue overflow, write errors, short writes, flush expiry)
- [ ] **EXE-R4**: **Bounded and safe excerpts** (D19): long and binary payloads give bounded, escaped excerpts. *Verified by:* U `TestRender_ExcerptBoundedEscaped`
- [ ] **EXE-R5**: **Stdout unused, summary always attempted** (D19, D23): stdout stays empty; the final summary is attempted on stderr in every run, including when every notification succeeded (best-effort I/O, write errors ignored). *Verified by:* S `TestSubprocess_StdoutEmptySummaryOnStderr` (all-success and failure runs)
- [ ] **EXE-R6**: **Output failure does not change outcomes** (D19): a closed or failing stderr leaves outcomes and counters unchanged. *Verified by:* U `TestReporter_OutputFailureNoEffect` + S `TestSubprocess_ClosedStderr` (EPIPE)
- [ ] **EXE-X5**: **Diagnostics do not change the status** (D20): stderr closed or details suppressed give the same exit status. *Verified by:* S `TestSubprocess_DiagnosticsDoNotChangeStatus`

## Done when

- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
