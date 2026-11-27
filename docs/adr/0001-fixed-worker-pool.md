# Fixed worker pool executes admitted messages

Status: accepted (AD1)

The library executes admitted messages with exactly `C` long-lived worker goroutines, started by `New` only after the whole configuration has been validated. Admitted messages wait in a bounded queue (capacity semantics refined by ADR-0002: a single budget of `Q + C` unfinished messages, where `Q` is the additional waiting capacity while all workers are occupied). Each worker processes one message at a time: it makes the HTTP attempt, classifies the outcome, and calls the caller's error handler on its own goroutine. No goroutine is created per message or per handler invocation, so at most `C` attempts or handler invocations are ever active, which satisfies the handler-concurrency bound (D2, AC4, LIB-F6d). Close waits for exactly these `C` workers. During an interrupted shutdown the same workers report queued messages as not attempted. We accept `C` idle goroutines as the price of a lifecycle that is simple and predictable to reason about and test.

## Considered options

- **Goroutine per admitted message** (gated by permits for `Q + C` admissions and `C` sends). Not impossible under the requirements, but rejected. It creates up to `Q + C` message goroutines, adds runtime and stack overhead, and complicates shutdown: parked goroutines must compete for sending permits just to report not attempted without breaking LIB-F6d. Queue ownership is also implicit rather than an inspectable data structure. (Goroutine stacks are not part of the `(Q + C) × S` retained-payload estimate, which counts payload bytes only.)
- **Dispatcher goroutine feeding a worker pool.** Rejected. A non-blocking handoff to the dispatcher needs an intake buffer or a rendezvous, which adds coordination complexity and a second queue without enough benefit.
- **Workers started on demand**, and **a single sender**. Rejected. The first adds spawn/exit races to close; the second violates LIB-N5.

## Consequences

- This decision does not choose the queue data structure or the admission synchronisation (see AD2 onwards).
- A buffered channel of capacity `Q` on its own does **not** guarantee the exact `Q + C` admission capacity (LIB-Q2) under every scheduling interleaving. The capacity accounting must not depend on scheduler timing.
- The waiting → attempt-start transition must be defined precisely, so that a message taken from the queue just as shutdown interrupts is neither lost nor misclassified.
- A worker whose in-flight request is cancelled by shutdown reports that delivery failure through the handler, then helps report the remaining queued messages as not attempted.
- A blocking error handler occupies its worker (D2), and close waits for it (D6, D7).
