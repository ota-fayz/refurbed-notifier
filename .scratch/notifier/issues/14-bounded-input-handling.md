# 14: Bounded input handling

**What to build:** stdin of any shape is handled within bounds. Lines at the size boundary are submitted; overlong lines are reported as too large and skipped with reading continuing; invalid UTF-8 is classified once. A stdin read error is reported and counted, buffered lines still drain, and a partial line is discarded and flagged (`PartialLineDiscarded`). The reader runs continuously under the read-credit protocol, so pending input stays within its budget P. Each failure kind on its own leads to exit 1.

**Blocked by:** 12 (Tick semantics and queue-full retention), 13 (Diagnostics reporter and failure accounting)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.11, §4.13, §4.14, §5.10

**Note:** Invalid-UTF-8 detection is implemented here. EXE-L4 is closed by ticket 16, because its exit-130 case needs signal handling.

## Acceptance criteria

- [x] **EXE-L1**: **Size boundary** (D21): a line of exactly S bytes is submitted; S+1 is reported as too large. *Verified by:* U `TestLineReader_SizeBoundary`
- [x] **EXE-L2**: **Reading continues after an overlong line** (D21): memory stays bounded and later lines are still processed. *Verified by:* U `TestLineReader_OverlongContinues` (1 GiB generator; `TotalAlloc` delta < 4·(S + R)) + U `TestLineReader_AssemblyCapacityBound` (§5.10)
- [x] **EXE-L3**: **Overlong final line** (D21): an overlong line ending at EOF without LF is reported, then natural completion follows. *Verified by:* U `TestLineReader_OverlongFinal` + Us `TestLoop_OverlongFinalThenCompletion`
- [x] **EXE-L5**: **Single classification** (D21): an overlong line containing invalid UTF-8 counts only as too large. *Verified by:* U `TestLineReader_OverlongInvalidIsTooLargeOnly`
- [x] **EXE-B1**: **Continuous reading** (D15): stdin is read independently of ticks; a pipe writer keeps making progress. *Verified by:* Us `TestLoop_ContinuousReading` (`io.Pipe` writer progresses under a long I)
- [x] **EXE-B2**: **Bounded pending input** (D15, AD7): with an endless fast stream and a stalled library, pending input stays within its budget. *Verified by:* Us `TestLoop_BoundedPendingInput` (empty, 100 B, and max-S lines; writer durably blocked)
- [x] **EXE-E4**: **Read error** (D17): a non-EOF stdin error is reported and counted once; buffered lines still drain; a partial line is discarded and flagged. *Verified by:* Us `TestLoop_ReadErrorDrainsBuffered` (`iotest.ErrReader` after complete lines: all submitted and drained, `read_errors=1`) + U `TestLineReader_ReadErrorDiscardsPartialLine` (`"a\nbc"` + error → `a`, then ReadError{PartialLineDiscarded: true}; also mid-overlong; also error right after LF → `false`)
- [x] **EXE-A4**: **Too large is reported and skipped** (D16): an escaped, truncated detail is written and processing continues. *Verified by:* U (reader path) + Us `TestLoop_LibraryTooLargeSkippedContinues` (defensive path) + S exit 1
- [x] **EXE-X2**: **Exit 1** (D20, D21): non-2xx, timeout, too large, invalid UTF-8 and read error each give exit 1 on their own. *Verified by:* S `TestSubprocess_Exit1Cases` (non-2xx, timeout, too large, invalid UTF-8, read error via a closed-fd trick or a child-side faulty reader marker)

## Done when

- [x] `TestLineReader_AssemblyCapacityBound` and `TestLineReader_ReadErrorDiscardsPartialLine` pass (§5.10).
- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-29: implemented and verified locally; committed on main, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**Decisions by the owner (2026-11-29):**
- **Seams:** the four approved in §5.2:
  - the pure `input.LineReader`, with `AssemblyCap()` exposed only through `export_test.go` (SD13);
  - `app.Run` under `synctest` with the scripted fake `Notifier`, `io.Pipe` or `MultiReader` input, and the real `report.Reporter` writing to a buffer where the stderr text matters;
  - the pure `report` rendering;
  - subprocess `notify`.
