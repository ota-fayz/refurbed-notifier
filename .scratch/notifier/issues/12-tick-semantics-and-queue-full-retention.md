# 12: Tick semantics and queue-full retention

**What to build:** Ticks behave exactly as specified: they never overlap, missed ticks coalesce onto the anchored grid (`FirstBoundaryAfter`), each tick submits only a snapshot taken at its start, and EOF adds no extra tick. When the library refuses with queue full, the executable stops for that tick, keeps the refused line and those after it in order, and resumes on later ticks: no loss, no duplicates, no busy retry.

**Blocked by:** 05 (Admission budget and refusals), 11 (Executable tracer bullet: `notify --url U < file` delivers and exits 0)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.12, §4.13

## Acceptance criteria

- [x] **EXE-T2**: **No overlap** (D22): two ticks are never processed at the same time. *Verified by:* Us `TestLoop_TicksNeverOverlap`
- [x] **EXE-T3**: **Coalescing** (D22): ticks that fall due while one is processing coalesce into a single next tick on the anchored grid. *Verified by:* U `TestFirstBoundaryAfter` (exact, before, after, many missed, repeated overrun) + Us `TestLoop_Coalescing`
- [x] **EXE-T4**: **Snapshot boundary** (D22): lines arriving during a tick are submitted in a later tick. *Verified by:* Us `TestLoop_SnapshotBoundary`
- [x] **EXE-T5**: **No extra tick at the end** (D22): EOF with nothing pending and no tick running starts Close without waiting for a tick. *Verified by:* Us `TestLoop_NoExtraTickAtEOF`
- [x] **EXE-E2**: **EOF does not skip ticks or lose lines** (D17): every line is delivered even when input far exceeds the queue. *Verified by:* Us `TestLoop_EOFDoesNotSkipTicks` + E
- [x] **EXE-A1**: **No loss, no duplicates under queue-full** (D16): the multiset of delivered lines equals the input. *Verified by:* E `TestE2E_NoLossNoDuplicates` (Q = 2, C = 1, M = 500; multiset equality)
- [x] **EXE-A2**: **No busy retry** (D16): at most one queue-full per tick, and it is the tick's last Notify. *Verified by:* Us `TestLoop_AtMostOneQueueFullPerTick`
- [x] **EXE-A3**: **Retained order** (D16): retained lines resume on later ticks starting with the refused line, in order. *Verified by:* Us `TestLoop_RetainedOrder`

## Done when

- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-29: implemented and verified locally; committed on main, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**Scope.** Tests only: no production file changed. Ticket 11 already built the behaviour these criteria pin down: `schedule.FirstBoundaryAfter` and `Scheduler.Complete` (§4.12), `runTick` stopping at the first queue-full with the refused line kept first, and `maybeStartNaturalClose` (§4.13). The seams are the three approved in §5.2: the pure `FirstBoundaryAfter`, `app.Run` under `synctest` with a scripted fake `Notifier` and `io.Pipe` input, and the `app` E2E test with the real client.

**Tests:**

| Criterion | Test |
| --- | --- |
| EXE-T2 | `TestLoop_TicksNeverOverlap`: every call takes 1.3I, so tick 1 runs from 1I to 6.2I and its coalesced tick to 10.1I. At most one `Notify` is ever in progress, each call starts only after the previous one ended, and every line is admitted once, in order. |
| EXE-T3 | `TestFirstBoundaryAfter` (14 cases): at start, before, just before, exactly on the first and a later boundary, just after, many missed (4.5I → 5I; 1000I), repeated overrun (5.7I → 6I, then exactly 6I → 7I), a 1.5 s interval, and the k ≥ 1 clamp before start. `TestLoop_Coalescing`: the §4.12 worked example (tick 1I to 4.5I, one coalesced tick at 4.5I, next tick at exactly 5I), and a coalesced tick that overruns again (one more coalesced tick at 5.7I, next at 6I, not 6.7I). A queue-full line stays pending, so each coalesced tick shows as a retry of it. |
| EXE-T4 | `TestLoop_SnapshotBoundary`: a line arriving while tick 1 is still in a slow call is submitted at 2I, not in tick 1; a retained line comes before a line that arrived after it. |
| EXE-T5 | `TestLoop_NoExtraTickAtEOF`: Close starts once, at the exact fake time, with `Run` returned: empty input (0), EOF between ticks (1.3I), EOF during a tick (when it ends, 1.5I), and EOF with a line pending (right after the 1I tick that submits it). |
| EXE-E2 | `TestLoop_EOFDoesNotSkipTicks`: 20 lines and EOF at once; a library that admits two per tick. Exact call list: two admitted and one refusal per tick at 1I … 9I, the last two at 10I. Close once at 10I; exit 0, admitted 20. The E half is `TestE2E_NoLossNoDuplicates`. |
| EXE-A1 | `TestE2E_NoLossNoDuplicates`: the real client (Q = 2, C = 1) against `httptest`, real time, 10 ms interval, 300 ms request timeout (§5.4), M = 500 lines from a reader, each content twice. The receiver's body multiset equals the input. It also checks that the library refused with queue full at least once, that there were no delivery failures, exit 0 and admitted 500. Bounded at 30 s. |
| EXE-A2 | `TestLoop_AtMostOneQueueFullPerTick`: "refused first" (full until 3I: one call per tick, then all five at 3I) and "refused after admitting some" (two per tick). Exact call lists: each tick has at most one refusal and it is the tick's last call. |
| EXE-A3 | `TestLoop_RetainedOrder`: two refusals in successive ticks; each tick resumes at the refused line, in input order, and a line written after tick 1 comes after the retained ones. |

