# 04: Configuration validation

**What to build:** Every invalid configuration is rejected by `New` with an error wrapping `ErrInvalidConfig` whose text follows the AC9 rules, before any long-lived resource is created or any goroutine starts. All checks use overflow-safe arithmetic, including the hard maximums and the (Q + C) x S product cap.

**Blocked by:** 03 (Library tracer bullet: one message delivered end to end)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.2, §4.3

## Acceptance criteria

- [ ] **LIB-H1**: **Handler required** (D13): a missing or nil handler fails construction with an explicit configuration error. *Verified by:* U `TestConfig_HandlerRequired` (nil client returned)
- [ ] **LIB-H3**: **No leaked resources on invalid construction** (D13, D14): every invalid configuration leaves no goroutines, connections or other resources. *Verified by:* Us `TestConfig_InvalidLeavesNothing` (every invalid row inside a bubble; zero dials)
- [ ] **LIB-F6i**: **Timeout configuration** (D5): zero selects the default; a negative value is rejected at construction. *Verified by:* Us `TestConfig_RequestTimeoutRule`

## Done when

- [ ] Every row of the §4.3 validation table has a test, including the maximums and the product cap.
- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
