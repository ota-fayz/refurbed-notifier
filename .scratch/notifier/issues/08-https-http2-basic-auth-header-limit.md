# 08: HTTPS, HTTP/2, Basic auth and the header limit

**What to build:** The client works over HTTPS with HTTP/1 and HTTP/2 both enabled (`Protocols` built with its setters). It sends `Authorization: Basic` derived from the URL's userinfo while the request line never contains userinfo, and it enforces `MaxResponseHeaderBytes = 64 KiB`. This adds the in-memory TLS harness (the cloned `tlsClientConfig` seam) and the adversarial-receiver suite.

**Blocked by:** 02 (Toolchain spikes S1–S4), 07 (Bounded response-body handling)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.6, §4.8, §5.3, §5.10

**Note:** This ticket also delivers the library half of EXE-C2 (`TestBasicAuthFromUserinfo_HTTPS`). EXE-C2 itself is closed by ticket 15.

## Acceptance criteria

- [ ] **LIB-X2**: **No operational panics** (D14): adversarial receivers (malformed status, reset, oversized headers, endless body, redirect loop) never cause a panic. *Verified by:* Us `TestAdversarialReceivers_NoPanic` (malformed status, reset, endless, trickle, redirect loop, malformed `Location`) + Us `TestOversizedResponseHeaders` (HTTP/1 and HTTP/2 over in-memory TLS: ≈ 128 KiB of headers → cat 2, no panic; ≈ 16 KiB → classified by status) + U `TestClose_NilContext` (before, during, and after shutdown)

## Done when

- [ ] `TestBasicAuthFromUserinfo_HTTPS` passes (library half of EXE-C2).
- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
