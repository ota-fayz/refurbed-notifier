# 11: Executable tracer bullet: `notify --url U < file` delivers and exits 0

**What to build:** An operator can run `notify --url U < file` (or pipe lines in) and have each line delivered through the library's public API at tick boundaries, then exit 0 by itself after EOF. This cuts through `main`/`run`, minimal `cli` (`--url`, defaults), a basic `input` line reader, the anchored `schedule`, the `app` event loop (no signals yet), and a minimal `report` summary. It also builds the subprocess test harness (`TestMain` re-exec, child-only hooks) that later executable tickets reuse.

**Blocked by:** 03 (Library tracer bullet: one message delivered end to end)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.9, §4.10, §4.11, §4.12, §4.13, §4.14, §5.4

## Acceptance criteria

- [ ] **EXE-F1**: The executable sends notifications only through the library's public API. *Verified by:* compile + St `TestImports_PublicAPIOnly`
- [ ] **EXE-F2**: Messages are read from standard input, both from a redirected file and from an interactive pipe. *Verified by:* S `TestSubprocess_StdinFileAndPipe`
- [ ] **EXE-F3**: **Line splitting** (D21): all specified input vectors split into the expected messages, in order. *Verified by:* U `TestLineReader_Splitting` (all 11 vectors + `iotest.OneByteReader`)
- [ ] **EXE-F4**: **Per-tick submission** (D15, D22): lines reach the library only at a tick boundary. *Verified by:* Us `TestLoop_SubmitsOnlyAtTicks`
- [ ] **EXE-T1**: **First tick** (D22): no Notify before `start + I`; pending lines are submitted at `start + I`. *Verified by:* Us `TestLoop_FirstTickAtStartPlusI`
- [ ] **EXE-E1**: **Natural completion** (D17): `notify --url U < file` with a healthy receiver exits by itself after every line is delivered. *Verified by:* S `TestSubprocess_NaturalCompletionExit0`
- [ ] **EXE-X1**: **Exit 0** (D20): healthy receiver, valid input (including empty input), no signal. *Verified by:* S `TestSubprocess_Exit0`

## Done when

- [ ] The subprocess harness (§5.4) is reusable by later tickets.
- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
