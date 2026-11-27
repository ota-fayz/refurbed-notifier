# 07: Bounded response-body handling

**What to build:** Response bodies are handled within fixed bounds: `drain` reads at most L through the worker's 8 KiB scratch, using the specified order of checks (bytes first, then the limit, then EOF, then any other error). `classify` makes a body read failure before L category 2. A slow-trickling body is bounded by the attempt timeout T. An endless body is bounded by the drain limit L: the drain stops after L bytes and the response is classified by its status. Redirect bodies are closed without following, and the whole scratch is cleared after every attempt, so no body bytes are kept anywhere.

**Blocked by:** 06 (Delivery failures reach the handler)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.6, §4.8, §5.10

## Acceptance criteria

- [ ] **LIB-B1**: **Complete bodies** (AD5 H5): empty and complete small bodies are classified by status. *Verified by:* Us `TestResponseBody_CompleteSmallAndEmpty`
- [ ] **LIB-B2**: **Body exactly L** (AD5 H5): classified by status. *Verified by:* Us `TestResponseBody_ExactlyL`
- [ ] **LIB-B3**: **Body larger than L** (AD5 H5): classified by status; no more than L bytes are read; reaching L completes the drain. *Verified by:* U `TestDrain_ReadsAtMostL` (counting reader) + U `TestDrain_ErrorAtLimitCompletesDrain` (§5.10) + Us `TestResponseBody_LargerThanL`
- [ ] **LIB-B4**: **Read failure before L** (AD5 H5): a reset or truncation before EOF or L is category 2, for 2xx and non-2xx. *Verified by:* Us `TestResponseBody_ReadFailureIsCat2` (Content-Length mismatch, chunked truncation, reset) + U `TestDrain_ErrorBeforeLimitIsCat2` (§5.10)
- [ ] **LIB-B5**: **Timeout during body read** (D5, AD5 H4): headers then a stall gives exactly one category-2 failure at T. *Verified by:* Us `TestResponseBody_StallTimesOut`
- [ ] **LIB-B6**: **Redirect body closed** (D4, AD5 H3): a 3xx body is closed, `Location` is not requested, nothing leaks. *Verified by:* Us `TestRedirect_BodyClosedNoLeak` (dial count; bubble exits)
- [ ] **LIB-B7**: **Slow trickle and endless body** (AD5 H5): a slow-trickling body ends within about T (the attempt timeout); an endless body ends after L bytes (the drain limit). No panic, bounded memory, one outcome each. *Verified by:* Us `TestResponseBody_TrickleAndEndless`
- [ ] **LIB-B8**: **No body retention** (AD5 H5, H6): body bytes never appear in any failure or error value; the whole drain scratch is cleared. *Verified by:* Us `TestNoBodyRetention` (canary string absent from `Error()`, `%+v`, `Failure`) + Us `TestAttempt_ClearsEntireDrainScratch` (§5.10)

## Done when

- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
