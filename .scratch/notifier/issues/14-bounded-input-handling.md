# 14: Bounded input handling

**What to build:** stdin of any shape is handled within bounds. Lines at the size boundary are submitted; overlong lines are reported as too large and skipped with reading continuing; invalid UTF-8 is classified once. A stdin read error is reported and counted, buffered lines still drain, and a partial line is discarded and flagged (`PartialLineDiscarded`). The reader runs continuously under the read-credit protocol, so pending input stays within its budget P. Each failure kind on its own leads to exit 1.

**Blocked by:** 12 (Tick semantics and queue-full retention), 13 (Diagnostics reporter and failure accounting)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.11, §4.13, §4.14, §5.10

**Note:** Invalid-UTF-8 detection is implemented here. EXE-L4 is closed by ticket 16, because its exit-130 case needs signal handling.

## Acceptance criteria

- [ ] **EXE-L1**: **Size boundary** (D21): a line of exactly S bytes is submitted; S+1 is reported as too large. *Verified by:* U `TestLineReader_SizeBoundary`
- [ ] **EXE-L2**: **Reading continues after an overlong line** (D21): memory stays bounded and later lines are still processed. *Verified by:* U `TestLineReader_OverlongContinues` (1 GiB generator; `TotalAlloc` delta < 4·(S + R)) + U `TestLineReader_AssemblyCapacityBound` (§5.10)
- [ ] **EXE-L3**: **Overlong final line** (D21): an overlong line ending at EOF without LF is reported, then natural completion follows. *Verified by:* U `TestLineReader_OverlongFinal` + Us `TestLoop_OverlongFinalThenCompletion`
- [ ] **EXE-L5**: **Single classification** (D21): an overlong line containing invalid UTF-8 counts only as too large. *Verified by:* U `TestLineReader_OverlongInvalidIsTooLargeOnly`
- [ ] **EXE-B1**: **Continuous reading** (D15): stdin is read independently of ticks; a pipe writer keeps making progress. *Verified by:* Us `TestLoop_ContinuousReading` (`io.Pipe` writer progresses under a long I)
- [ ] **EXE-B2**: **Bounded pending input** (D15, AD7): with an endless fast stream and a stalled library, pending input stays within its budget. *Verified by:* Us `TestLoop_BoundedPendingInput` (empty, 100 B, and max-S lines; writer durably blocked)
- [ ] **EXE-E4**: **Read error** (D17): a non-EOF stdin error is reported and counted once; buffered lines still drain; a partial line is discarded and flagged. *Verified by:* Us `TestLoop_ReadErrorDrainsBuffered` (`iotest.ErrReader` after complete lines: all submitted and drained, `read_errors=1`) + U `TestLineReader_ReadErrorDiscardsPartialLine` (`"a\nbc"` + error → `a`, then ReadError{PartialLineDiscarded: true}; also mid-overlong; also error right after LF → `false`)
- [ ] **EXE-A4**: **Too large is reported and skipped** (D16): an escaped, truncated detail is written and processing continues. *Verified by:* U (reader path) + Us `TestLoop_LibraryTooLargeSkippedContinues` (defensive path) + S exit 1
- [ ] **EXE-X2**: **Exit 1** (D20, D21): non-2xx, timeout, too large, invalid UTF-8 and read error each give exit 1 on their own. *Verified by:* S `TestSubprocess_Exit1Cases` (non-2xx, timeout, too large, invalid UTF-8, read error via a closed-fd trick or a child-side faulty reader marker)

## Done when

- [ ] `TestLineReader_AssemblyCapacityBound` and `TestLineReader_ReadErrorDiscardsPartialLine` pass (§5.10).
- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
