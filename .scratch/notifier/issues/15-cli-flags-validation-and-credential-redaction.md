# 15: CLI flags, validation and credential redaction

**What to build:** The full command line works: `-i`/`--interval`, `--grace-period`, `--timeout`, `--concurrency`, `--queue-capacity` and `--max-message-size` are parsed and passed through, positional arguments and every invalid value give exit 2 with a usage error before stdin is read and with no traffic, and `--help` prints usage to stdout. Credentials in `--url` reach the receiver as Basic auth over both HTTP and HTTPS and never appear in any output.

**Blocked by:** 04 (Configuration validation), 08 (HTTPS, HTTP/2, Basic auth and the header limit), 13 (Diagnostics reporter and failure accounting)

**Status:** completed

**Spec:** `.scratch/notifier/spec.md` §4.9, §4.10, §4.14, §5.4, §5.10

**Note:** The grace-period flag is parsed here. EXE-C3 is closed by ticket 16, because its behaviour needs signal handling.

## Acceptance criteria

- [x] **EXE-F5**: **Interval flag** (D23): Go duration syntax; default `5s`; `1ns` and `500ms` accepted; `0`, `-1s`, `abc` give exit 2. *Verified by:* U `TestCLI_Interval` + U `TestRun_Exit2Cases`
- [x] **EXE-C1**: **URL validation** (D23): each invalid URL gives exit 2 before stdin is read and with no HTTP traffic. *Verified by:* U `TestRun_URLValidation` (6 rejected, 2 accepted; unreachable URL starts)
- [x] **EXE-C2**: **Redacting credentials** (D23): with userinfo in `--url`, neither username nor password appears in any output. *Verified by:* Split per OQ-2: (1) Us `TestBasicAuthFromUserinfo_HTTPS` (library, in-memory TLS via cloned-roots hook: receiver gets `Authorization: Basic YWxpY2U6czNjcmV0`, request line has no userinfo); (2) S `TestSubprocess_HTTPSCredentialsRedacted` (`--url https://alice:s3cret@127.0.0.1:<port>/p` against an untrusted-cert TLS receiver → cat 2; neither `alice` nor `s3cret` in stdout/stderr); (3) S `TestSubprocess_HTTPAuthorizationReachesReceiver` (`http://alice:s3cret@…`: header received); plus S `TestSubprocess_NoCredentialsInOutput` (success, failure, timeout, usage-error, shutdown)
- [x] **EXE-C4**: **Tuning flags** (D23, D26): timeout, concurrency, queue capacity and maximum size reach the library unchanged. *Verified by:* U `TestCLI_TuningPassThrough` + U `TestRun_LibraryRejectsTuning` (exit 2, no traffic)
- [x] **EXE-C5**: **Positional arguments** (D23): exit 2 with a usage error; stdin is not read. *Verified by:* U `TestCLI_PositionalArgs` (never reads stdin)
- [x] **EXE-C6**: **Help** (D23): `--help` prints usage to stdout, nothing to stderr, exit 0; usage errors go to stderr. *Verified by:* U `TestRun_HelpAndUsageStreams`
- [x] **EXE-X3**: **Exit 2** (D20): missing or malformed URL, bad interval or grace period, any library construction error. *Verified by:* U `TestRun_Exit2Cases` (in-process pre-run; `httptest` count 0; stdin reader fails the test if read)

## Done when

- [x] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [x] Runtime code uses the standard library only.

## Comments

**2026-11-29: implemented and verified locally; committed on main, not pushed; CI pending.** Status stays `ready-for-agent` and the boxes stay unchecked until GitHub Actions passes.

**Decisions by the owner (2026-11-29):**
- **Seams:**
  - `cli.Parse` as a pure unit.
  - In-process `run(args, stdin, stdout, stderr)` for the pre-run paths, with a stdin that fails the test if it is read and an `httptest` receiver whose request count must stay 0. The §6 rows name these as unit tests of the in-process pre-run.
  - Subprocess `notify` for EXE-C2.
- **The shutdown scenario of `TestSubprocess_NoCredentialsInOutput` is included now.** It sends SIGINT after `READY`, with three lines committed and one notification in flight, and asserts only that no credential appears; it doesn't assert the exit status. Until ticket 16 installs the signal handler, Go's default action ends the child, so the check covers the output written before that. Once ticket 16 lands, the same test checks the real graceful shutdown with no edit; it already passes `--grace-period 100ms`.

**Scope:**
- **`cli`** now follows §4.10:
  - `--grace-period` (default 8s, must be ≥ 0), stored in `Options.Grace`;
  - `--timeout`, `--concurrency`, `--queue-capacity` and `--max-message-size`, passed through to `notifier.Config` as given (0 selects the library default; the library validates them);
  - the checks in the fixed order;
  - the full usage text: every flag with its default, "0 selects the library default" for the four tuning flags, the Basic-auth risk (D23 C2), and the exit codes.
