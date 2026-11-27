# 15: CLI flags, validation and credential redaction

**What to build:** The full command line works: `-i`/`--interval`, `--grace-period`, `--timeout`, `--concurrency`, `--queue-capacity` and `--max-message-size` are parsed and passed through, positional arguments and every invalid value give exit 2 with a usage error before stdin is read and with no traffic, and `--help` prints usage to stdout. Credentials in `--url` reach the receiver as Basic auth over both HTTP and HTTPS and never appear in any output.

**Blocked by:** 04 (Configuration validation), 08 (HTTPS, HTTP/2, Basic auth and the header limit), 13 (Diagnostics reporter and failure accounting)

**Status:** ready-for-agent

**Spec:** `.scratch/notifier/spec.md` §4.9, §4.10, §4.14, §5.4, §5.10

**Note:** The grace-period flag is parsed here. EXE-C3 is closed by ticket 16, because its behaviour needs signal handling.

## Acceptance criteria

- [ ] **EXE-F5**: **Interval flag** (D23): Go duration syntax; default `5s`; `1ns` and `500ms` accepted; `0`, `-1s`, `abc` give exit 2. *Verified by:* U `TestCLI_Interval` + U `TestRun_Exit2Cases`
- [ ] **EXE-C1**: **URL validation** (D23): each invalid URL gives exit 2 before stdin is read and with no HTTP traffic. *Verified by:* U `TestRun_URLValidation` (6 rejected, 2 accepted; unreachable URL starts)
- [ ] **EXE-C2**: **Redacting credentials** (D23): with userinfo in `--url`, neither username nor password appears in any output. *Verified by:* Split per OQ-2: (1) Us `TestBasicAuthFromUserinfo_HTTPS` (library, in-memory TLS via cloned-roots hook: receiver gets `Authorization: Basic YWxpY2U6czNjcmV0`, request line has no userinfo); (2) S `TestSubprocess_HTTPSCredentialsRedacted` (`--url https://alice:s3cret@127.0.0.1:<port>/p` against an untrusted-cert TLS receiver → cat 2; neither `alice` nor `s3cret` in stdout/stderr); (3) S `TestSubprocess_HTTPAuthorizationReachesReceiver` (`http://alice:s3cret@…`: header received); plus S `TestSubprocess_NoCredentialsInOutput` (success, failure, timeout, usage-error, shutdown)
- [ ] **EXE-C4**: **Tuning flags** (D23, D26): timeout, concurrency, queue capacity and maximum size reach the library unchanged. *Verified by:* U `TestCLI_TuningPassThrough` + U `TestRun_LibraryRejectsTuning` (exit 2, no traffic)
- [ ] **EXE-C5**: **Positional arguments** (D23): exit 2 with a usage error; stdin is not read. *Verified by:* U `TestCLI_PositionalArgs` (never reads stdin)
- [ ] **EXE-C6**: **Help** (D23): `--help` prints usage to stdout, nothing to stderr, exit 0; usage errors go to stderr. *Verified by:* U `TestRun_HelpAndUsageStreams`
- [ ] **EXE-X3**: **Exit 2** (D20): missing or malformed URL, bad interval or grace period, any library construction error. *Verified by:* U `TestRun_Exit2Cases` (in-process pre-run; `httptest` count 0; stdin reader fails the test if read)

## Done when

- [ ] `go vet`, `go test ./...` and `go test -race ./...` pass on Go 1.26 and 1.27.
- [ ] Runtime code uses the standard library only.
