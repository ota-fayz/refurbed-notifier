# 02: Toolchain spikes S1–S4

**What to build:** Evidence, on Go 1.26.x and 1.27.x, for the four toolchain assumptions the test strategy depends on. Each result, and any fallback taken, is recorded in this ticket's Comments so later tickets can rely on it. Throwaway spike code is not merged.

**Blocked by:** None (can start immediately)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §5.5, §5.6

## Done when

- [ ] S1: `net.Pipe` plus `http.Transport` (HTTP/1, and TLS plus HTTP/2 with test roots) under `synctest`: the bubble exits cleanly and fake time drives the attempt deadline. On failure, record the real-time loopback fallback (§5.6).
- [ ] S2: Go 1.27 asynchronous body cleanup after an early `Body.Close` (size and time limits); record the LIB-T1 wait bound.
- [ ] S3: the D3 transport retry rule (`shouldRetryRequest`) is unchanged on 1.27. On a change, flag it to the requirements owner.
- [ ] S4: `MaxResponseHeaderBytes = 64 KiB` is enforced on HTTP/1 and HTTP/2 (TLS): headers well above fail as category 2, well below succeed. On failure, record the version qualification.
- [ ] Results recorded under `## Comments`.
