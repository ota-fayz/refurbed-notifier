# notifier

`notifier` is a Go library that delivers messages to one HTTP receiver, with bounded memory, bounded concurrency and a caller-driven shutdown. `notify` is a command that reads messages from standard input, one per line, and sends each one through the library.

The library's contract is in its package documentation (`go doc github.com/ota-fayz/refurbed-notifier`). This README covers the `notify` command.

## Build and run

Go 1.26 or later is required, and only the standard library is used.

```sh
go build -o notify ./cmd/notify

./notify --url http://localhost:8080/notify < messages.txt
tail -f events.log | ./notify --url https://receiver.example/notify -i 1s
```

Each line is sent as one `POST` whose body is exactly the line's bytes, with `Content-Type: text/plain; charset=utf-8`. Any 2xx response means delivered.

## Flags

| Flag | Default | Meaning |
| --- | --- | --- |
| `--url URL` | required | Receiver URL: absolute, `http` or `https`, with a host. |
| `-i`, `--interval DUR` | `5s` | Tick interval; must be greater than 0. |
| `--grace-period DUR` | `8s` | How long the drain may run after the first SIGINT or SIGTERM. `0` interrupts at once; negative is rejected. |
| `--timeout DUR` | `0` (library default `5s`) | Timeout of each delivery attempt. |
| `--concurrency N` | `0` (library default `16`, at most `64`) | Deliveries in flight at once, and the most sockets open to the receiver. |
| `--queue-capacity N` | `0` (library default `1024`, at most `1048576`) | Messages that can wait in the library while every delivery slot is busy. |
| `--max-message-size BYTES` | `0` (library default `65536`, at most 64 MiB) | Longest line in bytes; longer lines are skipped. |
| `-h`, `--help` | | Print the usage to stdout and exit 0. |

Durations use Go syntax (`500ms`, `5s`, `1m`). For the four tuning flags, `0` selects the library default, and the library validates the values. The settings must also satisfy (queue capacity + concurrency) × max message size ≤ 1 GiB. Positional arguments are rejected: input comes from stdin only.

## Lines

- A line ends at LF, which is removed. A CR directly before the LF is removed too (CRLF). A lone CR is content.
- A final line without LF is still a message. EOF right after an LF adds no empty message.
- Empty and whitespace-only lines are sent unchanged. Nothing is trimmed or filtered. An empty input sends nothing.
- A line longer than `--max-message-size` bytes (counted after removing the line ending) is reported as too large and skipped, without being held in memory or split. Reading continues with the next line.
- A line that is not valid UTF-8 is reported as invalid encoding and skipped. It is never altered.
- If reading stdin fails with an error other than EOF, the error is reported once, and input is treated as ended. The lines read before the error are still sent. An incomplete final line, the bytes after the last LF, is discarded: it is not sent and not counted as any outcome. Only the read error is counted, and if an incomplete final line was discarded, its report says so.

## Timing, EOF and backpressure

- `notify` reads stdin continuously. The first tick fires one interval after start, and later ticks follow at fixed multiples of the interval. At each tick, every line pending at that moment is submitted, one call per line. Ticks never overlap: if a tick overruns, missed ticks are folded into at most one.
- When the library's queue is full, the tick stops. The refused line and the rest stay pending, ahead of newer lines, and are submitted again from the refused line at the next tick. A line is admitted at most once, so no line is sent twice.
- Pending lines may hold at most max(1 MiB, S + 64) bytes, where S is the maximum message size; each line counts its length plus 64. When less than S + 64 of that budget is left, `notify` pauses reading stdin until lines leave the pending buffer, so a slow receiver slows down the program writing to stdin.
- At EOF, ticks go on until no line is pending. `notify` then closes the client and waits, with no deadline, until every admitted message has its outcome. Each attempt is bounded by `--timeout`. Then it exits.

## Ordering

