# Public library API: Config struct, sentinel admission errors, Failure struct, Close returns error

Status: accepted (AD4)

The library's public surface is:
- `New(cfg Config) (*Client, error)`;
- `(*Client).Notify(message []byte) error`;
- `(*Client).Close(ctx context.Context) error`;
- an `ErrorHandler func(Failure)`.

We chose these shapes because they map one-to-one onto the agreed requirements:
- **Config struct:** zero means default (D5, D9, D11, D26), the executable passes flags straight through (D23).
- **Notify:** no context, because Notify only admits (D1, D5). Three `errors.Is` sentinels distinguish admission refusals (D11).
- **Failure struct:** a struct with accessors instead of a bare function signature, so information can be added later without breaking callers. This softens the irreversibility we accepted for correlation in D12, without adding an ID now.
- **Close:** returns a plain `error` (nil = completed, `ErrInterrupted` otherwise), following the `http.Server.Shutdown` precedent recognisable to Go reviewers.

## Considered options

- **Functional options / builder:** these fit the "zero means default" rule awkwardly (what does `WithTimeout(0)` mean?) and add surface area.
- **`func(payload []byte, err error)` handler:** adding a parameter later would be a breaking change.
- **A single delivery-error type with a category field, or one type for all outcomes:** `errors.As` on two distinct types answers "did a response arrive, and with which code?" more directly, and keeps *not attempted* impossible to confuse with a delivery failure (D6.4).
- **`Close(ctx) (Result, error)` with counts:** every candidate field is either already known to the caller or would need new library state. Success is silent (D2), and the executable derives *delivered* itself (D19).

## Consequences

- The interrupted error wraps the context error that **first triggered** the shared interruption. It is the same stored value for every caller (D7.6), not derived from each caller's own context.
- Exact fields and `Error()` formats of `HTTPStatusError` and `TransportError` were deferred to the transport and redaction decision. Every message must obey AC9.
- **`Close(nil)`** (added 2026-11-27) returns an ordinary non-nil error, never panics (D14), and neither starts nor interrupts shutdown. No new sentinel is added.
- **Admission-error precedence** (added 2026-11-27, AD4 P8): message too large → client closed → queue full → admitted. The size check comes before the admission mutex because the maximum size is immutable and the check allocates nothing.
