# Diagnostics go through one bounded, drop-newest queue to a single writer that also writes the summary last

Status: accepted (AD10)

**What we decided:**
- **Producers:** the executable's error handler (on library worker goroutines) and the event loop capture **bounded raw** diagnostic fields. They offer them to **one buffered channel (D = 2 048)** with a non-blocking send. When the channel is full, the **newest** record is dropped and counted.
- **The writer:** a **single writer goroutine** owns stderr for the run phase. It escapes and renders each record within the AD6 limits, and writes the **summary last** after an ordered finalisation:
  1. `Close` returns;
  2. the producers stop;
  3. the channel is closed once;
  4. a final snapshot is handed over;
  5. the remaining records are drained within a best-effort flush budget **F = 1 s**;
  6. the summary is written.

  *Clarified 2026-11-29 (ticket 13):* the implementation and spec §4.14 swap steps 3 and 4. The final snapshot is handed over first (a channel of capacity 1, so this never blocks), then the channel is closed once. The writer drains the remaining records and writes the summary as the last stderr line, and `Finalize` returns the final counters. That order is the adopted one; the list above is kept as the original decision. The two are equivalent: the producers have already stopped, the writer drains every record before the summary in either order, and F is measured from the snapshot's `FinalizeStart`.
- **SIGPIPE:** a dedicated SIGPIPE sink is registered **at process start**, so writes to a broken stdout or stderr return `EPIPE` instead of killing the process.

**Why:** this is the only arrangement in which:
- the handler never waits (D19);
- every count is exact (EXE-R3);
- the summary is last and complete;
- a broken or slow stderr can't change outcomes or the exit status (D20, EXE-R6).

## Considered options

- **A ring buffer that drops the oldest record.** Rejected. D19 suppresses the detail that doesn't fit, and already queued records are kept.
- **`main` writing the summary.** Rejected. It bypasses the single writer, and would block behind a blocked writer anyway.
- **Draining every queued detail with no budget.** Rejected. A slow-but-moving stderr could push a graceful exit far beyond the supervisor's window.
- **Go's default SIGPIPE behaviour.** Rejected. Go's runtime terminates the process on a broken-pipe write to fd 1 or 2 unless SIGPIPE is registered with `signal.Notify`.

## Consequences

- **F isn't a write timeout.** A write already blocked in the OS can't be cancelled portably, so it can delay the summary beyond F, and the summary write can block too. G + F is a nominal budget, **not** a guaranteed exit deadline (D19 caveat). Users must configure G with a margin below their real supervisor deadline.
- **The library never touches process signal settings** (D29). The SIGPIPE sink belongs to the executable.
