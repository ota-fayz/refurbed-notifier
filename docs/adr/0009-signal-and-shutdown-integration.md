# The event loop owns signals and drives exactly one library Close from a helper goroutine

Status: accepted (AD9)

**What we decided:**
- **Signal registration:** at run start, `signal.Notify` registers SIGINT and SIGTERM on a channel of capacity 2, consumed **only** by the single-owner event loop (AD7). Registration stays active until the process exits.
- **The first signal decides the exit status** (130 / 143).
- **Exactly one** library `Close` call runs in a helper goroutine. It uses a loop-owned `context.WithCancelCause`, and its result comes back to the loop as a `select` case, so the loop never blocks inside `Close` and stays responsive to signals.
- **The grace period G** is a loop timer. A second signal or G expiring cancels the shutdown context, with a recorded cause.
- **Exit:** after `Close` returns and the reporting pipeline has made its summary attempt, the run function returns the exit code and `main` calls `os.Exit`. A reader blocked in an OS `Read` simply disappears with the process.

## Considered options

- **The loop calls `Close` synchronously, with a separate signal-watcher goroutine.** Rejected. Two consumers of the same signals turn "which signal came first" into shared state, and the loop can't react while blocked.
- **`signal.NotifyContext` plus re-registration.** Rejected. Calling `stop` restores the default action, and a signal in that window kills the process with no summary and the wrong exit status (D18, D24).
- **Several `Close` calls exploiting D7's joining** (one each for EOF, the grace deadline, and escalation). Workable, but rejected. It needs up to three helper goroutines for a result that D7 makes identical anyway. D7's joining exists for library callers in general.

## Consequences

- Standard Unix signals aren't reliably queued. Identical signals arriving close together may be merged by the kernel into one before Go receives them, so the user presses again.
- `signal.Stop` is never called, because restoring the default termination would violate D18/D24.
- **Run-completion cutoff** (clarified 2026-11-27): after `Close` returns, the loop drains already-queued signals without blocking, then commits the run result. Signals observed after that commit are ignored and can't change the exit status or summary, but registration stays active, so they never cause default termination.
- With all SIGINT/SIGTERM handling done in our code, a wedged handler or a blocked stderr can keep the process alive after any number of Ctrl-Cs (D7, D19 caveats). Only SIGKILL ends it then (EXE-G4).
