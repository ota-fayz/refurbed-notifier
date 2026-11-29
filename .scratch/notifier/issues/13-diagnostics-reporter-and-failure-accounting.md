# 13: Diagnostics reporter and failure accounting

**What to build:** Every delivery failure is counted exactly and offered to the bounded reporter, which renders it as a bounded, escaped detail for stderr. Detail messages are best effort. The queue holds D = 2048 records with a drop-newest policy, so when it is full, further details are suppressed instead of printed, and the handler never waits on stderr. Details can also be suppressed by write errors, short writes, or the final flush window (F = 1 s). The counts are exact: details emitted + details suppressed = details offered. Stdout stays empty. The final summary is always attempted on stderr as one write after the detail queue drains, with write errors ignored. It is subject to the same best-effort I/O limits, so a closed or failing stderr can still prevent it from appearing. A closed or failing stderr changes neither outcomes nor the exit status.

**Blocked by:** 06 (Delivery failures reach the handler), 11 (Executable tracer bullet: `notify --url U < file` delivers and exits 0)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.14

## Acceptance criteria

- [x] **EXE-R1**: **Handler unaffected by stderr** (D19): with an unread stderr pipe, handler calls never wait and every request reaches the receiver. *Verified by:* Us `TestReporter_HandlerNeverWaits` (writer blocked forever; M Handle calls return; counts exact) + S `TestSubprocess_UnreadStderr` (all M requests reach the receiver)
- [x] **EXE-R3**: **No double-counting of details** (D19): details emitted + suppressed (enqueue, write and flush suppression) = failure reports offered to the reporter, each counted once. Not every detail is guaranteed to be printed. *Verified by:* U `TestReporter_DetailAccounting` (queue overflow, write errors, short writes, flush expiry)
- [x] **EXE-R4**: **Bounded and safe excerpts** (D19): long and binary payloads give bounded, escaped excerpts. *Verified by:* U `TestRender_ExcerptBoundedEscaped`
- [x] **EXE-R5**: **Stdout unused, summary always attempted** (D19, D23): stdout stays empty; the final summary is attempted on stderr in every run, including when every notification succeeded (best-effort I/O, write errors ignored). *Verified by:* S `TestSubprocess_StdoutEmptySummaryOnStderr` (all-success and failure runs)
- [x] **EXE-R6**: **Output failure does not change outcomes** (D19): a closed or failing stderr leaves outcomes and counters unchanged. *Verified by:* U `TestReporter_OutputFailureNoEffect` + S `TestSubprocess_ClosedStderr` (EPIPE)
- [x] **EXE-X5**: **Diagnostics do not change the status** (D20): stderr closed or details suppressed give the same exit status. *Verified by:* S `TestSubprocess_DiagnosticsDoNotChangeStatus`

## Done when

- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-29: implemented and verified locally; committed on main, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**Scope.** `report` now follows §4.14 for everything except the kinds and fields later tickets add:
- `Record` holds fixed-size copies (`excerpt [64]byte`, `cause [512]byte`), so a queued record never retains or aliases a message (AD10 DR1).
- `Offer` counts every record offered.
- The single writer renders each line into one reusable 1 KiB buffer and makes one `Write` per line. Before each record it checks the flush window (F = 1 s from `Snapshot.FinalizeStart`, AD10 DR6). It counts each record exactly once: emitted, write-suppressed (any error, or `n < len`), or flush-suppressed. Then it attempts the summary in one `Write`, ignoring errors.
- `Finalize` returns `Stats`. `details_suppressed` is enqueue + write + flush.
- The escaped cause is cut to ≤ 512 bytes at an escape boundary. Before, the raw cause was cut and then escaped, which could reach 2 KiB. A status code without standard text renders as `status 599`, with no trailing space.
- Left for later tickets: the TooLarge and InvalidEncoding kinds and `invalid_encoding` (14); `Snapshot.Signal`, `Interrupted`, `Cause` and the `shutdown=` and `drain=` fields (16, 17).