- **`Record.Max`:** spec §4.14 renders `line too large: N bytes exceeds max S`, but its `Record` has no field that carries S, and `report.New(w)` doesn't know S. A new `Max int` field carries it, set by the loop from `Deps.MaxLine`. `New`'s signature is unchanged.
- **EXE-X2's timeout case** uses the library's default 5 s request timeout against a receiver that never answers, because `--timeout` belongs to ticket 15. That subtest takes about 5 s and runs in parallel with the others.
- **EXE-X2's read-error case** makes a directory the child's stdin, so the real `os.Stdin.Read` fails with `read /dev/stdin: is a directory` (EISDIR, on macOS and Linux). It needs no new harness hook and no production change.

**Scope:**
- **`input`** now follows §4.11:
  - A line is measured after its CRLF is stripped: S bytes is a line, S + 1 is too large.
  - Once a line would pass S + 1 stored bytes, it enters discard mode. Bytes are counted but not stored until LF or EOF, while the excerpt fills to its first 64 content bytes. The too-large `Length` is the content bytes, without the CR of a CRLF; at EOF a trailing CR is content.
  - The assembly buffer grows only by an explicit `make` with capacity `min(max(2·cap, need), S + 1)`, never by `append`; the first allocation is `min(4096, S + 1)` (SD13).
  - A line within S that isn't valid UTF-8 is `KindInvalidEncoding`, with the offset of its first invalid byte. Size is checked first, so an overlong line is only too large (L5).
  - A read error in the middle of an overlong line sets `PartialLineDiscarded`.
- **`app`** now follows §4.13 for the budget and the commit point:
  - P = max(1 MiB, S + 64). A credit is granted only when P has room for S + 64, which the credit reserves until its event is committed. A committed line costs its length + 64, and every line that leaves pending releases that cost.
  - Too-large and invalid-encoding events are counted and offered as records.
  - The defensive `ErrMessageTooLarge` branch now offers a too-large record, which ticket 12 deferred here.
  - `invalidEncoding` counts as a failure and goes into the snapshot.
- **`report`:** the `TooLarge` and `InvalidEncoding` kinds, `Record.Max` and `Record.Offset`, `Snapshot.InvalidEncoding`, and the summary's real `invalid_encoding`.
- **Left for later tickets:** EXE-L4's own tests and the exit-130 case (16); `stopping`, signals, and the `shutdown=` and `drain=` fields (16, 17).

**Tests:**

| Criterion | Test |
| --- | --- |
| EXE-L1 | `TestLineReader_SizeBoundary`. S = 8: S bytes is a line; S + 1 is too large (with LF, CRLF and at EOF); S + CRLF is a line; S + a CR at EOF is too large (the CR is content); the next line is still read. The excerpt is the first 64 bytes, both when discarded (S = 100) and when S + 1 bytes are assembled (S = 115). Each case runs whole, one byte per Read, and half per Read. |
| EXE-L2 | `TestLineReader_OverlongContinues`: a 1 GiB line from an allocation-free generator, then `after`. The result is exactly one too-large event (length 2³⁰, 64-byte excerpt), then `after`; the `TotalAlloc` delta is < 4·(S + R) with S = 4096 and R = 64 KiB. `TestLineReader_AssemblyCapacityBound` (§5.10): S ∈ {1, 2, 63, 64, 4095, 4096, 4097, 65 535, 65 536, 100 003} × the seven inputs × the three readers. After every `Next`, `AssemblyCap() ≤ S + 1`, and every line has `cap == len`. |
| EXE-L3 | `TestLineReader_OverlongFinal`: `ok`, then 3S bytes at EOF without LF, which is too large (3S + 1 with a trailing CR, which is content). `TestLoop_OverlongFinalThenCompletion`: `ok` is submitted at I. Close is called once, at I. The detail line is `line too large: 48 bytes exceeds max 16; excerpt "…"`, the summary has `delivered=1 too_large=1`, and the exit is 1. |
| EXE-L5 | `TestLineReader_OverlongInvalidIsTooLargeOnly`. Control: `ab\xffcd` within S is invalid encoding at offset 2. S + 1 bytes, a discarded line, invalid bytes after byte S, and an overlong line at EOF are each too large only, never invalid encoding. |
| EXE-B1 | `TestLoop_ContinuousReading`: I = 1 h. 1000 separate pipe writes all return, and all 1000 lines are committed, with no fake time passing and no Notify call. After EOF all 1000 are admitted. |
| EXE-B2 | `TestLoop_BoundedPendingInput`: empty lines, 100-byte lines and lines of S = 1024 bytes, plus lines of S = 2 MiB (P = S + 64). An endless writer runs against a library that refuses every line. The committed lines cost ≤ P, and reading stops only when one more line of S bytes would not fit. The writer is durably blocked, ahead of the committed lines by at most the 64 KiB read-ahead and the one held event. Once the library accepts again, every written line is admitted, which shows the budget is released. |
| EXE-E4 | `TestLoop_ReadErrorDrainsBuffered`: `a\nb\nc\n`, then an `iotest.ErrReader`, with the library taking two per tick. a and b go at I and c at 2I. Close is called once, at 2I. The single detail line is `stdin read error: …`, the summary has `delivered=3 read_errors=1`, and the exit is 1. `TestLineReader_ReadErrorDiscardsPartialLine`: `a\nbc`, the middle of an overlong line, right after an LF, and before any input, each with the error after the data and with it. The result is `a`, then a read error with `PartialLineDiscarded` true, true, false and false; there is never a line or a too-large event. |
| EXE-A4 | The reader path is covered by EXE-L1 to L3. `TestLoop_LibraryTooLargeSkippedContinues`: the library refuses one 74-byte line as too large. It is called once, never again; the tick goes on to `c`; the detail line has `big\x09`, a 64-byte excerpt and `...`; the summary has `delivered=2 too_large=1`; and the exit is 1. The subprocess exit 1 is covered by EXE-X2. |
| EXE-X2 | `TestSubprocess_Exit1Cases`, with five parallel cases: 503, a timeout (default 5 s), a too-large line (65 537 bytes), invalid UTF-8, and a read error (a directory as stdin). Each case gets exit 1, and its counter is 1 while every other failure counter is 0. Its detail line is on stderr, and every other line is delivered. |