- **`run`** needed no change: help already goes to stdout with exit 0, usage errors and library errors to stderr with exit 2, and the reader's S already comes from `--max-message-size` through `effectiveSize`.
- **Left for ticket 16:**
  - passing `Options.Grace` to `app.Run`, the signal channel, and EXE-C3 (`TestCLI_GracePeriod`, `TestLoop_GraceZero`);
  - the usage text's "130 or 143" and grace-period lines describe behaviour that ticket 16 implements. §4.10 asks the usage to list the exit codes, so they are there now.

**Tests:**

| Criterion | Test |
| --- | --- |
| EXE-F5 | `TestCLI_Interval`: the default is 5s; `1ns`, `500ms`, `-interval 1m` and `--i 2s` are accepted; `0`, `-1s`, `abc` and an empty value give a `UsageError`. `TestRun_Exit2Cases` covers interval 0, -1s and abc. |
| EXE-C1 | `TestRun_URLValidation`: missing, `not a url`, `/relative/path`, `ftp://host/x`, `http://` and `mailto:a@b` each give exit 2. Each failure carries its reason (`--url is required` or the library's "URL must be an absolute http or https URL with a non-empty host"), and its stderr never repeats the URL. Stdin is never read. `http://localhost:8080/notify` (nothing listens there) and `https://example.com/x?y=1` start the run, read the empty stdin and exit 0, with no connectivity check. |
| EXE-C2 | `TestBasicAuthFromUserinfo_HTTPS`, the library half, is ticket 08's. `TestSubprocess_HTTPSCredentialsRedacted`: `https://alice:s3cret@127.0.0.1:<port>/p --timeout 500ms` against `httptest.NewTLSServer`, whose certificate the child doesn't trust, with 3 lines. The result is exit 1, `failed_transport=3`, `delivered=0`. `TestSubprocess_HTTPAuthorizationReachesReceiver`: over HTTP, every one of the 3 requests carries `Authorization: Basic YWxpY2U6czNjcmV0`, with exit 0. `TestSubprocess_NoCredentialsInOutput` covers success (exit 0); failure (500, exit 1); timeout (a receiver that never answers, `--timeout 200ms`, exit 1); three usage errors (a bad interval, a rejected scheme, rejected tuning; exit 2); and shutdown by SIGINT. In every test, neither `alice`, `s3cret` nor their base64 appears in stdout or stderr. |
| EXE-C4 | `TestCLI_TuningPassThrough`: given values reach `Options.Library` unchanged; omitted or explicit 0 leaves 0; negative values are passed through, not rejected by `cli`. `TestRun_LibraryRejectsTuning`: `--timeout -1s`, `--concurrency -1` and 1 000 000, `--queue-capacity -1`, and `--max-message-size -1` and 1 GiB each give exit 2 with the library's error naming the field. Stdin is never read and there are no requests. |
| EXE-C5 | `TestCLI_PositionalArgs`: a positional argument after the flags, with flags after it, and before any flag each give exit 2 with "unexpected positional argument(s); input is read from stdin only". Stdin is never read and there are no requests. |
| EXE-C6 | `TestRun_HelpAndUsageStreams`: `-h`, `--help` and `-help` print the usage to stdout with nothing on stderr and exit 0. The usage holds every flag, the defaults (5s, 8s, and the library's 5s, 16, 1024 and 65536), "0 selects the library default" and the exit codes. A usage error (`--url` with no value) prints the error and the usage to stderr, nothing to stdout, and exits 2. |
| EXE-X3 | `TestRun_Exit2Cases`: a missing URL, a malformed URL, interval 0, -1s and abc, a negative and an unparsable grace period, a library construction error, and an unknown flag each give exit 2. Each prints a `notify: ` error and then the usage, with nothing on stdout, stdin never read, and no requests. |

**Support tests** (not named in §6):
- `TestCLI_GracePeriodParsing`: the default is 8s, 0 and 250ms are accepted, -1s and `soon` are rejected. It is named apart from EXE-C3's `TestCLI_GracePeriod`, which ticket 16 owns.
- `TestCLI_CheckOrder`: the §4.10 order of checks. Each case breaks two rules and must report the earlier one.
- `TestRun_TuningReachesTheRun`: the tuning flags take effect in a real in-process run.
  - With `--max-message-size 10`, an 11-byte line is reported as "line too large: 11 bytes exceeds max 10" and never sent.
  - With `--timeout 100ms`, a notification the receiver never answers fails in well under the 5 s default.

**Harness:** the Authorization check records headers with `newReceiver` (from ticket 14) and an `authHeaders` recorder. `fileInput` and `finished` are shared.

**Verification** (Go 1.26.11 and 1.27.4): all of these pass:
- gofmt, vet, build;
- `go test ./...`;
- `-race` × 3;
- 20 repeated runs;
- the `cli` tests 10 times under `-race`;
- the ticket-15 `run` and subprocess tests 5 times;
- LANG-1/2/3.

No test process was left afterwards.

**Mutation check** (Go 1.26.11, temporary edits to `cli.go`, `run.go` and the library's `transport.go`, all restored, all `./cmd/notify/...` and library tests). All 18 effective mutations were caught, and the no-op control passed.

| # | Mutation | Caught by |
| --- | --- | --- |
| C1 | a negative grace period accepted | GracePeriodParsing, Exit2Cases |
| C2 | grace default 0 | GracePeriodParsing |
| C3 | interval 0 accepted | Interval, Exit2Cases, CheckOrder |
| C4 | `--timeout` not passed through | TuningPassThrough, LibraryRejectsTuning, TuningReachesTheRun |
| C5 | `cli` rejects a negative concurrency itself | TuningPassThrough, Exit2Cases, LibraryRejectsTuning |
| C6 | positional arguments accepted | PositionalArgs, CheckOrder |
| C7 | `--url` presence checked before positional arguments | PositionalArgs, CheckOrder |
| C8 | the usage omits `--max-message-size` | HelpAndUsageStreams |
| C9 | queue capacity bound to concurrency | TuningPassThrough, LibraryRejectsTuning |
| C10 | `--max-message-size` not passed through | TuningPassThrough, LibraryRejectsTuning, TuningReachesTheRun |
| C11 | no `-i` short form | Interval and every test that passes `-i` |
| C12 | grace period checked before interval | CheckOrder |
| R1 | help to stderr | HelpAndUsageStreams |
| R2 | a parse error reported on stdout | PositionalArgs, Exit2Cases, HelpAndUsageStreams, URLValidation |
| R3 | the library's error printed with the URL | URLValidation, NoCredentialsInOutput |
| R4 | the reader uses the default size, not the flag | TuningReachesTheRun |
| R5 | help exits 2 | HelpAndUsageStreams |
| L2 | no Basic header from userinfo | BasicAuthFromUserinfo_HTTPS, Delivery_TargetsConfiguredURL, HTTPAuthorizationReachesReceiver |

**One mutation is equivalent and not counted:** L1, the userinfo left in the library's request URL. Go never puts userinfo on the request line, and the library's failure text never includes the URL, so nothing observable changes. Removing it in `New` (SD12) is defence in depth.

**Two first-run problems, both corrected:**
- R2 first wrote the usage to the test process's own stdout, which no test captures, so it was a flawed mutant. It was rewritten as the realistic bug: a parse error reported on stdout.
- L2 first failed to build and was rephrased.

**Review** (standards and spec axes). Fixed:
- tests for the order of checks, zero traffic for positional arguments, the reason for each URL rejection, and the defaults, the tuning sentence and the exit codes in the help;
- the usage wording follows GLOSSARY ("notifications in flight", "longest message");
- the grace-parsing test names its criterion;
- doc comments, and the names `testURL`, `runResult`, and `userinfoName`/`userinfoPassword`;
- the Authorization receiver built on `newReceiver`, with locked accessors, and the shared `fileInput` and `finished`.

Kept: two cases overlap between tests (`--concurrency -1`, missing URL), because each serves its own criterion.

**2026-11-29: CI green; ticket completed.**
- Commit on origin/main: `109f67d`, "Complete the command line: tuning and grace flags, usage, redaction tests (ticket 15)".
- GitHub Actions run #24 (attempt 1) for `109f67d`: https://github.com/ota-fayz/refurbed-notifier/actions/runs/46284721188.
- All four jobs succeeded, with all 15 steps green in each (gofmt, vet, build, test, race, LANG-1/2/3):
  - ubuntu-latest / Go 1.26.x
  - ubuntu-latest / Go 1.27.x
  - macos-latest / Go 1.26.x
  - macos-latest / Go 1.27.x
- Checked, 9 boxes in all:
  - all 7 acceptance criteria: EXE-F5, EXE-C1, EXE-C2, EXE-C4, EXE-C5, EXE-C6, EXE-X3;
  - both Done-when items.
- **The SIGINT case currently verifies credential redaction only.** The shutdown case of `TestSubprocess_NoCredentialsInOutput` checks that no credential appears in stdout or stderr after SIGINT. Until ticket 16 installs the signal handler, Go's default action ends the child, so this case does not verify graceful shutdown: not the drain, the grace period, the exit status 130, or the summary. That verification belongs to ticket 16 (EXE-C3 and its signal criteria). The same test then exercises the real shutdown path with no edit.
- The local verification and the mutation results above are unchanged: all 18 effective mutations caught, and the no-op control passed. The equivalent L1 is not counted.
