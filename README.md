# notifier

An asynchronous HTTP notification library for Go, plus `notify`, a CLI that
sends each line of stdin as a notification on a configurable interval.
This is a solution to the refurbed backend take-home task "notifier" (back01).

- Go **1.25** (developed with go1.25.5), standard library only.
- Requirements and the interpretation choices are in [`docs/requirements.md`](docs/requirements.md).
- Design rationale is in [`docs/architecture.md`](docs/architecture.md).
- Implementation notes, verification log and a study guide are in [`docs/handoff.md`](docs/handoff.md).

## Project structure

```
notifier.go            library (package notifier): Client, Config, New, Notify, Close
notifier_test.go       library tests (httptest)
cmd/notify/main.go     CLI entry point: flags, signal handling, shutdown
cmd/notify/forward.go  CLI core: line reader + interval-paced submission loop
cmd/notify/*_test.go   CLI tests (including a real-SIGINT subprocess test)
docs/                  requirements, architecture, handoff
```

## Architecture in one paragraph

`Notify` places a message on a bounded queue (a buffered channel) and returns
at once. If the queue is full it returns `ErrQueueFull` instead of blocking or
dropping. A fixed pool of worker goroutines takes messages from the queue and
POSTs them through one shared `http.Client`, whose transport caps connections
at the worker count. That caps in-flight requests, open sockets and buffered
memory. Failures are reported per message to an `OnError` callback. `Close(ctx)`
stops intake, drains accepted work, and on deadline cancels in-flight requests
and reports everything undelivered. The CLI reads stdin on a goroutine,
buffers lines, and on each tick submits every line read since the previous
tick. Lines rejected with `ErrQueueFull` are retried in order on the next tick.

## Build and test

```bash
go build -o notify ./cmd/notify   # binary
go test ./...                     # all tests
go test -race ./...               # with the race detector
go vet ./...
```

## CLI usage

```
usage: notify --url=URL [<flags>]

  --url string                 destination URL (required)
  -i, --interval duration      notification interval (default 5s)
  --shutdown-timeout duration  time allowed to deliver accepted notifications on shutdown (default 10s)
  --help                       show usage
```

Examples:

```bash
notify --url http://localhost:8080/notify < messages.txt
printf 'deploy started\ndeploy finished\n' | notify --url http://localhost:8080/notify -i 1s
tail -f events.log | notify --url=http://localhost:8080/notify --interval=500ms   # Ctrl-C to stop
```

Behaviour:

- Every interval, all lines read since the previous tick are submitted, one POST per line. The first submission happens one interval after start.
- Empty lines are sent as empty messages. `\r\n` endings are stripped. A final line without a newline is sent.
- Lines longer than 64 KiB are skipped and reported on stderr with their line number. Nothing is truncated.
- Lines are submitted in input order. They are delivered concurrently (8 workers), so they may arrive out of order.
- Delivery failures are printed to stderr: `notify: delivery failed: <error> (message: "...")`.
- After EOF the program finishes submitting, waits for every delivery to finish, however long that takes (each request is bounded by a 10s timeout), and exits.
- Throughput is paced by the interval. Each tick submits at most the free space in the library queue (1024), and the CLI buffers at most 1024 further lines before it stops reading stdin. A very large file at the default 5s interval therefore takes about 5s per 1024 lines. Use a shorter `-i` for bulk input.
- Exit codes: `0` means everything was delivered, `1` means at least one line was not delivered (failed, oversized, or unsent at interrupt), `2` means a usage error.

## Library usage

```go
client, err := notifier.New(notifier.Config{
	URL: "http://localhost:8080/notify",
	// Optional; zero values use the defaults listed below.
	Workers:   8,
	QueueSize: 1024,
	OnError: func(msg string, err error) {
		var se *notifier.StatusError
		if errors.As(err, &se) {
			log.Printf("server rejected %q with %d", msg, se.StatusCode)
			return
		}
		log.Printf("delivering %q failed: %v", msg, err)
	},
})
if err != nil {
	log.Fatal(err)
}

switch err := client.Notify("order 42 shipped"); {
case err == nil:
	// Accepted: queued for delivery (not yet delivered).
case errors.Is(err, notifier.ErrQueueFull):
	// Overloaded: the message was NOT accepted. Retry later or shed load.
default:
	// ErrClosed or ErrMessageTooLarge.
}

ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
defer cancel()
if err := client.Close(ctx); err != nil {
	// The deadline hit: remaining messages were reported to OnError.
}
```

### Configuration and defaults

| Field | Default | Meaning |
|-------|---------|---------|
| `URL` | required | absolute `http`/`https` URL |
| `Workers` | 8 | concurrent requests and maximum connections to the host |
| `QueueSize` | 1024 | accepted messages waiting for a worker |
| `RequestTimeout` | 10s | per-request deadline (connect, send, read response) |
| `MaxMessageSize` | 64 KiB | larger messages are rejected with `ErrMessageTooLarge` |
| `OnError` | `log.Printf` | per-message failure callback; runs on worker goroutines and must be concurrency-safe |
| `HTTPClient` | own client | override the HTTP client; you then own its connection limits and redirect policy |

## Error reporting semantics

- `Notify` returning `nil` means **accepted**, not delivered.
- Every accepted message ends in exactly one outcome: a 2xx response, or one `OnError(msg, err)` call.
- The `err` passed to `OnError` is one of:
  - a transport error;
  - `context.DeadlineExceeded` (request timeout);
  - `*notifier.StatusError` (non-2xx response);
  - an error matching `notifier.ErrAborted` (`errors.Is`), meaning the message was queued or in flight when `Close`'s deadline expired.
- Redirects are not followed: a 3xx is a `*StatusError`. Following a 301/302/303 would turn the POST into a body-less GET.
- Rejected messages (`ErrQueueFull`, `ErrClosed`, `ErrMessageTooLarge`) are never passed to `OnError`. The caller already received the error.
- Failed deliveries are not retried. Retry policy belongs to the caller.

## Backpressure

- **Library:** the queue is bounded. When it is full, `Notify` fails fast with `ErrQueueFull` and never blocks or drops silently.
- **CLI:** a rejected line stays at the head of a pending buffer and is retried on the next tick. When that buffer holds 1024 lines, the CLI stops reading stdin, so the producer feeding the pipe is throttled by the OS.

## Graceful shutdown

- **Library:** `Close(ctx)` rejects new messages (`ErrClosed`) and delivers everything already queued. If `ctx` expires, it cancels in-flight requests and reports each undelivered message to `OnError`. It returns once all workers have exited. It is safe to call concurrently and repeatedly.
- **CLI:** on SIGINT (or SIGTERM), `notify` stops reading stdin, even if no EOF arrives. Lines already read but still waiting for a tick are not sent; their count is reported. Accepted notifications get `--shutdown-timeout` to finish, and anything aborted is reported. The deadline also applies when the signal arrives during the post-EOF drain. A second SIGINT exits immediately.