**SIGPIPE sink, brought forward from ticket 17 with the owner's approval.** EXE-R6 and EXE-X5 write to a pipe whose read end is closed. Without the sink, Go kills the process with SIGPIPE on the first write to fd 2, so those tests can't pass. `main.go` now installs `installSIGPIPESink()` exactly as §4.9 and DR7 specify: `signal.Notify` on a never-read 1-element channel, never stopped, before any output. The harness child calls it first, as `main` does. Ticket 17 still owns EXE-G5 and verifies it (`TestSubprocess_OtherSignalsUntouched`).

**Tests** (seams approved in §5.4: the pure render, the `Reporter` under `synctest` with scripted writers and real `Failure` values, and subprocess `notify`):

| Criterion | Test |
| --- | --- |
| EXE-R1 | `TestReporter_HandlerNeverWaits`: the writer goroutine is blocked forever in its first `Write`. 16 goroutines make 16 032 more `Handle` calls, and every one returns with no fake time passing. The counts are exact (Cat1 5 345, Cat2 5 344, not attempted 5 344). After release: offered 16 033, emitted 2 049 (the one being written plus the 2 048 queued), enqueue-suppressed 13 984. `TestSubprocess_UnreadStderr`: stderr is a pipe nobody reads and the receiver answers 500. Each of 5 000 lines reaches the receiver exactly once while stderr is unread. Once it is read, the child exits 1, and the summary has `failed_status=5000`, `delivered=0` and `details_suppressed` > 0. |
| EXE-R3 | `TestReporter_DetailAccounting`, with exact `Stats` and the summary's `details_suppressed` in each case. **Queue overflow:** 2 549 offered, 2 049 emitted, 500 suppressed, and the newest are the ones dropped. **Write errors:** both `(0, err)` and `(len, err)`. **Short writes:** `n < len` with no error. **Flush expiry:** 250 ms writes; with F counted from now, 4 emitted and 6 flush-suppressed (no write begins at exactly 1 s); from a FinalizeStart 500 ms earlier, 2 and 8. The summary is still written, and `Finalize` takes exactly the detail writes already begun plus the summary write. |
| EXE-R4 | `TestRender_ExcerptBoundedEscaped`: exact lines for every kind. Exactly 64 bytes isn't truncated; 65 bytes gets `...`; 100 000 bytes of 0xff gives 64 escapes. `"`, `\`, control bytes, DEL and UTF-8 are escaped. The library prefix is dropped from transport causes. A 600-byte binary cause is cut to 509 bytes, before a half escape. The worst case of every kind stays ≤ 1 KiB, and the record doesn't alias the message. |
| EXE-R5 | `TestSubprocess_StdoutEmptySummaryOnStderr`: with 20 lines all 200, exit 0, stdout empty, and stderr is exactly the summary. With all 503, exit 1, stdout empty, 20 status-503 detail lines, then the summary. |
| EXE-R6 | `TestReporter_OutputFailureNoEffect`: with a broken pipe (EPIPE), a closed file and an EIO writer, the delivery counts and offered total match a working stderr, and only emitted becomes write-suppressed. `TestSubprocess_ClosedStderr`: stderr's read end is closed. The child isn't killed, exits by itself with the same status (0 when all succeed, 1 when all fail), and every line reaches the receiver once. |
| EXE-X5 | `TestSubprocess_DiagnosticsDoNotChangeStatus`: in both the all-succeed and all-fail scenarios, a working stderr, a closed one, and one left unread until every request arrived (details suppressed) all give the same exit status. |

**Harness:**
- `startChild` takes options, the only one being `withStderr(f)` for a pipe nobody reads or one with a closed read end. `newStatusCollector` answers with a fixed status and counts requests.
- `unreadStderr` waits for its copy to finish, because `cmd.Wait` doesn't wait for one from an `*os.File` stderr.
- `realFailures` gets one `Failure` of each kind from a real client against `httptest`, in real time, outside any bubble: a 500; a closed listener; and a queued message left by a cancelled `Close` while the receiver hangs. The values are plain data and can be reused.

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build;
- `go test ./...`;
- `-race` × 3;
- 20 repeated runs;
- the report tests 50 times, and 20 times under `-race`;
- the four ticket-13 subprocess tests 10 times;
- LANG-1/2/3.

