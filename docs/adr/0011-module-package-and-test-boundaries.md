# One module, library at the root, executable internals behind Go's internal rule

Status: accepted (AD11)

**Layout:**
- **One module:** `github.com/ota-fayz/refurbed-notifier` (verified from `git remote get-url origin`), `go 1.26`, standard library only at runtime.
- **The library** is the root package `package notifier`, a single package whose responsibilities are split across files. Importers use the module path itself, with no extra path segment.
- **The executable** is `cmd/notify`: a thin `main.go`, `run.go` with `run(args, stdin, stdout, stderr) int`, and the private packages `internal/{app, cli, input, schedule, report}`.

**Dependency direction:**
- Go's `internal` rule makes the executable's packages unimportable by the library.
- `input` and `schedule` don't import `notifier`.
- `app` depends only on a consumer-defined `Notify` / `Close` interface. To classify results it also references exactly four public sentinels: `ErrQueueFull`, `ErrClosed`, `ErrMessageTooLarge`, and `ErrInterrupted` (whether Close's drain was interrupted). It never names `*notifier.Client`. *(Clarified 2026-11-29: this is not a public API change.)*
- Subprocess tests re-run the test binary through the same `run` path.

**Why:** the compiler enforces the boundaries the design depends on:
- LIB-F1 and EXE-F1 (library independence, public API only);
- AD5 H2 (the test hook stays private);
- the AD7–AD10 components, each with a pure, separately testable core.

The design also keeps the shared-mutex invariants of AD2/AD3 inside one unexported package.

## Considered options

- **Library in a `notifier/` subdirectory, so the import path matches the package name.** Rejected. Go derives the imported identifier from the `package` clause, so a root `package notifier` under a path ending in `refurbed-notifier` needs no alias. The convention isn't worth an extra path segment.
- **Separate modules for library and executable.** Rejected. With no third-party dependencies there's nothing to isolate, and it would add `replace` directives and version coordination.
- **Library sub-packages.** Rejected. They would split the single admission mutex's invariants across package boundaries.
- **Everything in `package main`.** Rejected. It would lose compiler-enforced boundaries between components.
- **A `go build` step in `TestMain`.** Rejected in favour of re-running the test binary.

## Consequences

- No public interface or mock-only API is added to the library. Executable unit tests fake the consumer-defined interface, and end-to-end tests use the real client against a real HTTP receiver.
- Every entry path (production `main` and the subprocess test helper) registers the SIGPIPE sink before any output (AD10 DR7).