**Harness** (`loop_test.go`, shared by the loop tests):
- **`fakeNotifier`:** each call follows a `script` (by message, attempt number and fake time) that gives a fake-time sleep and an error. It records each call's fake time and result, the most calls in progress at once, and Close's count and time. After 1 000 calls it admits everything, so a loop that retries without end fails on its call list instead of hanging.
- **Scripts:** `perMessage` (scripted attempts of individual lines) and `perTick(k)` (a queue that admits k calls per tick).
- **`loopRun`:** `write`, `eof`, `sleepUntil`, `returned`, `assertClosedOnceAt`, and a `finish` that a cleanup also calls, so each bubble ends cleanly after a `Fatalf`.
- §5.4 says the fake records a tick index. Here the fake time identifies the tick, because a tick's calls share its start time except after a slow call.

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build;
- `go test ./...`;
- `-race` × 3;
- 20 repeated runs;
- ticket 12's loop and boundary tests 50 times;
- the E2E test 30 times under `-race` (≈ 1.7 s each);
- LANG-1/2/3.

**Mutation check** (Go 1.26.11, temporary edits to `app.go` and `schedule.go`, all restored, all `./cmd/notify/...` tests). All 16 real mutations were caught, and the no-op control passed. That includes ticket 11's surviving "relative ticks" mutant.

| # | Mutation | Caught by |
| --- | --- | --- |
| 1 | the boundary rounds up (an exact boundary isn't past) | FirstBoundaryAfter |
| 2 | no clamp to k ≥ 1 | FirstBoundaryAfter |
| 3 | no coalesced tick (a due boundary is re-armed instead) | Coalescing |
| 4 | relative ticks (next = completion + I); ticket 11's survivor | Coalescing, SnapshotBoundary |
| 5 | one tick per missed boundary | Coalescing |
| 6 | `Begin` doesn't advance the next boundary | AtMostOneQueueFull, EOFDoesNotSkipTicks, RetainedOrder, SnapshotBoundary |
| 7 | each tick on its own goroutine, sharing pending | EOFDoesNotSkipTicks, then a panic (the two ticks race on the pending slice) |
| 7b | each tick submits a copied snapshot on its own goroutine | TicksNeverOverlap (2 calls in progress at once), and 9 others |
| 8 | the tick takes lines that arrive while it runs | SnapshotBoundary |
| 9 | the natural Close starts only after a tick | NoExtraTickAtEOF |
| 10 | busy retry: the refused line is moved to the back and the tick continues | AtMostOneQueueFull, Coalescing, EOFDoesNotSkipTicks, RetainedOrder, TicksNeverOverlap |
| 11 | the refused line is dropped | E2E, and 6 loop tests |
| 12 | the refused line is duplicated | E2E (a body received 3 times), and 6 loop tests |
| 13 | Close at EOF with lines still pending | E2E, EOFDoesNotSkipTicks, NoExtraTickAtEOF, two subprocess tests |
| 14 | new lines placed ahead of retained ones | RetainedOrder, and 7 others |
| 15 | no tick after EOF | E2E (bounded), EOFDoesNotSkipTicks, three subprocess tests. The stuck loop then ends its bubble with a `synctest` deadlock panic, after the clean assertion failures. |

**Review** (standards and spec axes). Fixed:
- added the spec's basic coalescing case, with the next tick at exactly 5I; the repeated-overrun case alone didn't assert it;
- lengthened the no-overlap tick to more than five intervals;
- the E2E request timeout is now 300 ms, per §5.4; it was 5 s;
- the E2E test's summary-format check, which is ticket 13's, is replaced by exact failure counts;
- glossary terms: "admit" rather than "accept", and "admitted" rather than "delivered", for a nil `Notify`;
- the duplicated sleep arithmetic and Close assertions are now helpers;
- the shared helpers moved into the harness file;
- shadowed names were removed;
- the E2E run is bounded, so a stuck loop fails it instead of hitting the test timeout.

Kept: `EOFDoesNotSkipTicks` builds its expected list in a loop. The loop follows the fake library's two-per-tick rule, which is the test's input, not the code under test.

**Deferred to its ticket:**
- `runTick`'s defensive `ErrMessageTooLarge` branch counts the line but doesn't `Offer` a record, which §4.13 requires.
- The reporter has no too-large record kind yet.
- Ticket 14 owns this path: EXE-A4, `TestLoop_LibraryTooLargeSkippedContinues`.

**2026-11-29: CI green; ticket completed.**
- Commit on origin/main: `e94fab5`, "Pin tick semantics and queue-full retention with tests (ticket 12)".
- GitHub Actions run #18 (attempt 1) for `e94fab5`: https://github.com/ota-fayz/refurbed-notifier/actions/runs/46243247249.
- All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- Checked, 10 boxes in all:
  - all 8 acceptance criteria: EXE-T2, EXE-T3, EXE-T4, EXE-T5, EXE-E2, EXE-A1, EXE-A2, EXE-A3;
  - both Done-when items.
- The local verification and the mutation results above are unchanged: all 16 real mutations caught (including ticket 11's "relative ticks" survivor, #4), and the no-op control passed. The deferred too-large `Offer` path stays with ticket 14 (EXE-A4).
