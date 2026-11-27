# 10: Library hardening and package docs

**What to build:** The library is ready for outside callers. Package documentation covers RoundTrip without redirects, Basic auth, the header limit, the defaults and maximums. A runnable `ExampleNew` uses only the public API. Notifier-owned code is proven silent, and a panicking handler crashes the process instead of being swallowed.

**Blocked by:** 04 (Configuration validation), 08 (HTTPS, HTTP/2, Basic auth and the header limit), 09 (Shutdown under deadlines)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.2, §4.15, §5.3

## Acceptance criteria

- [ ] **LIB-F1**: The library is importable and usable by a program other than the bundled executable, with no dependency on it. *Verified by:* `ExampleNew` in external `notifier_test` (public API only) · CI LANG-1
- [ ] **LIB-H4**: **Notifier-owned code is silent** (D13, D29): no output and no change to the global logger in any scenario. *Verified by:* Us `TestSilence_Capture` + St `TestSilence_Static` + U `TestSilence_GlobalLoggerUnchanged`
- [ ] **LIB-X1**: **Handler panic is not swallowed** (D14): a panicking handler terminates the process with Go's panic output. *Verified by:* S `TestHandlerPanic_TerminatesProcess` (§5.3)

## Done when

- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