No ordering is guaranteed. Lines are read and submitted in input order, but the dispatch of their deliveries, their arrival at the receiver, their completion, and the order of failure reports on stderr are all unspecified. A receiver must not rely on lines arriving in input order.

## Shutdown

- **First SIGINT or SIGTERM:** `notify` enters stopping input: no further line becomes pending and none is submitted. Lines still pending are counted as not submitted and reported in a single line. Messages already admitted get up to the grace period to be delivered. This also applies during the drain after EOF: the grace period then bounds what is left of it.
- **Second SIGINT or SIGTERM, of either kind:** the drain is interrupted at once. Deliveries in flight are cancelled and count as failed (`failed_transport`, outcome unknown); queued messages count as not attempted.
- **Later signals** change nothing.
- **Grace period expiry** interrupts the drain the same way. With `--grace-period 0` the first signal interrupts at once.
- The first shutdown signal decides the exit status (130 for SIGINT, 143 for SIGTERM), whatever follows.
- A stdin pipe whose writer stays open and silent never delays shutdown: a read blocked in the operating system is not waited for.
- Other signals keep Go's default behaviour. SIGQUIT prints a goroutine dump and exits 2; SIGHUP terminates the process. The one exception is SIGPIPE, which is absorbed so that writing to a closed stdout or stderr fails with `EPIPE` instead of killing the process.

**SIGKILL limitation.** SIGKILL, and any other termination that cannot be caught, bypasses graceful shutdown entirely. There is no drain, no outcome reports, and no summary, and the exit status is the operating system's (for SIGKILL, 137 from a shell).

**Supervisors.** Under a supervisor that sends SIGTERM and then SIGKILL after a deadline, set the grace period with a safety margin below that deadline. For example, Docker sends SIGKILL 10 s after SIGTERM by default, and Kubernetes waits 30 s. The default of 8 s leaves 2 s of Docker's window. After the drain, queued diagnostics get up to F = 1 s more before the summary. G + F (9 s with the defaults) is a nominal budget, not a guaranteed exit time: a write blocked on stderr can take longer.

## Exit status

| Code | Meaning |
| --- | --- |
| 0 | Every line was delivered, with no failure and no shutdown signal. An empty input also gives 0. |
| 1 | At least one failure: a non-2xx response, a failed or timed-out delivery, a not-attempted message, a line too large or not valid UTF-8, a line not submitted, or a stdin read error. |
| 2 | Invalid command line or configuration, found before any input is read. Nothing is sent. |
| 130 | Shutdown was started by SIGINT. This takes precedence over 1. |
| 143 | Shutdown was started by SIGTERM. This takes precedence over 1. |

Failures of diagnostic output never change the exit status.

## Output

stdout is used only by `--help`. A usage or configuration error prints `notify: <error>` and the usage to stderr and exits 2. During a run, every diagnostic goes to stderr, one line each, starting with `notify: `:

```text
notify: delivery failed: status 503 Service Unavailable; message (len=5) "hello"
notify: delivery failed: no valid response: <cause>; message (len=N) "…"
notify: not attempted (shutdown interrupted); message (len=N) "…"
notify: line too large: 70000 bytes exceeds max 65536; excerpt "…"...
notify: invalid UTF-8 at byte 3; excerpt "bad\xff"
notify: stdin read error: <cause>; incomplete final line discarded
notify: shutdown signal: 3 pending line(s) not submitted
notify: summary: delivered=10 failed_status=1 failed_transport=0 not_attempted=0 too_large=1 invalid_encoding=0 not_submitted=0 read_errors=0 details_suppressed=0 shutdown=none drain=completed
```

