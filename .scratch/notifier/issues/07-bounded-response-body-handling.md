# 07: Bounded response-body handling

**What to build:** Response bodies are handled within fixed bounds: `drain` reads at most L through the worker's 8 KiB scratch, using the specified order of checks (bytes first, then the limit, then EOF, then any other error). `classify` makes a body read failure before L category 2. A slow-trickling body is bounded by the attempt timeout T. An endless body is bounded by the drain limit L: the drain stops after L bytes and the response is classified by its status. Redirect bodies are closed without following, and the whole scratch is cleared after every attempt, so no body bytes are kept anywhere.

**Blocked by:** 06 (Delivery failures reach the handler)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.6, §4.8, §5.10

## Acceptance criteria

- [x] **LIB-B1**: **Complete bodies** (AD5 H5): empty and complete small bodies are classified by status. *Verified by:* Us `TestResponseBody_CompleteSmallAndEmpty`
- [x] **LIB-B2**: **Body exactly L** (AD5 H5): classified by status. *Verified by:* Us `TestResponseBody_ExactlyL`
- [x] **LIB-B3**: **Body larger than L** (AD5 H5): classified by status; no more than L bytes are read; reaching L completes the drain. *Verified by:* U `TestDrain_ReadsAtMostL` (counting reader) + U `TestDrain_ErrorAtLimitCompletesDrain` (§5.10) + Us `TestResponseBody_LargerThanL`
- [x] **LIB-B4**: **Read failure before L** (AD5 H5): a reset or truncation before EOF or L is category 2, for 2xx and non-2xx. *Verified by:* Us `TestResponseBody_ReadFailureIsCat2` (Content-Length mismatch, chunked truncation, reset) + U `TestDrain_ErrorBeforeLimitIsCat2` (§5.10)
- [x] **LIB-B5**: **Timeout during body read** (D5, AD5 H4): headers then a stall gives exactly one category-2 failure at T. *Verified by:* Us `TestResponseBody_StallTimesOut`
- [x] **LIB-B6**: **Redirect body closed** (D4, AD5 H3): a 3xx body is closed, `Location` is not requested, nothing leaks. *Verified by:* Us `TestRedirect_BodyClosedNoLeak` (dial count; bubble exits)
- [x] **LIB-B7**: **Slow trickle and endless body** (AD5 H5): a slow-trickling body ends within about T (the attempt timeout); an endless body ends after L bytes (the drain limit). No panic, bounded memory, one outcome each. *Verified by:* Us `TestResponseBody_TrickleAndEndless`
- [x] **LIB-B8**: **No body retention** (AD5 H5, H6): body bytes never appear in any failure or error value; the whole drain scratch is cleared. *Verified by:* Us `TestNoBodyRetention` (canary string absent from `Error()`, `%+v`, `Failure`) + Us `TestAttempt_ClearsEntireDrainScratch` (§5.10)

## Done when

- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-28: implemented and verified locally; committed on main, not pushed; CI pending.**

**Scope.** Tests and harness only. `drain`, `classify`, `attempt` (Close, then `clear(scratch)`) and the 8 KiB per-worker scratch came with ticket 03. A spec review confirmed they follow §4.6 exactly:
- `drain`'s order: bytes first, then the limit, then EOF, then any other error;
- a read error takes precedence over the status;
- the whole scratch is cleared.

No production code changed in this ticket.

**Tests:**

| Criterion | Test |
| --- | --- |
| LIB-B1 | `TestResponseBody_CompleteSmallAndEmpty`: 200, 204, 404 and 500 with empty and small bodies |
| LIB-B2 | `TestResponseBody_ExactlyL`: fixed length and chunked, for 200 and 503 |
| LIB-B3 | `TestDrain_ReadsAtMostL`, `TestDrain_ErrorAtLimitCompletesDrain` (§5.10) and `TestResponseBody_LargerThanL` |
| LIB-B4 | `TestResponseBody_ReadFailureIsCat2` and `TestDrain_ErrorBeforeLimitIsCat2` (§5.10) |
| LIB-B5 | `TestResponseBody_StallTimesOut`: exactly T, `DeadlineExceeded` |
| LIB-B6 | `TestRedirect_BodyClosedNoLeak` |
| LIB-B7 | `TestResponseBody_TrickleAndEndless` |
| LIB-B8 | `TestNoBodyRetention` and `TestAttempt_ClearsEntireDrainScratch` (§5.10) |

Details on the less obvious tests:
- **`TestDrain_ReadsAtMostL`:** a counting reader that serves bytes without end; exactly L bytes are served for five limits.
- **`TestResponseBody_LargerThanL`:** L + 1 and 4L bodies, plus L bytes followed by a stall, which is classified at once. Per ticket 02 S2, receiver-side byte counts are not used, because Go 1.27 drains more after Close.
- **`TestResponseBody_ReadFailureIsCat2`:**
  - a Content-Length mismatch, a chunked truncation, and a close after headers (all `io.ErrUnexpectedEOF`);
  - a connection reset mid-body: a non-EOF read error, `ECONNRESET`, injected by memnet;
  - each for 200 and 503, and always category 2.
- **`TestRedirect_BodyClosedNoLeak`:**
  - a 3xx body read to EOF: three messages share one connection at C = 1;
  - a 3xx body larger than L: all category 1, with no wait;
  - in both, no request or dial to `Location`, and no leak.
- **`TestResponseBody_TrickleAndEndless`:**
  - a trickle of 1 byte per second fails at exactly T;
  - an endless body is classified by status at once and allocates under 1 MiB in total. Measured ≈ 0.3–0.4 MiB on both versions, the same as a body of exactly L.
- **`TestNoBodyRetention`:** the canary is absent from every `Error()` in the cause chain, from `%+v`/`%#v` of the cause and the Failure, and from the payload. It is checked both as text and in fmt's decimal `[]byte` form.

**Harness additions:**
- `serveScripted`: a raw HTTP/1 receiver that keeps reading while it writes (harness rule 4) and waits for its reader;
- `memnet.ResetReads(i)`;
- `outcomes.Total`;
- handler-call times in the failure recorder.

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build, `go test ./...`;
- `-race` × 5;
- 50 repeated runs;
- LANG-1/2/3.

**Mutation check** (temporary edits, all restored). All 13 were caught:
- wrong drain precedence (error before limit);
- a Read size that ignores what is left before L;
- no drain limit;
- the limit off by one;
- EOF treated as a failure;
- a read error swallowed;
- classify ignoring the read error;
- a prefix clear;
- no clear;
- body text kept in an error;
- body bytes (decimal) kept in an error;
- a deadline of 2T;
- a response never released (no Close and no cancel).

**Not observable on its own:** removing only `resp.Body.Close()`. The attempt ends its context right after, and that frees the connection too. The Close is still done, as §4.6 requires.

**Review** (standards and spec axes). Fixed:
- package-level one-letter `L` and `T` renamed to `drainLimit` and `attemptTimeout`;
- `serveScripted` now waits for its reader;
- exact fake-time assertions instead of "< T";
- accurate case names, and a real reset case added;
- a bounded-memory assertion added;
- the decimal `[]byte` canary search added;
- the redirect test split into two subtests, with a request-count check;
- redundant assertions removed.

**2026-11-28: CI green; ticket completed.**
- Commit `ca995af` ("Test bounded response-body handling (ticket 07)") is on origin/main.
- GitHub Actions run #7 for `ca995af`, https://github.com/ota-fayz/refurbed-notifier/actions/runs/46141980029. All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- All eight acceptance criteria (LIB-B1 to LIB-B8) and both Done-when items are checked.
- The local verification and mutation-check results above are unchanged.