`TestRender_ExcerptBoundedEscaped` also has the too-large and invalid-encoding lines, exactly, with and without the `...` cut. Its 1 KiB worst case includes both new kinds. `TestRender_Summary` checks the summary line exactly, `invalid_encoding` included.

**Harness:**
- `newReceiver(t, answer)` records each message and then lets `answer` respond. It reads the body first, because only then does Go's HTTP/1 server notice a client closing; without that, the hanging receiver's handler never ended. `newStatusCollector` and the new `hangingReceiver` both use it.
- The B2 test's final wait is bounded at an hour of fake time, so a budget that is never released fails at once instead of hanging the package.

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build;
- `go test ./...`;
- `-race` × 3;
- 20 repeated runs;
- the `input` and `app` tests 10 times under `-race`;
- `TestSubprocess_Exit1Cases` 5 times;
- LANG-1/2/3.

No test process was left afterwards.

**Mutation check** (Go 1.26.11, temporary edits to `linereader.go`, `app.go` and `report.go`, all restored, all `./cmd/notify/...` tests). All 31 real mutations were caught, and the no-op control passed.

| # | Mutation | Caught by |
| --- | --- | --- |
| I1 | exactly S is too large | SizeBoundary, BoundedPendingInput |
| I2 | S + 1 bytes without a CR accepted | SizeBoundary, OverlongInvalidIsTooLargeOnly |
| I3 | discard threshold S, not S + 1 | SizeBoundary |
| I4 | assembly grows with `append` | AssemblyCapacityBound |
| I5 | growth not clamped to S + 1 | AssemblyCapacityBound |
| I6 | first allocation not clamped | AssemblyCapacityBound |
| I7 | no discard mode (overlong lines stored) | SizeBoundary (and a panic) |
| I8 | excerpt not filled while discarding | OverlongContinues, OverlongFinal, SizeBoundary, OverlongFinalThenCompletion |
| I9 | overlong line at EOF dropped | OverlongFinal, OverlongInvalidIsTooLargeOnly, OverlongFinalThenCompletion |
| I10 | the CRLF's CR counted in a discarded length | SizeBoundary |
| I11 | encoding checked before size | OverlongInvalidIsTooLargeOnly |
| I12 | read error ignores a discarded partial line | ReadErrorDiscardsPartialLine |
| I13 | invalid offset always 0 | OverlongInvalidIsTooLargeOnly, Exit1Cases |
| I14 | excerpt keeps the CRLF's CR | SizeBoundary |
| I15 | too-large excerpt not bounded to 64 | SizeBoundary |
| A1 | no pending budget | BoundedPendingInput |
| A2 | P without the S + 64 floor | BoundedPendingInput (S = 2 MiB; fails at the bounded wait) |
| A3 | committed lines not charged | BoundedPendingInput |
| A4 | budget not released as lines leave | BoundedPendingInput (fails at the bounded wait) |
| A5 | a line costs only its bytes | BoundedPendingInput |
| A6 | a credit needs room for an empty line only | BoundedPendingInput |
| A7 | too large not a failure | LibraryTooLargeSkippedContinues, OverlongFinalThenCompletion, Exit1Cases |
| A8 | invalid encoding not a failure | Exit1Cases |
| A9 | invalid encoding not reported | Exit1Cases |
| A10 | snapshot omits invalid encoding | Exit1Cases |
| A11 | library too large not reported | LibraryTooLargeSkippedContinues |
| A12 | library too large retried like queue full | LibraryTooLargeSkippedContinues |
| A13 | too-large record without S | LibraryTooLargeSkippedContinues, OverlongFinalThenCompletion, Exit1Cases |
| R1 | excerpt rendered as a message | Render, LibraryTooLargeSkippedContinues, OverlongFinalThenCompletion, Exit1Cases |
| R2 | summary `invalid_encoding` fixed at 0 | Render_Summary, Exit1Cases |
| R3 | invalid offset rendered as the length | Render, Exit1Cases |

