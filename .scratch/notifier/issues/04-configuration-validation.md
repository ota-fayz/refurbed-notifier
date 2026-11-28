# 04: Configuration validation

**What to build:** Every invalid configuration is rejected by `New` with an error wrapping `ErrInvalidConfig` whose text follows the AC9 rules, before any long-lived resource is created or any goroutine starts. All checks use overflow-safe arithmetic, including the hard maximums and the (Q + C) x S product cap.

**Blocked by:** 03 (Library tracer bullet: one message delivered end to end)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.2, §4.3

## Acceptance criteria

- [x] **LIB-H1**: **Handler required** (D13): a missing or nil handler fails construction with an explicit configuration error. *Verified by:* U `TestConfig_HandlerRequired` (nil client returned)
- [x] **LIB-H3**: **No leaked resources on invalid construction** (D13, D14): every invalid configuration leaves no goroutines, connections or other resources. *Verified by:* Us `TestConfig_InvalidLeavesNothing` (every invalid row inside a bubble; zero dials)
- [x] **LIB-F6i**: **Timeout configuration** (D5): zero selects the default; a negative value is rejected at construction. *Verified by:* Us `TestConfig_RequestTimeoutRule`

## Done when

- [x] Every row of the §4.3 validation table has a test, including the maximums and the product cap.
- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-28: implemented and verified locally; committed on main, not pushed; CI pending.**

**Scope.** Tests only. The validation itself (`config.go` `validate`, spec §4.3) arrived with ticket 03. A spec review confirmed it matches §4.3:
- the fixed check order 1–8;
- every reason text, character for character;
- the parse error is not wrapped;
- defaults are resolved before the product check;
- each factor is bounded before the `int64` product.

No production code changed in this ticket.

**Tests** (`config_test.go`):

| Criterion or check | Test |
| --- | --- |
| LIB-H1 | `TestConfig_HandlerRequired`: no client returned, `ErrInvalidConfig`, exact text |
| LIB-H3 | `TestConfig_InvalidLeavesNothing`: every invalid table row inside its own synctest bubble, with zero dials. A goroutine left over would fail the bubble. |
| LIB-F6i | `TestConfig_RequestTimeoutRule`: a never-answering receiver. The attempt fails at exactly 5 s (default), 1.5 s and 30 s of fake time, with a `context.DeadlineExceeded` cause. −1 ns is rejected with the exact text. |
| Done when | `TestConfig_ValidationTable`: 39 rows covering all eight §4.3 rows |

`TestConfig_ValidationTable` checks:
- both sides of every maximum: 64/65, 1 048 576/1 048 577, 64 MiB/64 MiB + 1, and `math.MaxInt` for each;
- the product cap exactly at and one over (1 + 15 versus 2 + 15 at 64 MiB; 16 368 versus 16 369 at the default S);
- that defaults resolve before the product check;
- all maximums together;
- the first-violation order for each adjacent pair of checks;
- valid rows, which construct and `Close` a client inside a bubble;
- invalid rows, whose exact text must contain no piece of the URL (userinfo, path or query).

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build, `go test ./...`;
- `-race` × 5;
- 50 repeated runs;
- LANG-1/2/3.

**Mutation check** (temporary edits to `config.go` and `client.go`, all restored). All 17 were caught:
- off-by-one on each of the C, Q and S maximums;
- a product cap that ignores C;
- a product computed before defaults resolve;
- an exclusive product cap;
- a negative timeout accepted;
- a wrong default timeout;
- a configured timeout ignored;
- an empty host accepted;
- any scheme accepted;
- the parse error (which contains the URL) wrapped;
- a handler error that doesn't wrap `ErrInvalidConfig`;
- a goroutine started before validation;
- a dial on invalid construction;
- the content type unchecked;
- a broken valid-row path.

**Review** (standards and spec axes): no hard violation and no spec problem. Fixed:
- a harness hook that only one test used was removed;
- the LIB-H3 configurations now come from the table itself, so every invalid row is checked in a bubble;
- valid rows run inside bubbles;
- explicit credential and query rows were added;
- the row order and a muddled comment were corrected.

**2026-11-28: CI green; ticket completed.**
- Commit `fdad260` ("Test configuration validation (ticket 04)") is on origin/main.
- GitHub Actions run #4 for `fdad260`, https://github.com/ota-fayz/refurbed-notifier/actions/runs/46137754270. All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- All three acceptance criteria (LIB-H1, LIB-H3, LIB-F6i) and all three Done-when items are checked.

