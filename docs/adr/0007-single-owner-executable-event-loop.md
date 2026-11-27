# The executable is a single-owner event loop fed by one stdin reader goroutine

Status: accepted (AD7, including the read-credit handshake confirmed on 2026-11-27)

**What we decided:**
- **One event-loop goroutine owns all mutable input-side executable state:**
  - the pending deque;
  - the pending byte budget P;
  - the stopping-input state;
  - tick processing;
  - EOF / read-error state;
  - the input-side counters.
- **One reader goroutine** parses stdin (D21) into typed events. It hands them over one at a time through an unbuffered channel, **transferring ownership** of each line's bytes.
- **Read-credit handshake:**
  - The loop grants **at most one outstanding read credit**, and only after **reserving S + 64** bytes against P.
  - The reader waits for a credit **before** it starts reading the next record. The credit allows exactly one record.
  - On commit, the reservation becomes the actual charge (`len(line) + 64`) and the rest is released. A skipped record, EOF, or read error releases the whole reservation.
  - With no credit, the reader doesn't call `Read`, so backpressure reaches the stdin writer (D15, EXE-B2).
- **The commit point:** the event loop receiving a line event and appending it to the pending deque is the D28 commit point. Signals are handled by the same loop, so commits and the stopping-input transition are serialised by construction, without a mutex.
- **The loop never waits for the reader.** A reader blocked handing over an event exits when the loop signals stop. A reader blocked in an OS `Read` stays blocked until the process exits, which is intentional under D28.

## Considered options

- **Shared deque under a mutex plus `sync.Cond`.** Correct, but rejected. Two goroutines mutate shared state, D28's atomic boundary would have to be proved across lock sites, and a forgotten `Broadcast` stalls input.
- **Reading lines synchronously inside a tick.** Rejected. It violates D15 (continuous reading) and D28.5 (never wait on a blocked read).
- **Gating only the event receive** (instead of read credits). Simpler, but rejected: the blocked reader would still hold one fully assembled line (up to S + 1 content bytes) outside P, and it would stop reading only after assembling that line.

## Consequences

- **Delivery-outcome counters live elsewhere.** They are updated by the error handler on library worker goroutines (D19), so they are atomics owned by the reporter, not loop state.
- **Tick processing stays interruptible.** The loop checks for a shutdown signal between individual Notify calls.
- **EXE-B2 was reworded** (approved): total input buffering is bounded by P, plus the reader's bounded read-ahead and line-assembly buffers, plus the OS pipe buffer.