- An excerpt is at most the first 64 bytes of a message or line, so a longer message is never printed in full. Bytes outside printable ASCII, and `"` and `\`, are written as `\xNN`; `...` marks a cut excerpt.
- Detail lines are written by one writer goroutine through a queue of 2048. Delivery never waits for stderr. A detail that cannot be written, because the queue is full, the write fails, or the 1 s diagnostics window F has passed, is dropped and counted in `details_suppressed`. The counters are exact either way.
- The summary is always attempted, as the last line. `delivered` is admitted − `failed_status` − `failed_transport` − `not_attempted`. `not_submitted` counts lines that never reached the library, because a shutdown signal stopped input.
- `shutdown=` names the first shutdown signal, if any. `drain=interrupted` adds `cause="grace period expired"` or `cause="second signal"`.
- `notify` itself writes nothing else, and never changes Go's global logger. Go's `net/http` may, in rare cases, log on its own through that logger (for example, about unsolicited bytes on an idle connection). That output also goes to stderr, does not start with `notify: `, and is outside the guarantees above.

## Credentials and HTTPS

Credentials can be given in the URL: `https://user:password@host/path` is sent as a Basic `Authorization` header and removed from the request URL. They never appear in anything `notify` writes: its diagnostics, errors and summary leave the URL out or redact it. This does not cover what Go's `net/http` may log on its own (see Output). Basic auth is not encrypted by itself, so use `https`.

## Delivery semantics and limits

- **No retries and no durability:** each admitted line gets at most one delivery attempt (none if a shutdown interrupts it first), and nothing is stored on disk. A line refused because the library's queue is full was never admitted; it is retried at the next tick, so no duplicate can result.
- **`failed_transport` means unconfirmed, not unprocessed:** the receiver may or may not have processed the message, so resubmitting it can duplicate it. This is not exactly-once delivery.
- **Redirects** are never followed: a 3xx response counts as `failed_status`.
- **HTTP/2:** a receiver with a low effective HTTP/2 concurrent-stream limit may refuse requests before processing them. Such refusals count as `failed_transport` and are not retried. Where that limit is known, set `--concurrency` no higher than it, where practical; this is guidance, not a guarantee.
- **Proxies** come from `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY`.
- **Fixed limits:**
  - at most `--concurrency` sockets open to the receiver at once;
  - at most 64 KiB of each response body is read;
  - response headers are limited to 64 KiB;
  - idle connections close after 30 s.
- **Memory:** retained input is bounded:
  - pending lines, by the budget above;
  - admitted messages, by (queue capacity + concurrency) × max message size;
  - diagnostics, by 2048 records of at most 1 KiB.

  These bound what is retained, not total process memory.

## Repository layout

| Path | Contents |
| --- | --- |
| `*.go` at the root | The library, `package notifier`: one package whose responsibilities are split across files (`config.go`, `client.go`, `worker.go`, `transport.go`, `registry.go`, `shutdown.go`, …). |
| `*_test.go` at the root | The library's tests, one file per behaviour, such as `admission_test.go`, `delivery_test.go`, `response_body_test.go` and `shutdown_test.go`. |
| `harness*_test.go` | Shared test infrastructure, in each package that has it. These files contain no ordinary test functions; `cmd/notify/harness_test.go` also defines `TestMain`. |
| `export_test.go` | Test-only access to unexported code, compiled only into that package's tests. |
| `cmd/notify/` | The command: `main.go` and `run.go`, plus tests that re-run the test binary as the command in a child process. |
| `cmd/notify/internal/` | The command's private packages: `cli` (flags), `input` (line reading), `schedule` (ticks), `report` (diagnostics) and `app` (the event loop). |
| `docs/requirements.md` | Requirements: decisions D1–D29 and the acceptance criteria. |
| `docs/architecture.md` | Architecture decisions AD1–AD13 and their traceability. |
| `docs/adr/` | Architecture decision records. |
| `GLOSSARY.md` | Domain terms. |
| `.scratch/notifier/` | The technical specification (`spec.md`) and the implementation tickets (`issues/`). |
| `docs/agents/`, `CLAUDE.md` | Conventions for coding agents working in this repository. |
| `scripts/lang-checks.sh`, `.github/workflows/ci.yml` | Dependency and Go-version checks, and CI on Ubuntu and macOS with Go 1.26.x and 1.27.x. |