**Mutation check** (Go 1.26.11, temporary edits to `report.go` and `main.go`, all restored, all `./cmd/notify/...` tests). All 18 real mutations were caught, and the no-op control passed.

| # | Mutation | Caught by |
| --- | --- | --- |
| 1 | `Offer` blocks when the queue is full | DetailAccounting, UnreadStderr, DiagnosticsDoNotChangeStatus |
| 2 | `Offer` doesn't count offered | all three reporter tests |
| 3 | a short write counted as emitted | DetailAccounting (short writes) |
| 4 | a write error with `n == len` counted as emitted | DetailAccounting (write errors) |
| 5 | a detail write may begin at exactly F | DetailAccounting (both flush cases) |
| 6 | F counted from when the snapshot arrives, not `FinalizeStart` | DetailAccounting (both flush cases) |
| 7 | no flush window | DetailAccounting (both flush cases) |
| 8 | no summary after a write error | DetailAccounting (write errors, short writes) |
| 9 | `details_suppressed` leaves out flush suppression | DetailAccounting (both flush cases) |
| 10 | a full queue drops the oldest record | DetailAccounting (overflow), HandlerNeverWaits |
| 11 | the escaped cause is not cut | Render (cause cut, 1 KiB bound) |
| 12 | the cause is cut in the middle of an escape | Render (cause cut) |
| 13 | a 64-byte message is marked truncated | Render |
| 14 | `"` not escaped | Render |
| 15 | DEL and high bytes not escaped | Render |
| 16 | the writer stops at the first write error | DetailAccounting, OutputFailureNoEffect |
| 17 | no SIGPIPE sink | ClosedStderr, DiagnosticsDoNotChangeStatus (the child ends by SIGPIPE) |
| 18 | transport causes keep the `notifier: ` prefix | Render |

The first run had one survivor, #4: every failing writer returned `n = 0`. The write-errors case now also returns `(len(p), err)`, which `io.Writer` allows.

**Review** (standards and spec axes). Fixed:
- the harness child installs the sink before any output, harness errors included (ADR-0011, DR7);
- glossary: "message" rather than "payload" in new comments and test names;
- `TestReporter_OutputFailureNoEffect` runs in fake time, so a slow machine can't push details past F;
- the per-category counts in HandlerNeverWaits are now exact;
- the unread-stderr tests wait for the copy before reading the summary;
- the scripted writer is now `scriptedStderr`, so it isn't confused with the writer goroutine;
- `started` takes any `io.Writer`;
- the repeated child setup became `startLines`;
- the status-without-text rendering has a test.

Kept: the `childOption` variadic, which leaves the existing `startChild` callers unchanged.

**Open documentation question, for the owner** (no code impact; resolved 2026-11-29, see below). AD10 DR5 steps 3–4 and ADR-0010 close the detail channel and *then* hand over the final snapshot. Spec §4.14 `Finalize` sends the snapshot first (`final <- s`, then `close(ch)`). The code has followed §4.14 since ticket 11. Both orders are safe: the writer either finds the snapshot already waiting when `ch` closes, or blocks until it arrives. One of the documents should be brought in line with the other. I haven't edited either.

**2026-11-29: finalisation order resolved by the owner (documentation only).** The adopted order is the one the implementation and spec §4.14 use:
1. the writer gets the final snapshot;
2. the detail queue is closed;
3. the writer drains every remaining record;
4. the writer writes the summary as the last stderr line;
5. `Finalize` returns the final counters.

`docs/architecture.md` (AD10 DR5) and ADR-0010 each gained a dated clarification saying so. Their original decision text stays as history. The clarification explains why the two orders are equivalent under the reporter lifecycle: the producers have stopped, the writer drains everything before the summary either way, and F is measured from `FinalizeStart`. No reporter code changed. The summary being the last line is proven by `TestSubprocess_StdoutEmptySummaryOnStderr` (exactly the details, then the summary as the final line) and by `assertSummary` in every `TestReporter_DetailAccounting` case (the last write is the summary, including after flush suppression).

