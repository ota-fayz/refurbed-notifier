# Admission ledger plus buffered channel, with a single Q + C budget

Status: accepted (AD2)

Admission decisions are made by a mutex-guarded **admission ledger**. Admitted payload snapshots are handed to the AD1 workers through a **buffered channel of capacity `Q + C`**. Capacity is a **single budget of `Q + C` admitted-but-unfinished messages**: `C` worker execution slots, plus `Q` additional waiting capacity while all workers are occupied. We chose this because admission must be exact and independent of scheduler timing (LIB-Q2), refusals must never allocate a payload copy (AC1, LIB-P4), and Notify and Close must be linearised (D12) without any risk of sending on a closed channel. A mutex is the right tool for the *decision* (admit, refuse, closing). A channel is the right tool for the *handoff and draining*.

## Considered options

- **Channels only** (a permit channel plus a work channel plus an atomic "closed" flag). Rejected. A Notify holding a permit can race Close's `close(work)` and panic with "send on closed channel", and "check the flag, then send" is a check-then-act race. Fixing it needs a lock or an in-progress counter, which turns it into this design.
- **One mutex + hand-written ring buffer + `sync.Cond`.** Correct but rejected. It hand-writes the queue and the wake-ups (risk of lost wake-ups, `Broadcast` must never be forgotten), and workers waiting on a `Cond` can't `select` on a context.
- **Literal "waiting ≤ Q at every instant" accounting.** Rejected. Admission would then depend on whether an idle worker had been scheduled yet, which contradicts LIB-Q2's scheduler-independent exactness. This led to the D26 clarification (requirements, 2026-11-27).

## Consequences

- The physical channel length may **temporarily exceed `Q`** while workers are idle but not yet scheduled. `Q` is not a strict instantaneous bound on queue length; the observable guarantees (LIB-Q1–Q3) are unchanged.
- **The channel send can never block.** Every message in the buffer, and every reservation that hasn't sent yet, is counted in `unfinished`. A message is counted from reservation until its terminal outcome completes, and it leaves the buffer before that. So (buffered messages) + (reservations not yet sent) ≤ `unfinished` ≤ `Q + C` = channel capacity, and a reserved sender always finds a free buffer slot.
- **Close closes the channel only after every in-progress reservation has completed its send**, so a send after close is impossible by construction.
- The mutex is **never** held while copying payloads, sending HTTP requests, invoking handlers, or waiting.
- The channel buffer is allocated eagerly (`Q + C` slots), so configuration validation must reject `Q + C` integer overflow and unsafe resource sizes (maximums for `Q`, `C`, and `S`), and invalid configurations must never panic.
- The choice between a `WaitGroup` and a condition variable for waiting on in-progress reservations, and all field names, are implementation details.
