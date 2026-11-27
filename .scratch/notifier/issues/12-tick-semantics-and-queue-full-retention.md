# 12: Tick semantics and queue-full retention

**What to build:** Ticks behave exactly as specified: they never overlap, missed ticks coalesce onto the anchored grid (`FirstBoundaryAfter`), each tick submits only a snapshot taken at its start, and EOF adds no extra tick. When the library refuses with queue full, the executable stops for that tick, keeps the refused line and those after it in order, and resumes on later ticks: no loss, no duplicates, no busy retry.

**Blocked by:** 05 (Admission budget and refusals), 11 (Executable tracer bullet: `notify --url U < file` delivers and exits 0)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.12, §4.13

## Acceptance criteria

- [ ] **EXE-T2**: **No overlap** (D22): two ticks are never processed at the same time. *Verified by:* Us `TestLoop_TicksNeverOverlap`
- [ ] **EXE-T3**: **Coalescing** (D22): ticks that fall due while one is processing coalesce into a single next tick on the anchored grid. *Verified by:* U `TestFirstBoundaryAfter` (exact, before, after, many missed, repeated overrun) + Us `TestLoop_Coalescing`
- [ ] **EXE-T4**: **Snapshot boundary** (D22): lines arriving during a tick are submitted in a later tick. *Verified by:* Us `TestLoop_SnapshotBoundary`
- [ ] **EXE-T5**: **No extra tick at the end** (D22): EOF with nothing pending and no tick running starts Close without waiting for a tick. *Verified by:* Us `TestLoop_NoExtraTickAtEOF`
- [ ] **EXE-E2**: **EOF does not skip ticks or lose lines** (D17): every line is delivered even when input far exceeds the queue. *Verified by:* Us `TestLoop_EOFDoesNotSkipTicks` + E
- [ ] **EXE-A1**: **No loss, no duplicates under queue-full** (D16): the multiset of delivered lines equals the input. *Verified by:* E `TestE2E_NoLossNoDuplicates` (Q = 2, C = 1, M = 500; multiset equality)
- [ ] **EXE-A2**: **No busy retry** (D16): at most one queue-full per tick, and it is the tick's last Notify. *Verified by:* Us `TestLoop_AtMostOneQueueFullPerTick`
- [ ] **EXE-A3**: **Retained order** (D16): retained lines resume on later ticks starting with the refused line, in order. *Verified by:* Us `TestLoop_RetainedOrder`

## Done when

- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
