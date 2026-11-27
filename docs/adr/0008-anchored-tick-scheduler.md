# Tick schedule is an explicit anchored scheduler on one time.Timer, tested with synctest

Status: accepted (AD8)

The executable schedules ticks itself, using a single one-shot `time.Timer` and an explicit boundary calculation:
- **Start:** the schedule starts right before stdin reading begins (D22).
- **First deadline:** start + I.
- **Anchored boundaries:** every later boundary is start + k·I.
- **Coalescing:** ticks that fall due while a tick is running are coalesced into exactly one immediate tick. The schedule then continues at the first anchored boundary strictly after that tick's completion.

We chose this because EXE-T3 (coalescing, with the next tick on the anchored boundary) is a requirement. `time.Ticker` only documents that it "will adjust the time interval or drop ticks to make up for slow receivers". Its anchoring and single buffered tick are implementation details (seen in the go1.25.5 runtime) of a kind that changed in Go 1.23. Owning the rule in our code makes it explicit, reviewable, and testable as a pure function.

## Considered options

- **`time.Ticker`.** Rejected. It matches D22 today, but only through undocumented runtime behaviour, so tests would be verifying the runtime rather than our rule.
- **An injected `Clock` interface with a hand-written fake.** Rejected. Two implementations would have to agree, tests would exercise the fake, and `testing/synctest` already provides fake time for the standard `time` package. Third-party clocks are excluded by D27.

## Consequences

- No clock abstraction exists in production code. Deterministic timing tests must run inside `synctest` bubbles. Subprocess tests use real time and real signals.
- The boundary calculation uses monotonic `time.Time` arithmetic. That makes it immune to wall-clock jumps.
