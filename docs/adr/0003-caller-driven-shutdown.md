# Caller-driven shared shutdown, with no coordinator goroutine

Status: accepted (AD3)

Shutdown is driven by the close callers themselves and by the `C` workers. There is no dedicated coordinator or monitor goroutine. A one-way state machine `open → draining → interrupting → finished` is serialised under the AD2 admission mutex. The first close performs the admission boundary (AD2). Every close then waits for either *finished* or its own context. A context that ends first triggers an idempotent interrupt, which cancels one client-lifetime context. The last worker to exit fixes the shared result exactly once and closes a `done` channel, which wakes every caller. We chose this because putting the result, the interrupt, and the attempt-start decision under **one mutex** gives a single, provable ordering, with no application goroutines beyond the `C` workers (AD1). (`net/http.Transport`'s internal connection goroutines aren't counted; they end after the idle connections are closed following worker completion, AD5 H7.)

## Considered options

- **Dedicated coordinator goroutine** started by the first close, receiving interrupt requests over a channel. Rejected. It turns a mutex-ordered state machine into a message protocol, interrupt requests must never block callers, and the coordinator becomes one more goroutine that must provably exit.
- **Monitor goroutine** (`WaitGroup.Wait()`, then `close(done)`) started in `New`. Rejected. It adds a goroutine for the client's whole lifetime without removing any logic: the result still has to be fixed under the mutex.
- **An unsynchronised `ctx.Err()` check at attempt start.** Rejected. Without the shared mutex, a worker could see "not interrupted" and start a request while the shutdown concurrently decides the message is still queued, leaving a gap in the one-terminal-outcome guarantee.

## Consequences

- When "the last worker finishes" and "a participant's context ends" race, the winner is whichever acquires the mutex first. This is a linearisation order, not a wall-clock order.
- A blocked handler delays close indefinitely, even after an interrupt (D6.7, D7 caveat). A handler calling close on its own client deadlocks (D2.5), and Go provides no reliable way to detect that.
- How the result is exposed in the public API is decided separately.
- **Clarification (2026-11-27, technical specification review).** "The first close performs the admission boundary, then waits" does **not** mean the first close may ignore its context while in-progress Notify handoffs finish. The first close waits for the handoffs (needed before it closes the work channel) **while also observing its own context**. If the context ends first, it interrupts at once, and only then finishes waiting for the bounded handoffs and closes the channel. Otherwise an expired context could be ignored while workers start attempts on queued messages. The mechanism is a mutex-guarded in-progress counter plus a close-once `handoffsDone` channel, and it adds no goroutine. The decision itself is unchanged.