**2026-11-29: lingering test processes investigated and fixed (test harness only; no production change).**
- **What they were:** two child processes of the library's LIB-X1 test (`TestHandlerPanic_TerminatesProcess`, `NOTIFIER_PANIC_CHILD=1`), PIDs 17414 and 17639. Both ran from this repository with PPID 1 and had been idle since 2026-11-28 at 19:34 and 19:39. They were terminated by exact PID after those checks; no other process was touched.
- **Why they survived:** both came from ticket 10's mutation check of "handler panic recovered". With the panic recovered, the child waits forever after `NOTIFY_RETURNED`. At the time the parent started it with an unbounded `exec.Command`. When `go test`'s `-timeout` ended the parent, nothing killed the child. The 30 s `CommandContext` bound was added minutes later, but it only works while the parent is alive. A parent killed earlier (a shorter `-timeout`, Ctrl-C, a signal) still left the child running: reproduced with the same mutant and `-timeout 5s`.
- **Fix:** the panic child now ends itself. If the handler's panic hasn't ended the process within its lifetime (20 s, passed by the parent, which still bounds it at 30 s), it exits with status 4. The regression test `TestPanicChild_EndsItselfIfThePanicDoesNot` runs the child with a handler that returns, as a recovered panic would, and a 200 ms lifetime. It failed before the fix (still alive after 10 s, killed by the parent's bound) and passes after it. LIB-X1 still catches the recovered-panic mutant, which now fails with "exit status 4, want exit status 2".
- **The `cmd/notify` harness:**
  - Its children are killed by `t.Cleanup` when a test ends or fails.
  - When their parent dies instead, they end by themselves: stdin reaches EOF, writes to stdout and stderr fail with EPIPE because of the sink, and the receiver is gone.
  - Checked by killing the parent of the unread-stderr tests with `-timeout 1s`: the child left behind had exited 15 s later.
- **After the fix, no test child remains** after normal runs, after a parent killed at 5 s (its child ended within the 20 s lifetime), or after the full verification on both Go versions.
- **Verification after these changes** (Go 1.26.11 and 1.27.4): gofmt, vet, build, `go test ./...`, `-race` × 3, 20 repeated runs, the report tests 50 times (20 under `-race`), the ticket-13 subprocess tests 10 times, and LANG-1/2/3 all pass. The 18 mutation results and the no-op control above are unchanged, because `report.go` and `main.go` didn't change.

**2026-11-29: CI green; ticket completed.**
- Commits on origin/main, pushed together:
  - `da10856`, "Bound and account for diagnostics; absorb SIGPIPE (ticket 13)": the implementation and tests;
  - `c5a84f6`, "Docs: adopt the snapshot-then-close finalisation order (AD10 DR5, ADR-0010)": documentation only;
  - `7e479d9`, "Bound the handler-panic child's own lifetime so it can't outlive its parent": test harness only.
- GitHub Actions run #20 (attempt 1) for `7e479d9`, the head of the push, which covers all three commits (`da10856` and `c5a84f6` have no separate run): https://github.com/ota-fayz/refurbed-notifier/actions/runs/46272796456.
- All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- Checked, 8 boxes in all:
  - all 6 acceptance criteria: EXE-R1, EXE-R3, EXE-R4, EXE-R5, EXE-R6, EXE-X5;
  - both Done-when items.
- **Reporter finalisation:** the order clarified above stands. The writer gets the final snapshot, the detail queue is closed, the writer drains every remaining record and writes the summary as the last stderr line, then `Finalize` returns the counters. The order is recorded in `docs/architecture.md` (AD10 DR5) and ADR-0010 as dated clarifications that keep the original text as history (`c5a84f6`). The reporter code didn't change.
- **Panic subprocess cleanup:** the fix above stands. The LIB-X1 panic child exits with status 4 by itself if the handler's panic hasn't ended it within its 20 s lifetime, so it can't outlive a parent that has been killed. `TestPanicChild_EndsItselfIfThePanicDoesNot` guards this (`7e479d9`), and it passed in CI on all four jobs.
- The local verification and the mutation results above are unchanged: all 18 real mutations caught (including the first-run survivor #4, a write error with `n == len`), and the no-op control passed. The SIGPIPE sink brought forward from ticket 17 stays in place; ticket 17 still owns EXE-G5.