The first run had one survivor, I15: no test had a line of exactly S + 1 bytes longer than the excerpt. `SizeBoundary` now has one (S = 115). A2 and A4 were then caught only by the package's 120 s timeout; the bounded final wait makes them fail at once. I7 also hit the timeout then and now panics at once. One check is equivalent and not listed: the credit check's `− reserved` term. `reserved` is non-zero only while a credit is out, and no credit is granted then.

**Review** (standards and spec axes). Fixed:
- one `tooLargeEvent` and `excerptOf` in `input` instead of three copies;
- `keep` renamed `addToExcerpt`;
- SD13's first allocation made literal;
- the test-only `record` type renamed `event`, because GLOSSARY lists "record" under *Avoid* for a line;
- doc comments on the test helpers;
- one `newReceiver` behind both receivers;
- `text` renamed `fileInput`;
- a criterion ID on `TestRender_Summary`.

Kept:
- `pipeRun` beside `startLoop`: parameterising `startLoop` would touch every existing caller.
- The counter list kept in several places, and the `Event` → `Record` copy: both follow from the spec's types.
- The discard fields, already grouped under one comment.
- The two `excerptLimit` constants: each package owns its own bound.

**Note for the owner (no change made).** In the defensive library-too-large path, the record carries the line's own length and S. If the library ever refused a line within S, the detail would read `line too large: 74 bytes exceeds max 1024`, as the test pins. That follows §4.13 ("pop; release; `tooLarge++`; `Offer`") and the §4.14 format literally. The path can't be reached while the library's limit is the same S, which `run` ensures.

**2026-11-29: CI green; ticket completed.**
- Commit on origin/main: `a3b66bc`, "Bound stdin: size limit, discard mode, UTF-8, pending budget (ticket 14)".
- GitHub Actions run #22 (attempt 1) for `a3b66bc`: https://github.com/ota-fayz/refurbed-notifier/actions/runs/46280516405.
- All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
  
  The Ubuntu jobs confirm on Linux that a directory as stdin fails the real read with "is a directory" (EXE-X2's read-error case).
- Checked, 12 boxes in all:
  - all 9 acceptance criteria: EXE-L1, EXE-L2, EXE-L3, EXE-L5, EXE-B1, EXE-B2, EXE-E4, EXE-A4, EXE-X2;
  - all 3 Done-when items.
- **Input memory bound, verified:** `TestLineReader_OverlongContinues` reads a 1 GiB line with a `TotalAlloc` delta below 4·(S + R), where S = 4096 and R = 64 KiB. `TestLineReader_AssemblyCapacityBound` keeps `cap(acc) ≤ S + 1` after every `Next`, across all ten S values, seven inputs and three read patterns (SD13).
- **Read credits and the pending budget, verified:**
  - `TestLoop_ContinuousReading`: 1000 pipe writes complete and are committed under a 1 h interval, before any tick.
  - `TestLoop_BoundedPendingInput`:
    - The committed lines stay ≤ P = max(1 MiB, S + 64). Reading stops only when one more line of S bytes would not fit.
    - The writer is durably blocked, at most one 64 KiB read-ahead and one held event ahead of the committed lines.
    - Every line is admitted once the library accepts again.
    - It covers empty, 100-byte and S-byte lines, and S = 2 MiB.
- The local verification and the mutation results above are unchanged: all 31 real mutations caught (including the first-run survivor I15, and A2 and A4 with the bounded wait), and the no-op control passed. EXE-L4's own tests and the exit-130 case stay with ticket 16. The owner note on the defensive too-large wording is unchanged.
