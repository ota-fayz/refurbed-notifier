# Resource defaults are derived from each other; hard maximums keep every bound real

Status: accepted (AD6); amended 2026-11-27 (transport-level response-header bound added, alongside the ADR-0005 amendment); amended 2026-11-28 (connection-registry accounting and the HTTP/2 socket-bound qualification, alongside ADR-0005 amendment 2)

**Defaults:**
- **Library:** C = 16, Q = 1 024, S = 64 KiB, T = 5 s, L = 64 KiB, IdleConnTimeout = 30 s.
- **Executable:**
  - G = 8 s;
  - pending-input budget **P = max(1 MiB, S + 64 B)**, charging 64 B per pending line;
  - a fixed reader read-ahead **R = 64 KiB**;
  - a line-assembly buffer bounded independently by **S + 1 content bytes plus the terminator**.
- **Final detail flush:** **F = 1 s**, best effort and not a write timeout (AD10 DR6).
- **Response drain:** one fixed **8 KiB** scratch buffer per worker (AD5 H5).
- **Diagnostics:** D = 2 048 entries, 64-byte payload excerpts, 512-byte cause excerpts, 1 KiB records.

**Validation maximums:** C ≤ 64, Q ≤ 1 048 576, S ≤ 64 MiB, and (Q + C) × S ≤ 1 GiB, all checked with overflow-safe arithmetic **before any long-lived resource is created** (work channel, workers, transport, client-lifetime context) **or any goroutine starts**. Ordinary temporary allocations needed to parse or report an invalid configuration are allowed.

The values were chosen as a **system**, not one by one:
- C bounds sockets and sets throughput (≈ C / latency).
- (Q + C) / C × latency estimates how long a healthy drain takes, compared with G.
- G sits inside common supervisor stop windows.
- S drives the retained-payload bound (Q + C) × S and the pending-input budget P.
- IdleConnTimeout sits below common receiver keep-alive timeouts.
- D holds one default failure burst (Q + C).

## Combined memory estimate (notifier-owned buffers; the Go runtime, goroutine stacks, `net/http` internals, TLS state, and the OS pipe buffer are excluded)

| Component | Defaults | Hard maximum |
| --- | --- | --- |
| Retained payload (Q + C) × S | 65 MiB | 1 GiB (product cap) |
| Work-channel buffer (Q + C) × 8 B | ≈ 8 KiB | ≈ 8 MiB |
| Pending input P | 1 MiB | 64 MiB + 64 B |
| Line assembly (S + 1 + terminator) | ≈ 64 KiB | ≈ 64 MiB |
| Reader read-ahead R | 64 KiB | 64 KiB |
| Diagnostic queue D × 1 KiB | 2 MiB | 2 MiB |
| Writer render buffer | 1 KiB | 1 KiB |
| Response-drain scratch C × 8 KiB | 128 KiB | 512 KiB |
| Connection registry, ≤ 256 B per entry × entries (added 2026-11-28; see below; entries ≤ C by construction) | C × 256 B = 4 KiB | C × 256 B = 16 KiB |
| **Total** | **≈ 68.3 MiB** (71 578 754 B) | **≈ 1.14 GiB** (1 219 053 122 B) |

## Transport-level bound (added 2026-11-27; not a notifier-owned buffer, not part of the total above)

| Component | Per in-flight attempt | Defaults (C = 16) | Hard maximum (C = 64) |
| --- | --- | --- | --- |
| Response headers read by the transport (`MaxResponseHeaderBytes = 64 KiB`, ADR-0005) | 64 KiB (HTTP/1); 64 KiB + 320 B (HTTP/2 header-list units) | ≈ 1 MiB | ≈ 4 MiB |

This replaces Go's implicit default of 10 MiB per response (≈ 640 MiB at C = 64). Headers above the limit end the attempt as a category-2 delivery error. The line-assembly row above is unchanged as a bound. The technical specification implements it as a **capacity** bound, `cap ≤ S + 1`, because the terminator is never stored.

## Connection registry and in-flight dials (added 2026-11-28; ADR-0005 amendment 2)

The library's transport-owned connection registry holds:
- one entry per **open socket**: the `trackedConn` wrapper plus its map slot;
- one entry per **in-flight dial**: a registry-owned cancel function and its context.

Each entry is estimated at **≤ 256 B** on 64-bit platforms. The implementing ticket confirms that figure with a benchmark and corrects this row if it is wrong.

| Quantity | Bound | Defaults (C = 16) | Hard maximum (C = 64) |
| --- | --- | --- | --- |
| Registry entries (open sockets + in-flight dials, at any instant) | **≤ C by construction**, through the registry's C-slot semaphore (OQ-8, decided 2026-11-28). Every underlying socket holds one of C slot tokens from before its dial until its underlying `Close` returns. | ≤ 16 entries, ≤ 4 KiB | ≤ 64 entries, ≤ 16 KiB |
| Why `MaxConnsPerHost = C` alone is not enough (rationale) | The transport frees a per-host slot **before** the socket closes: just before `conn.Close()` on HTTP/1, and on retirement on HTTP/2. Without the semaphore, up to 2C sockets were observed on HTTP/2, and that is not a bound. | — | — |
| Slot retention (transport trade-off) | A retiring connection holds its slot until its socket closes: up to `IdleConnTimeout` (30 s) after an idle `GOAWAY` on Go 1.26.11, and ≈ 0 on 1.27.4. Meanwhile only C − k new connections can open. Affected attempts fail at T, unsent. `IdleConnTimeout` and T are unchanged. | — | — |

- The registry adds **no** goroutine.
- It never creates connections. It tracks the ones the transport creates, delays a dial until a slot is free (observing the attempt deadline), and closes them all at shutdown.
- Before `Close` returns, every tracked socket is closed, and the registry is empty.
- The semaphore makes "≤ C sockets" a proven bound, and LIB-N4 is met by construction.

## Considered options

- **C ≤ 1 024 and a 4 GiB product cap** (first proposal). Rejected in favour of tighter hard limits.
- **A fixed P = 1 MiB.** Rejected: it breaks AC11 whenever S is configured above about 1 MiB.
- **A mandatory T < G validation rule.** Rejected: a caller may deliberately choose a short grace period.
- **Requiring tick interval I < IdleConnTimeout.** Rejected: a longer interval only costs connection reuse, not correctness.

## Consequences

- **Not guarantees.** The external facts behind these values are workload assumptions or configurable vendor defaults:
  - FD limits vary by OS, launcher, service manager, and container;
  - receiver latency is a sizing assumption;
  - Docker's 10 s and Kubernetes' 30 s stop windows are configurable.
  C ≤ 64 is a module maximum, not a guarantee against an unusually low inherited FD limit. A healthy drain within G is an estimate, not a promise.
- **The product cap often binds before the individual maximums.** With S = 64 MiB, only Q + C ≤ 16 is valid. With the default S, Q ≤ 16 368 (at C = 16).
