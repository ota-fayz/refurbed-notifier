# Requirements: notifier (back01)

Status: **Requirements engineering complete** (2026-11-27). 29 decisions (D1–D29), 117 acceptance criteria, no open questions or reconciliation items. Architecture-phase clarifications and amendments (D3, D4, D24, D26, EXE-B2, EXE-G5, LIB-F3a) are marked inline with their date and AD reference. Technical-specification clarifications T1 (D17 point 3 / EXE-E4: partial line at a read error) and T2 (LIB-L8 scope) are recorded in §3.3 and marked inline; they change no decision text and weaken no criterion. Toolchain-spike clarifications F1 (connection registry; no requirement change) and F2 (D3: non-replayable request bodies), the OQ-7 decision (HTTP/2 stream-limit refusals are category 2, with no retry and no "safe to resubmit" claim), and the OQ-8 decision (a strict socket bound C through a slot semaphore) are recorded in §3.4 and marked inline (2026-11-28). They also change no decision text and weaken no criterion. These requirements remain **normative**. The mechanisms selected to meet them, and the rejected alternatives, are recorded and mapped in `docs/architecture.md` (AD1–AD13) and `docs/adr/`.

Source of truth: `refurbed_-_Backend_take_home_assignment.pdf` (1 page). Quotes below are verbatim.

How to read this document:

- **Section 1** lists only what the PDF says. Nothing in it is interpretation.
- **Section 2** gives testable acceptance criteria, grouped by area. Each one names the decision(s) it comes from.
- **Section 3** maps every question raised to the decision that resolved it, and lists items still needing reconciliation.
- **Section 4** holds decisions only after they have been discussed and agreed.
- **Section 5** separates real requirements from engineering solutions that are easy to mistake for requirements.
- **Section 6** lists the technical concepts the design relies on.

---

## 1. Explicit requirements (from the PDF)

### 1.1 Library: functional

| ID     | Requirement | PDF quote |
| ------ | ----------- | --------- |
| LIB-F1 | The deliverable includes a library implementing an HTTP notification client. | "Write a library that implements an HTTP notification client." |
| LIB-F2 | A client is configured with a destination URL. | "A client is configured with a URL to which notifications are sent." |
| LIB-F3 | The client exposes a function that accepts messages. | "It implements a function that takes messages and notifies about them" |
| LIB-F4 | Notifying means sending an HTTP `POST` to the configured URL. | "by sending HTTP POST requests to the configured URL" |
| LIB-F5 | The message content is carried in the request body. | "with the message content in the request body." |
| LIB-F6 | The caller can handle notification failures. | "Allow the caller to handle notification failures in case any requests should fail." |

### 1.2 Library: non-functional

| ID     | Requirement | PDF quote |
| ------ | ----------- | --------- |
| LIB-N1 | The notify operation does not block the caller. | "This operation should be non-blocking for the caller." |
| LIB-N2 | Spikes (many messages arriving at once) are handled. | "A great number of messages might arrive at once, so make sure to handle spikes in notification activity" |
| LIB-N3 | The receiving service is not overloaded. | "don't overload the event-handling service" |
| LIB-N4 | The process does not exhaust its file descriptors. | "or exhaust your file descriptors." |
| LIB-N5 | Sending is efficient: requests are not sent one after another. | "But be efficient and don't just send requests serially." |

### 1.3 Executable: functional

| ID     | Requirement | PDF quote |
| ------ | ----------- | --------- |
| EXE-F1 | The deliverable includes a small program that uses the library. | "Write a small program that uses the library above." |
| EXE-F2 | The program reads from standard input. | "It should read stdin" |
| EXE-F3 | Each input line is one message. | "Each line should be interpreted as a new message that needs to be notified about." |
| EXE-F4 | New messages are sent every interval. | "and send new messages every interval" |
| EXE-F5 | The interval is configurable. | "(should be configurable)" |
| EXE-F6 | The program shuts down gracefully on SIGINT. | "The program should implement graceful shutdown on SIGINT." |

### 1.4 Executable: illustrative interface (not normative)

The PDF says the usage text is "for clarification purposes (the solution doesn't have to reproduce this output)". It hints at, but does not require:

- a `--url=URL` flag that appears mandatory (`usage: notify --url=URL [<flags>]`)
- a `-i, --interval` flag with a default of `5s`, written as a duration
- a `--help` flag (the `--help-long` / `--help-man` wording is typical of the Go `kingpin` library, but no library is required)
- input supplied by redirecting a file: `notify --url http://localhost:8080/notify < messages.txt`

(How we interpreted these: D23.)

### 1.5 Not specified by the PDF at all (each now covered by a decision)

- implementation language (D27)
- message encoding, `Content-Type`, and what counts as a "failure" (D4, D10, D21)
- retries, timeouts, ordering, and delivery guarantees (D3, D5, D8)
- behaviour when stdin reaches EOF (D17)
- what "graceful" includes (D6, D7, D18, D24)
- tests, documentation, and packaging (D27; the rest belongs to later phases)

---

## 2. Acceptance criteria

Criteria describe observable behaviour, not mechanisms. "Receiver" means the HTTP server at the configured URL. Every criterion is **firm**.

### Library: core contract

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| LIB-F1 | The library can be imported and used by a program other than the bundled executable, with no dependency on the executable.                                                                                       | firm              |
| LIB-F2 | Given a client configured with URL `U`, every notification request it makes targets exactly `U`. Given a receiver that answers with any 3xx and a `Location` header, no request is ever made to that location (D4). | firm (D4) |
| LIB-F3 | **Notify shape** (D12): one notify call takes exactly one `[]byte` message and returns either nil (admitted) or a distinguishable admission error (queue full / client closed / message too large). Admission errors never invoke the handler. | firm (D12) |
| LIB-F3a | **Admission-error precedence** (D11, D12; architecture AD4 P8, 2026-11-27): Notify checks in this order: (1) `len(message) > S` → message too large, whatever the client state or capacity; (2) client not open → client closed; (3) admission budget Q + C full → queue full; (4) otherwise admitted (nil). Verified for every combination, including: an oversized message on a closed client → message too large; a valid message on a closed client → client closed; a valid message on an open, full client → queue full; a valid message on an open client with capacity → nil. | firm (D11, D12, AD4) |
| LIB-F4 | Every request the client makes uses method `POST`.                                                                                                                                                               | firm              |
| LIB-F5 | **Raw body** (D10): for content `m` that includes non-UTF-8 bytes, `\r\n`, NUL bytes, and the empty message, the receiver gets a body byte-identical to `m`. | firm (D10) |

### Library: admission and delivery errors

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| LIB-F6a | **Admission error** (D1): when the client is at capacity, the notify call returns an explicit admission error to the caller immediately. The message is not admitted, and the caller still holds it.                | firm (D1) |
| LIB-F6c | **Error-stage separation** (D2): an admission error is observable only through the notify call's return value. A delivery error is observable only through the handler. No message produces both. | firm (D2) |
| LIB-F6b | **Delivery error** (D2, D4): given an admitted message whose attempt fails as defined by D4, the caller-supplied handler is invoked exactly once for that message, with the payload snapshot and a cause showing the category. It is never invoked for a delivered message. | firm (D2, D4) |
| LIB-F6e | **One application-level attempt** (D3): given a receiver that fails every request, each admitted message produces exactly one POST issued by the library, followed by exactly one handler invocation. The library never issues a second POST for the same admission. | firm (D3) |
| LIB-F6f | **Success classification** (D4, AD5): for each status code in a sample covering 200, 201, 204, 299, 301, 302, 307, 308, 400, 404, 429, 500, 503, **when body handling reaches EOF or the drain limit `L`**: any 2xx produces no handler call, and any other status produces exactly one delivery error in the "non-2xx response" category carrying that exact status code. **A body-read failure before EOF or `L` takes precedence** and is category 2, even for a non-2xx status (see LIB-B4). | firm (D4, AD5) |
| LIB-F6g | **No-response classification** (D4, D5): given (a) a closed port, (b) a receiver that accepts the connection and never answers, and (c) a receiver that closes the connection mid-response, each produces exactly one delivery error in the "no valid response" category, which the caller can tell apart from the non-2xx category. | firm (D4, D5) |
| LIB-F6h | **Attempt time limit** (D5): given a receiver that accepts connections and never answers, and a configured timeout `T`, each admitted message produces exactly one category-2 delivery error no later than about `T` after its attempt started. | firm (D5) |
| LIB-F6i | **Timeout configuration** (D5): a timeout of zero selects the documented default, a negative value is rejected when the client is constructed, and a positive value is applied as given. | firm (D5) |
| LIB-F6d | **Bounded handler concurrency** (D2): with a handler that blocks forever and a burst of failures, the number of handler invocations running at once never exceeds the sending concurrency bound. The library creates no extra goroutines per failure. | firm (D2) |
| LIB-B1 | **Complete bodies** (AD5 H5): 2xx and non-2xx responses with an **empty** body and with a **complete small** body are classified by status: delivered, or category 1 with the exact code. | firm (D4, AD5) |
| LIB-B2 | **Body exactly at `L`** (AD5 H5): a response whose body is exactly `L` bytes is classified by status (delivered / category 1). | firm (D4, AD5) |
| LIB-B3 | **Body larger than `L`** (AD5 H5): a response whose body is larger than `L` is classified by status. The library reads no more than `L` bytes at application level and then closes the body. Whether the connection is reused is **not** asserted (it depends on the Go version). | firm (D4, AD5) |
| LIB-B4 | **Read failure before `L`** (AD5 H5): for a **2xx** and for a **non-2xx** response, a connection reset or truncated body before EOF or `L` produces exactly one **category-2** delivery error (never delivered, never category 1). | firm (D4, AD5) |
| LIB-B5 | **Timeout during body read** (D5, AD5 H4): a receiver that sends headers and then stalls mid-body produces exactly one category-2 delivery error no later than about `T` after the attempt started, with a cause matching `context.DeadlineExceeded`. | firm (D5, AD5) |
| LIB-B6 | **Redirect body closed** (D4, AD5 H3): after a 3xx response with a body, the response body is closed, no request is made to `Location`, and no connection or goroutine is leaked (checked at the in-memory dial hook and with `synctest`). | firm (D4, AD5) |
| LIB-B7 | **Slow trickle and endless body** (AD5 H5, LIB-X2): a body trickling one byte at a time, and an endless body, each end within about `T` (trickle) or after `L` bytes (endless). No panic, bounded memory, one outcome each. | firm (D5, AD5) |
| LIB-B8 | **No body retention** (AD5 H5, H6): response-body bytes never appear in any `Failure`, `HTTPStatusError`, or `TransportError` value or error text, and no body buffer is kept after classification. | firm (AD5) |
| LIB-T1 | **No pooled connection after close** (AD5 H7, LIB-N4): after close returns, every connection opened through the dial hook is closed (allowing, within a bounded wait, for the transport's own asynchronous body cleanup). Verified on Go 1.26 and 1.27. | firm (AD5) |

### Library: non-blocking, spikes, resources, ordering

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| LIB-N1 | Given a receiver that never responds **and a client already at full capacity**, a call to the notify function still returns within a small time bound that does not depend on receiver latency or on free capacity. | firm (D1) |
| LIB-N2 | Given a burst of `N` messages submitted at once, with `N` far larger than capacity: (a) the client neither crashes nor deadlocks; (b) its memory use stays bounded no matter how large `N` is; (c) every submitted message is either refused with an admission error, or admitted and then reaches **exactly one** terminal outcome (delivered, delivery failed, not attempted). None are silently lost. | firm (D1, D6) |
| LIB-N3 | **Bounded in-flight attempts** (D9): given a configured concurrency limit `C`, a receiver that holds every request open, and a burst of `N ≫ C` messages, the number of in-flight delivery attempts observed at the receiver never exceeds `C`. With `C` set to zero the documented default applies; a negative `C` is rejected at construction. | firm (D9) |
| LIB-N4 | **Bounded connections** (D9): under any burst size and any receiver behaviour (slow, hanging, fast), the number of TCP connections the client opens to the receiver, **both active and idle**, stays below a finite bound that does not grow with `N`. This is verified separately from LIB-N3, not inferred from it. | firm (D9) |
| LIB-N5 | Given a receiver with per-request latency `d` and a burst of `N > 1` messages, more than one request is observed in flight at the same time, and total completion time is well below `N × d`.                  | firm              |
| LIB-O1 | **No ordering contract** (D8): the public documentation of the library and the executable states that dispatch, arrival, completion, and handler-invocation order are unspecified. No test or documented behaviour relies on FIFO order. | firm (D8) |

### Library: payload, size, queue capacity

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| LIB-P1 | **Snapshot** (D10): after notify returns, overwriting the caller's original slice does not change the body the receiver later gets, nor the content passed to the handler. | firm (D10) |
| LIB-P2 | **Content-Type** (D10): with no configuration, every request carries `Content-Type: application/octet-stream`. A configured valid media type is sent as given. An invalid media type is rejected at construction. | firm (D10) |
| LIB-P3 | **Maximum size** (D11): with a configured maximum `S`, a message of exactly `S` bytes is admitted; a message of `S+1` bytes is refused at once with a message-too-large admission error, and the receiver never sees it. Zero selects the finite default; a negative value is rejected at construction. | firm (D11) |
| LIB-P4 | **Bounded admission allocation** (D11, AC1): with many goroutines calling notify concurrently against a full queue, the library does not retain or accumulate payload copies for refused messages. Retained payload bytes stay within `(Q + C) × S`. | firm (D11) |
| LIB-NIL1 | **nil vs empty: admission** (D25): across a free queue, a full queue, and a closed client, `notify(nil)` and `notify([]byte{})` return identical results (nil / queue full / client closed). Neither panics. | firm (D25) |
| LIB-NIL2 | **nil vs empty: body** (D25): when admitted, both produce an HTTP POST whose body is empty (`Content-Length: 0` or an equivalent empty body). | firm (D25) |
| LIB-NIL3 | **nil vs empty: failure report** (D25): with a failing receiver, the handler gets a payload with `len == 0` for both. Tests assert only on length and content, never on nil-ness. | firm (D25) |
| LIB-NIL4 | **nil takes a place in the admission budget** (D25, D26): with all `C` workers occupied and queue capacity `Q`, `Q` additional admitted nil messages exhaust the budget, and the next notify returns queue full. | firm (D25) |
| LIB-Q1 | **Queue capacity configuration** (D26): with all `C` workers occupied (a receiver holding every request open), capacity `0` (or omitted) admits exactly the documented default number of additional messages before queue full, and a positive `Q` admits exactly `Q` additional messages. A negative value is rejected at construction (and LIB-H3 applies). | firm (D26) |
| LIB-Q2 | **Q counts waiting, not in-flight** (D26): with concurrency `C`, queue capacity `Q`, and a receiver that holds every request open, exactly `Q + C` notify calls are admitted (`C` in flight, `Q` waiting), and the `(Q + C + 1)`-th returns queue full. When one admitted message's terminal outcome completes (including its handler's return, if it has one), exactly one more admission becomes possible. Exactness doesn't depend on scheduler timing (D26 as clarified by AD2). | firm (D26) |
| LIB-Q3 | **Count, not bytes** (D26): with all `C` workers occupied and queue capacity `Q`, `Q` additional empty messages and `Q` additional messages of size `S` each exhaust the admission budget equally. | firm (D26) |

### Library: lifecycle and shutdown

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| LIB-L1 | **Closed-client admission** (D6): after close has started, every notify call returns a closed-client admission error immediately, whether or not the drain has finished. | firm (D6) |
| LIB-L2 | **Full drain** (D6): given a healthy receiver, `K` admitted messages, and a shutdown context that does not expire, close returns only after all `K` are delivered, and it reports "drain completed". | firm (D6) |
| LIB-L3 | **Interrupted drain** (D6): given a receiver that never answers, more admitted messages than can be in flight, and a shutdown context that expires: every in-flight message gets exactly one delivery-failed outcome (category 2); every queued message gets exactly one not-attempted outcome, distinguishable from delivery errors, and the receiver never sees an HTTP request for it; close reports "interrupted". | firm (D6) |
| LIB-L4 | **Outcome invariant** (D6): across any mix of receiver behaviour and shutdown timing, the number of delivered, delivery-failed, and not-attempted outcomes adds up exactly to the number of admitted messages, with no message counted twice. | firm (D6) |
| LIB-L5 | **Handler delays shutdown** (D6): given a handler that blocks for time `H` and a shutdown context that expires before then, close returns no earlier than the handler's return. This is documented as a caller responsibility. | firm (D6) |
| LIB-L6 | **Escalation** (D7): given an ongoing drain started by close with a long deadline and a receiver that never answers, a second, concurrent close whose context is already cancelled interrupts the drain. Both calls return the same "interrupted" result. | firm (D7) |
| LIB-L7 | **Order-independence** (D7): for two concurrent close calls with deadlines `d1 < d2`, the drain is interrupted at about `d1`, whichever call started first. | firm (D7) |
| LIB-L8 | **No handler after close** (D7): across repeated and concurrent close calls, no handler invocation starts or is still running after any close call has returned. _(Clarified 2026-11-27, T2 in §3.3: applies to `Close(ctx)` calls with a non-nil context. `Close(nil)` is an invalid call that returns an ordinary error immediately and does not join the shutdown, per LIB-X2 / AD4 P6.)_ | firm (D7) |
| LIB-L9 | **Repeated close** (D7): close called after shutdown has finished returns the same final result immediately and has no other effect. | firm (D7) |

### Library: concurrency

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| LIB-C1 | **Concurrent notify** (D12): many goroutines calling notify concurrently, run under Go's race detector, report no data races. Every call returns nil or an admission error. | firm (D12) |
| LIB-C2 | **Notify racing with close** (D12): with many goroutines calling notify while close runs, (number of nil returns) = (delivered + delivery failed + not attempted) exactly, and every non-nil return is an admission error. No admitted message is lost. | firm (D12) |
| LIB-C3 | **Duplicate payloads** (D12): submitting identical content twice, with one copy failing, produces exactly one handler call carrying that content. The library does not claim to identify which submission failed. | firm (D12) |

### Library: construction, silence, panics

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| LIB-H1 | **Handler required** (D13): constructing a client without a handler, or with a nil one, fails with an explicit configuration error. No client is returned. | firm (D13) |
| LIB-H2 | **Explicit no-op handler** (D13): constructing a client with an explicitly supplied no-op handler succeeds, and the client delivers normally. | firm (D13) |
| LIB-H3 | **No leaked resources on invalid construction** (D13, D14; covers **every** invalid configuration: missing/nil handler, negative timeout/concurrency/size, invalid media type, and any other invalid setting): after a failed construction, a **goroutine leak checker** (or another controlled method, not only a raw goroutine-count comparison, which can be flaky) finds no library goroutines still running, and no connections or other client resources are open. | firm (D13, D14) |
| LIB-H4 | **Notifier-owned code is silent** (D13, D29): across delivered, delivery-failed, not-attempted, and shutdown scenarios: (a) code owned by this module writes nothing to stdout or stderr and makes no logging calls. This is checked both by capturing stdout, stderr, the standard `log` output, and the default `slog` handler during the scenarios, and by a static check that library packages contain no logging or console-printing calls. (b) The global logging configuration (the standard logger's output, flags, and prefix, and the default `slog` logger) is identical before and after constructing, using, and closing a client. It does **not** claim that Go's standard library never emits diagnostics of its own. | firm (D13, D29) |
| LIB-X1 | **Handler panic is not swallowed** (D14): in a test that runs in a child process, a handler that panics makes the process terminate with Go's panic exit status and stack trace. The goroutine that called notify never observes the panic. | firm (D14) |
| LIB-X2 | **No operational panics** (D14): adversarial receiver behaviour (malformed status line, connection reset, oversized or endless response body, a slow trickle of bytes, redirect loops) and edge-case input (empty message, message of exactly the maximum size, `Close(nil)`) cause no library panic. Each becomes a delivery error, an admission error, or a success. `Close(nil)` returns a non-nil ordinary error and neither starts nor interrupts shutdown (AD4 P6). | firm (D14) |

### Executable: input and line contract

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| EXE-F1 | The executable sends notifications only through the library's public API.                                                                                                                                         | firm              |
| EXE-F2 | Messages are read from the process's standard input, both from a redirected file and from an interactive pipe.                                                                                                   | firm              |
| EXE-F3 | **Line splitting** (D21), checked as input → messages, in order:<br>• `` (empty stream) → none<br>• `\n` → `""`<br>• `hello\n` → `hello`<br>• `hello` (no LF) → `hello`<br>• `hello\n\n` → `hello`, `""`<br>• `a\n\nb\n` → `a`, `""`, `b`<br>• `hello\r\n` → `hello`<br>• `a\r\r\n` → `a\r` (only one CR removed)<br>• `abc\r` (EOF, no LF) → `abc\r`<br>• `a\rb\n` → `a\rb` (lone CR is content)<br>• `  \t \n` → `  \t ` (whitespace kept) | firm (D21) |
| EXE-L1 | **Size boundary** (D21): with maximum size `S`, a line of exactly `S` payload bytes is submitted. A line of `S+1` bytes is reported as too large and not submitted. A line of `S` payload bytes followed by `\r\n` is valid (CR is removed before measuring). | firm (D21) |
| EXE-L2 | **Reading continues after an overlong line** (D21): input `x…x` (far larger than `S`, even larger than available memory if streamed) then `\n`, then `next\n` → one too-large outcome, then `next` is submitted. Memory used by the reader stays bounded throughout, and the overlong line is never split into several messages. | firm (D21) |
| EXE-L3 | **Overlong final line** (D21): an overlong line ending at EOF with no LF is reported as too large, and natural completion follows (D17). | firm (D21) |
| EXE-L4 | **Invalid UTF-8** (D21): lines containing `\xff`, a truncated multi-byte sequence, or an overlong encoding are reported as **invalid encoding** with an escaped excerpt, are not submitted, are counted exactly in the summary, and lead to exit 1 (or 130 if SIGINT). Valid multi-byte UTF-8 lines are submitted byte-identical. | firm (D21) |
| EXE-L5 | **Single classification** (D21): an overlong line that also contains invalid UTF-8 is counted only as too large, never also as invalid encoding. | firm (D21) |

### Executable: timing and pending buffer

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| EXE-F4 | **Per-tick submission** (D15, D22): lines written to stdin between two ticks reach the library only at a tick boundary, and at that tick a notify call is attempted for every line in the tick's snapshot, one call per line. | firm (D15, D22) |
| EXE-T1 | **First tick** (D22, controllable clock): with interval `I` and lines available immediately, no notify call happens before `start + I`. At `start + I` the first tick submits them. Later ticks happen at `start + k·I`. | firm (D22) |
| EXE-T2 | **No overlap** (D22): with a tick whose processing is artificially slowed beyond several intervals, at no moment are two ticks processing at the same time. | firm (D22) |
| EXE-T3 | **Coalescing** (D22, controllable clock): if ticks at `start + 2I`, `+3I`, `+4I` all fall due while the tick at `start + I` is still processing, exactly **one** further tick runs right after it finishes. The next tick after that is at the next anchored boundary, `start + 5I`. There is no catch-up loop. | firm (D22) |
| EXE-T4 | **Snapshot boundary** (D22): lines that arrive while a tick is processing are not submitted in that tick. They are submitted in a later tick, after any lines the current tick retained because of queue-full. | firm (D22) |
| EXE-T5 | **No extra tick at the end** (D22): if EOF arrives when nothing is pending and no tick is processing, close starts without waiting for another tick. If lines are still pending at EOF, they are submitted at the next scheduled tick, never by an early tick triggered by EOF. | firm (D22) |
| EXE-B1 | **Continuous reading** (D15): stdin is read independently of ticks. With a long interval, lines written to a pipe are consumed (the writer is not blocked) until the pending bound is reached. | firm (D15) |
| EXE-B2 | **Bounded pending input** (D15; wording clarified during architecture, AD7, 2026-11-27): when stdin is an endless fast stream and the library refuses or can't keep up, the executable stops reading, and a writer feeding the pipe eventually blocks. **The total input buffering is bounded by P, plus the reader's bounded read-ahead and line-assembly buffers, plus the OS pipe buffer.** Pending input stays within a finite **byte** bound regardless of how the input's line lengths are distributed. _(Original wording "no more than the pending bound plus the OS pipe buffer" left out the reader's own buffers.)_ | firm (D15, AD7) |

### Executable: admission handling

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| EXE-A1 | **No loss, no duplicates under queue-full** (D16): given a library queue capacity much smaller than an input of `M` lines and a healthy receiver, every one of the `M` lines reaches the receiver exactly once, with nothing lost and nothing resubmitted by the executable after being admitted. | firm (D16) |
| EXE-A2 | **No busy retry** (D16): in any tick, at most one notify call returns queue-full, and it is the last notify call made in that tick. | firm (D16) |
| EXE-A3 | **Retained order** (D16): the lines retained after a queue-full refusal are submitted on later ticks starting with the refused line, in their original relative input order. This is executable buffering, not a library delivery-order guarantee (D8). | firm (D16) |
| EXE-A4 | **Too large is reported and skipped** (D16): given a line that exceeds the maximum message size, the executable writes an escaped, truncated excerpt and the reason to its error output, never resubmits the line, continues with the following lines in the same tick, and the run exits 1 (D20) unless a signal takes precedence. | firm (D16, D20) |

### Executable: EOF and natural completion

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| EXE-E1 | **Natural completion** (D17): `notify --url U < file` with a healthy receiver exits by itself, without any signal, after every line has been delivered, with exit status 0 (D20). | firm (D17, D20) |
| EXE-E2 | **EOF does not skip ticks or lose lines** (D17): with an input much larger than the library's queue capacity, every line is still delivered after EOF, each submitted on a tick boundary under D16. Close is called only after the pending buffer is empty. | firm (D17) |
| EXE-E3 | **EOF drain has no deadline** (D17): given a receiver that never answers, the program after EOF still waits for every admitted attempt to time out (D5) and be reported, rather than cutting the drain short, and then exits. It is assumed the handler returns promptly (D2). | firm (D17) |
| EXE-E4 | **Read error** (D17): when stdin returns a non-EOF read error, the executable reports it to its error output, counts it as a failure, and still submits and drains every line it had already buffered. _(Clarified 2026-11-27, T1 in §3.3: an incomplete partial line at the error is discarded, not counted as a message or outcome, and noted in the diagnostic; the read error is counted exactly once.)_ | firm (D17) |
| EXE-E5 | **Signal after EOF** (D17, D18): a shutdown signal sent while lines are still pending after EOF, or while the natural drain is running, switches to the D18 shutdown path, which can interrupt the drain (D7). | firm (D17, D18) |

### Executable: shutdown and signals

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| EXE-F6 | **First shutdown signal** (D18, D24, D28): after the first SIGINT or SIGTERM, **no further line is admitted to the pending buffer** and **no further notify call begins**. The complete lines already committed to the pending buffer at that moment are reported as a summary (count and reason, not payloads) and counted **exactly** as *not submitted*. The library's close begins with a context bounded by the grace period. Shutdown, reporting, and exit **never wait** for an outstanding stdin read. (This makes no promise that the OS performs no further physical read.) | firm (D18, D24, D28) |
| EXE-S1 | **Grace period** (D18): given a receiver that never answers and a grace period `G`, after one SIGINT the drain is interrupted at about `G`: in-flight messages are reported as delivery failed (category 2), queued ones as not attempted. The program then exits after close returns. | firm (D18) |
| EXE-S2 | **Second SIGINT** (D18): given a long grace period, a second SIGINT interrupts the drain at once, well before `G`. A third SIGINT causes no other behaviour. | firm (D18) |
| EXE-S3 | **Healthy receiver** (D18): given a healthy receiver and a grace period that is long enough, one SIGINT lets every admitted message be delivered before exit. Only the pending lines are reported as not submitted. | firm (D18) |
| EXE-S4 | **SIGINT during the EOF drain** (D18): a SIGINT during the natural drain after EOF bounds the remaining drain by the grace period, and a second SIGINT interrupts it at once. | firm (D18) |
| EXE-S5 | **Defensive client-closed** (D18): if notify ever returns client closed during shutdown, the line is counted as not submitted and never retried. | firm (D18) |
| EXE-S6 | **Idle pipe does not block shutdown** (D28; subprocess test, run once with SIGINT and once with SIGTERM): stdin is a pipe whose writer stays **open but idle**. The test writes `k` complete lines plus a **partial line without LF**, with an interval long enough that no tick happens, and waits until the lines have been read (how the test synchronises on that is a test-design choice). It then sends the signal, with a healthy receiver. The process exits without the writer ever writing more or closing the pipe. The summary's *not submitted* count is exactly `k`, the partial line is **not** counted, no notify call happens after the signal, and the exit status is 130 / 143. | firm (D28) |
| EXE-G1 | **SIGTERM is graceful** (D24): EXE-F6 and EXE-S1…S5 pass with SIGTERM in place of SIGINT: reading stops, pending lines are summarised as not submitted, the drain is bounded by the grace period, a summary is printed, and the exit status is 143. | firm (D24) |
| EXE-G2 | **Mixed escalation** (D24): with a long grace period and a receiver that never answers, each of the sequences SIGINT→SIGTERM, SIGTERM→SIGINT, SIGINT→SIGINT, and SIGTERM→SIGTERM interrupts the drain right after the second signal. A third signal of either kind changes nothing. | firm (D24) |
| EXE-G3 | **First signal decides the status** (D24): SIGINT→SIGTERM exits 130; SIGTERM→SIGINT exits 143. | firm (D24) |
| EXE-G4 | **SIGKILL limitation is documented** (D24): the documentation states that SIGKILL (and any other termination that can't be caught) bypasses graceful shutdown, outcome reporting, and the summary. No test asserts graceful behaviour under SIGKILL. | firm (D24) |
| EXE-G5 | **Other signals untouched, except SIGPIPE** (D24 as amended, AD10 DR7): the executable handles SIGINT and SIGTERM for shutdown, and registers SIGPIPE only so that broken-pipe writes return `EPIPE`. A SIGPIPE never starts shutdown and never changes the exit status. It installs **no** handlers for SIGHUP, SIGQUIT, or any other signal, so their default runtime behaviour is unchanged (e.g. SIGQUIT still produces Go's goroutine dump). | firm (D24, AD10) |

### Executable: reporting

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| EXE-R1 | **Handler unaffected by stderr** (D19): with stderr connected to a pipe that nobody reads, a receiver that fails every request, and an input of `M` lines, delivery attempts and shutdown proceed as they would with a fast stderr (bounded only by D5 timeouts). Handler invocations never wait on output. Scope: the executable's own error handler and diagnostic pipeline, not internal logs `net/http` may emit (D29). | firm (D19, D29) |
| EXE-R2 | **Exact accounting** (D19): in scenarios mixing 2xx, non-2xx, timeouts, too-large lines, a SIGINT with pending lines, and a stdin read error, the summary's counts exactly match the scenario. `delivered + delivery failed (cat 1 + cat 2) + not attempted` equals the number of admitted lines, and `not submitted` is reported separately from `not attempted`. | firm (D19) |
| EXE-R3 | **No double-counting of details** (D19): for every run, (details emitted) + (details suppressed) = (number of failure reports handed to the diagnostic path), and each detail is counted once. | firm (D19) |
| EXE-R4 | **Bounded and safe excerpts** (D19): given a payload longer than the excerpt limit and a payload containing binary or control bytes, the detail line contains a truncated excerpt with those bytes escaped, never the full payload or raw control characters. | firm (D19) |
| EXE-R5 | **Stdout unused during runs, summary always attempted** (D19, D23): stdout stays empty in every processing run (only explicit `--help` writes to stdout). The final summary appears on stderr even when every notification succeeded. | firm (D19, D23) |
| EXE-R6 | **Output failure does not change outcomes** (D19): with stderr closed or failing, delivery outcomes and counters are the same as with a working stderr, and the exit status is unaffected (D20). Scope: the executable's own diagnostic pipeline and summary, not internal logs `net/http` may emit (D29). | firm (D19, D20, D29) |

### Executable: exit status

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| EXE-X1 | **Exit 0** (D20): a healthy receiver, valid input, no signal → exit status 0. This includes an **empty input** (zero lines, D21), which is vacuously complete. | firm (D20, D21) |
| EXE-X2 | **Exit 1** (D20, D21): each of the following, on its own, with everything else successful and **no shutdown signal**, produces exit status 1: one non-2xx response; one timeout; one too-large line; one invalid-UTF-8 line; one stdin read error. (*Not submitted* and *not attempted* outcomes can only occur during a signal-initiated shutdown. The executable interrupts its close context only after SIGINT/SIGTERM, so they always produce 130/143, see EXE-X4.) | firm (D20, D21) |
| EXE-X3 | **Exit 2** (D20): a missing `--url`, a malformed URL, an unparsable or negative interval, an invalid grace period, and any library construction error each produce exit status 2, with no notify call made and no HTTP request sent. | firm (D20) |
| EXE-X4 | **Signal exit codes take precedence** (D20, D24): one SIGINT gives 130 and one SIGTERM gives 143, in each of: (a) everything admitted delivered during the drain; (b) delivery failures during the drain; (c) **not-attempted messages** after an interrupted drain (grace-period expiry); (d) after escalation by a second signal. The *not attempted* and *not submitted* outcomes still appear in the summary as failure outcomes (D19, D20). | firm (D20, D24) |
| EXE-X5 | **Diagnostics do not change the status** (D20): the same scenario run with stderr closed, or with details suppressed, produces the same exit status as with a working stderr. | firm (D20) |

### Executable: CLI

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| EXE-F5 | **Interval flag** (D23): `-i`/`--interval` accepts Go duration syntax. Omitted → `5s`. `1ns` and `500ms` are accepted. `0`, `-1s`, and `abc` → exit 2 with an error and usage on stderr, before stdin is read. | firm (D23) |
| EXE-C1 | **URL validation** (D23): each of these → exit 2 before stdin is read and with no HTTP traffic: missing `--url`; `not a url`; `/relative/path`; `ftp://host/x`; `http://` (no host); `mailto:a@b`. `http://localhost:8080/notify` and `https://example.com/x?y=1` are accepted. No connectivity check happens at startup: an unreachable but valid URL starts normally. | firm (D23) |
| EXE-C2 | **Redacting credentials** (D23): with `--url https://alice:s3cret@host/p` and a receiver that fails, neither `alice` nor `s3cret` appears anywhere in stderr (details, errors, summary) or stdout, in success, failure, timeout, usage-error, and shutdown scenarios. The receiver still gets a Basic `Authorization` header. The guarantee covers **all notifier-generated output** (library and executable). It does not extend to diagnostics that Go's standard library might emit independently (D29). | firm (D23, D29) |
| EXE-C3 | **Grace-period flag** (D23): `0` is accepted, and with it the first SIGINT interrupts the drain at once. A negative value → exit 2. | firm (D23) |
| EXE-C4 | **Tuning flags** (D23, D26): explicitly provided timeout, concurrency, queue capacity, and maximum-size values reach the library unchanged. Values the library rejects → exit 2 with no HTTP traffic. For **all four**, an omitted flag or an explicit `0` selects the library default. | firm (D23, D26) |
| EXE-C5 | **Positional arguments** (D23): `notify --url U messages.txt` → exit 2 with a usage error on stderr. It does not wait for stdin. | firm (D23) |
| EXE-C6 | **Help** (D23): `notify --help` prints usage to **stdout**, prints nothing to stderr, and exits 0. Any usage error prints an error and usage to **stderr**, nothing to stdout, and exits 2. | firm (D23) |

### Language and tooling

| ID | Acceptance criterion | Status |
| --- | --- | --- |
| LANG-1 | **Standard-library-only runtime** (D27): `go list -deps` for the library package and the executable's main package lists only standard-library packages (plus the module's own packages). | firm (D27) |
| LANG-2 | **Test-only dependencies stay test-only** (D27): any third-party module in `go.mod` is imported only from `_test.go` files, and each one has a recorded justification naming the acceptance criterion the standard library couldn't reasonably meet. | firm (D27) |
| LANG-3 | **Supported toolchains** (D27): the `go` directive is no lower than 1.26, and CI builds and tests on the latest 1.26 patch and the latest stable 1.27. | firm (D27) |

---

## 3. Questions

### 3.1 Resolved questions

Every question raised in this phase has been decided.

| Question | Topic | Decision |
| --- | --- | --- |
| Q-NB | Overload policy of a non-blocking notify | D1 |
| Q-FAIL | How delivery errors reach the caller | D2 |
| Q-RETRY, Q-DELIVERY | Retries and delivery guarantees | D3 |
| Q-FAIL-DEF | Definition of success and the failure categories | D4 |
| Q-TIMEOUT | Per-attempt time limit | D5 |
| Q-LIFECYCLE | Close/drain lifecycle and terminal outcomes | D6 |
| Q-CLOSE-MULTI, Q-AFTER-CLOSE | Shared, escalatable close | D7 |
| Q-ORDER | Ordering guarantees | D8 |
| Q-OVERLOAD | Concurrency limit vs. rate limit | D9 |
| Q-BODY | Payload type, snapshot, Content-Type | D10 |
| Q-MAXSIZE | Maximum message size | D11 |
| Q-API | Notify contract and correlation | D12 |
| Q-NOHANDLER | Mandatory error handler | D13 |
| Q-PANIC | Panic policy | D14 |
| Q-INTERVAL | Executable timing model | D15 |
| Q-EXE-ADMIT | Executable admission-error policy | D16 (+ D18 for client closed) |
| Q-EOF | EOF behaviour | D17 |
| Q-SHUTDOWN | Graceful shutdown on SIGINT | D18 |
| Q-EXE-REPORT | Executable reporting | D19 |
| Q-EXIT | Exit status | D20 (+ D24) |
| Q-LINE | Stdin line contract | D21 |
| Q-TICK | Tick schedule | D22 |
| Q-CLI | Command-line interface | D23 |
| Q-SIGTERM | SIGTERM handling | D24 |
| Q-NIL | Nil payload | D25 |
| Q-QCAP | Queue capacity | D26 |
| Q-LANG | Language, dependencies, Go version | D27 |

### 3.2 Reconciliation items from the final consistency review (all resolved)

| ID | Item | Resolution |
| --- | --- | --- |
| R1 | A blocked stdin read can't be cancelled portably, and may return data after a shutdown signal. | **D28**: an atomic stopping-input transition with an exact accounting boundary; shutdown never waits for a blocked read. EXE-F6 reworded, EXE-S6 added, AC12 rewritten. |
| R2 | Go's `net/http` may write to the global logger on its own, which conflicted with D13 / LIB-H4 as worded. | **D29**: the silence guarantee covers code owned by this module; the standard-library limitation is documented. LIB-H4, EXE-C2, EXE-R1, and EXE-R6 rescoped. |
| R3 | Go version facts in D27 were unverified. | **Verified** against official Go release information on 2026-11-27 (by the user): Go 1.27.4 is the latest stable release; Go 1.26.11 is the latest patch of the preceding supported 1.26 branch; each major release is supported until two newer major releases exist. Re-check when the `go` directive and CI matrix are selected. |

### 3.3 Clarifications from the technical specification (2026-11-27; approved in technical review)

These record how a gap in the decision texts was closed. They don't rewrite D17, D21, or D7, and they don't weaken any criterion. The source is `.scratch/notifier/spec.md` §9.

| ID | Gap | Clarification |
| --- | --- | --- |
| T1 (spec OQ-3) | D17 point 3 says input is "treated as ended" after a non-EOF read error, but D21 L2 only defines an unterminated final line at **EOF**. What happens to an incomplete line held by the reader when the read error occurs was unspecified. | The incomplete partial line (bytes after the last LF, including an overlong line still being discarded) is **discarded**. It is **not** a message and **not** any outcome (not too large, not invalid encoding, not not-submitted). The read error itself is counted **exactly once**. The diagnostic states that a partial line was discarded (an explicit `PartialLineDiscarded` flag on the input event and the report record). Every complete line before the error is handled normally (EXE-E4 unchanged). Rationale: consistent with D28's treatment of partial lines, and never submits possibly truncated data. |
| T2 (spec OQ-5) | LIB-L8 says no handler runs after "any close call has returned". `Close(nil)` (AD4 P6, LIB-X2) returns at once with an ordinary error and does not join the shutdown, so a literal reading would make LIB-L8 unsatisfiable. | LIB-L8 applies to valid `Close(ctx)` calls with a **non-nil** context. `Close(nil)` stays an immediate ordinary error with no lifecycle effect. |

### 3.4 Clarifications from the toolchain spikes (2026-11-28; ticket 02 findings F1 and F2, decided by the owner)

Neither item changes a decision text or an acceptance criterion. Both are recorded in `docs/architecture.md` (R-A10, R-A11), ADR-0005, ADR-0006 and the technical specification.

| ID | Finding | Resolution |
| --- | --- | --- |
| F2 | The D3 transport-retry clarification (2026-11-27) is false for HTTP/2. With a replayable body, Go resends a POST that the receiver has already read: after `REFUSED_STREAM`/`GOAWAY`, and on Go 1.26 also, without limit, after `PROTOCOL_ERROR`. | **D3 clarified (2026-11-28):** every request body is one-shot and non-replayable, empty messages included. Only safe pre-send connection retries remain. Not an exactly-once guarantee. LIB-NIL2 is unchanged: it already allows "an equivalent empty body", and an empty message may now go out with chunked framing on HTTP/1. |
| F1 | After an interrupted HTTP/2 attempt, `Transport.CloseIdleConnections` can leave one connection open until `IdleConnTimeout` (30 s), which would contradict LIB-T1 and AD5 H7 for HTTP/2. | **No requirement change.** A transport-owned connection registry closes every remaining connection before `Close` returns (AD5 H7 amended). LIB-T1 and AD5 H7 are kept exactly. There is no post-`Close` cleanup window. |
| OQ-7 | With one-shot bodies (F2), an HTTP/2 receiver whose concurrent-stream limit is below `C` can refuse some requests before processing them. Go no longer resends them. | **Decided (owner, 2026-11-28); see the D3 decision note.** Refusals may surface as category 2, with no automatic retry, and delivery is reported as unconfirmed. Generic category 2 is **not** claimed safe to resubmit, because it can also follow processing. Guidance, not a guarantee: configure `C` no higher than a known effective stream limit. No criterion changes. |
| OQ-8 | On HTTP/2, open sockets were observed above `C` (Go releases a retiring connection's per-host slot before its socket closes), so the architecture's "sockets ≤ C" did not hold. | **Decided (owner, 2026-11-28).** A context-aware slot semaphore of capacity exactly `C` inside the connection registry enforces open sockets + in-flight dials ≤ C by construction, so LIB-N4 is met by construction. Registry shutdown is closing-first. Transport trade-off: a retiring HTTP/2 connection keeps its slot until its socket closes (up to `IdleConnTimeout`, 30 s, on Go 1.26.11 after an idle `GOAWAY`). Requests needing a new connection meanwhile may fail at their own deadline as category 2, unsent. `IdleConnTimeout` and T are unchanged. No requirement change (architecture R-A13, spec §9). |

---

## 4. Agreed decisions

Decisions are recorded here only after explicit discussion and agreement.

### D1: Overload policy is a bounded buffer with immediate rejection (resolves Q-NB)

- **Decision:** the client holds only a bounded number of admitted-but-unsent messages. When it is at capacity, the notify call returns an explicit **admission error** immediately (for example, a "queue full" error).
- **Must:** the notify call never blocks waiting for capacity or network I/O.
- **Must:** the library never silently discards a message. Every submitted message is either rejected at admission (and the caller is told synchronously) or admitted (and its outcome is then the library's responsibility).
- **Two error stages, both handleable by the caller:**
  - **Admission error:** the message was not admitted. It is returned synchronously from the notify call.
  - **Delivery error:** the message was admitted, but its HTTP request ultimately failed. How this is reported was left open at the time (Q-FAIL). _[Subsequently resolved by D2.]_
- **Deliberately not decided:** queue capacity and worker count. These belong to architecture design. _[Selected in AD1, AD2, AD6: C = 16 workers, Q = 1 024.]_
- **Rejected alternatives:**
  - A (block when full): contradicts the explicit "non-blocking" (LIB-N1).
  - B (unbounded queue): turns spikes into unbounded memory growth.
  - D (silent drop): contradicts LIB-F6.
- **Consequence:** every caller, including our executable, must have a policy for admission errors (see Q-EXE-ADMIT). _[Subsequently resolved by D16 and D18.]_

### D2: Delivery errors are pushed to a caller-supplied handler (resolves Q-FAIL)

- **Decision:** delivery errors are pushed to handling code the caller supplies. There is one invocation per failed admitted message, made as soon as that message's failure is final, and each one identifies the message and the cause.
- **Separation of stages:** admission errors (for example, queue full) stay **synchronous**, returned from the notify call. Delivery errors are **asynchronous**, delivered only through the handler. The two paths never mix.
- **API contract for the handler:**
  1. It may be called **concurrently** by multiple sending workers.
  2. The caller's handler **must be concurrency-safe** and **should return promptly**.
  3. The **order** of handler invocations is **not guaranteed** (it need not match submission order).
  4. A **blocking handler occupies its worker**. This reduces throughput and can eventually fill the bounded queue, which then produces admission errors (D1). That is the caller's responsibility.
  5. The handler **must not synchronously close the same client**. Closing waits for the sending workers, so calling it from a handler running on one of those workers would deadlock. (This assumes the client has a close/drain operation; the lifecycle itself was still Q-LIFECYCLE at the time.) _[Subsequently resolved by D6 and D7.]_
- **Must not:** the library must not start a separate, unbounded goroutine per handler invocation. Handler execution is limited by the same concurrency that limits sending (see LIB-F6d).
- **Rejected alternatives:**
  - 2 (pull stream): a caller that stops reading brings back D1's block/buffer/drop dilemma on the error side.
  - 3 (per-message handle): a larger API, and ignored handles hide errors.
  - 4 (aggregate at close): no timely handling, and memory grows with uptime.
- **Note (architecture leak, acknowledged):** items 4 and 5 mention "workers" and "close". Those are the mechanism we expect, but worker count and lifecycle are still decided in later phases.

### D3: One application-level attempt per admitted message, with no automatic retries (resolves Q-RETRY and Q-DELIVERY)

- **Decision:** the library makes **one application-level attempt per admitted message**. It never retries on its own. If that attempt fails, the caller is told once through the delivery-error handler (D2).
- **Terminology:** we say "one application-level attempt per admitted message". We do **not** claim an unconditional exactly-once or at-most-once delivery guarantee. ("Application-level" means attempts the library itself decides to make. It says nothing about what the network or HTTP stack does underneath.)
- **Explicit distinctions:**
  1. Having no automatic retries does **not** guarantee that the receiver processed the message exactly once.
  2. If a request **times out** or the connection breaks after the request was sent, the **outcome may be unknown**. The receiver may have processed the request even though the client never got the response. A delivery error therefore means **"delivery not confirmed"**, not "definitely not delivered".
  3. The caller **may resubmit** a failed message by calling notify again, which goes through admission again. This **can produce duplicates**.
  4. The library is **in-memory only**. It makes **no durability promise** across process crashes or restarts: admitted but unsent messages are lost if the process dies.
- **Out of scope:** automatic retries, persistent storage, and exactly-once delivery.
- **Rationale:**
  - The PDF assigns failure handling to the **caller** (LIB-F6).
  - Built-in retries would add load to an already-failing receiver (LIB-N3), take up capacity (D1), delay final error reports (D2), and complicate shutdown.
  - Adding a retry policy later would not break the API. Removing one would.
- **Clarification (architecture, AD5, 2026-11-27): transport-level retries.**
  - The notifier never sends idempotency headers, so Go's transport never resends a POST after any of its bytes were written.
  - The transport may resend a POST on a new connection only when a *reused* connection failed **before any byte was written**. The receiver can't have seen that try.
  - "One application-level attempt" is unaffected.
  - _Superseded for HTTP/2 by the clarification of 2026-11-28 below. Kept as history._
- **Clarification (toolchain spikes, ticket 02 finding F2, 2026-11-28): request bodies are non-replayable.** This supersedes the transport-retry clarification above. The decision itself is unchanged.
  - **What the spike found.** Measured on Go 1.26.11 and 1.27.4, the 2026-11-27 clarification is **false for HTTP/2**. With a replayable request body (`GetBody` set, or `http.NoBody`), Go's HTTP/2 client re-sends a POST that the receiver has already read in full:
    - after `REFUSED_STREAM` or `GOAWAY`, on both versions;
    - on Go 1.26 also after `RST_STREAM(PROTOCOL_ERROR)`, with no limit (101 POSTs in 0 s of fake time against a peer that always resets).
  - **Three distinct things:**
    1. **One application-level attempt** (this decision): the library calls `Transport.RoundTrip` once for each admitted message it attempts, and never again for that message. Unchanged.
    2. **A replayable request body:** a body the transport can produce a second time. With one, the transport may send the request again *inside* that single `RoundTrip`. The library therefore builds **every** request with a **one-shot, non-replayable** body, empty messages included: a one-time reader, `GetBody == nil`, and never `http.NoBody`. Once any byte of the body has been read, the transport cannot send the request again.
    3. **Safe pre-send connection retries:** the only transport-internal retries that remain are the ones Go takes when it can establish that the request was **not processed** and its body was **not consumed**. That means the connection was found unusable before the request was committed to it (for example HTTP/2 `errClientConnUnusable`, or the no-cached-connection path), and Go's own body tracking shows no byte was read.
       - Every other transport failure ends the attempt as a **category-2** delivery error (D4).
       - That includes a reused HTTP/1 connection that failed before writing (the receiver never saw it, but the transport can't replay a one-shot body), and an HTTP/2 stream refused after its body was written.
  - **Not exactly-once.** These rules bound what the client sends: the receiver gets at most one request per admitted message from the library and its transport.
    - They don't guarantee exactly-once processing. Distinctions 1–3 above still hold.
    - A category-2 error can still mean "processed, response lost".
    - A resubmission by the caller can still produce duplicates.
  - **Known cost (measured 2026-11-28).** Against an HTTP/2 receiver that advertises a concurrent-stream limit below `C`:
    - Some attempts on newly opened connections fail as category 2, although the receiver never processed them.
    - Measured against Go's HTTP/2 server: up to 84 of 1 600 attempts (5.3 %) with `C = 16` and a limit of 1. None failed when the limit was at least `C`.
    - The safe retries in point 3 don't cover these cases, because the body had already been read.
- **Decision (owner, 2026-11-28; spec OQ-7): HTTP/2 stream-limit refusals are accepted as category 2.**
  - **What happens:** a receiver with a low effective concurrent-stream limit may refuse requests **before** processing them.
  - **Classification:** such refusals may surface as **category 2** (D4). The library cannot always reliably tell them apart from other transport errors, and the HTTP/2 error types differ between Go versions.
  - **No automatic retry.** D3 is unchanged: one application-level attempt, and no transport replay of a consumed body.
  - **Reported as unconfirmed:** the delivery error means "delivery not confirmed" (distinction 2 above).
  - **Category 2 is not "safe to resubmit".** A category-2 error may also occur **after** the receiver processed the POST, for example on a timeout or a reset after processing. Measured 2026-11-28: with a hanging receiver, most category-2 failures had been processed. A caller that resubmits accepts possible duplicates (distinction 3 above).
  - **Operational guidance, not a guarantee:** when the receiver's effective concurrent-stream limit is known, configure `C` no higher than that limit where practical.
  - All acceptance criteria and the one-application-level-attempt semantics are unchanged.
  - "One application-level attempt", LIB-F6e and LIB-NIL2 are unchanged. No acceptance criterion changes.
- **Rejected alternatives:**
  - B (built-in limited retries with backoff).
  - C (configurable retries, off by default): it would still need B's full design and testing now.

### D4: Success means an HTTP 2xx response; there are two delivery-error categories (resolves Q-FAIL-DEF)

- **Decision:** a delivery attempt succeeds **only** if an HTTP response with a **2xx** status is received. Every other outcome is a delivery error (D2).
- **Delivery-error categories.** The cause handed to the handler must let the caller tell these apart:
  1. **Non-2xx response:** an HTTP response arrived with a status outside 2xx. The caller receives the **status code** and can inspect it. **Redirects (3xx) are not followed.** They count as non-2xx responses. Following them could change the target URL and, for 301/302/303, turn the POST into a GET without a body (which would break LIB-F2, LIB-F4, and LIB-F5).
  2. **No valid response:** no valid HTTP response arrived. This covers transport failures (connection refused, DNS failure, connection reset, malformed response) and timeouts. The **outcome may be unknown**: the remote application may have processed the request even though the client never got a response (D3).
- **Wording rules:**
  - A non-2xx response does **not** prove that the receiving application processed, or even saw, the notification. A proxy, gateway, load balancer, or other intermediary may have produced it.
  - A 2xx response means **HTTP-level success** only. It is **not** a guarantee of exactly-once business processing.
  - We do not promise to tell "definitely never sent" apart from "outcome unknown" inside category 2.
- **Clarification (architecture, AD5, 2026-11-27): what counts as a valid HTTP response.**
  - A response counts as *received* only once its body has been read to EOF or to the application-level drain limit `L`.
  - A body-read failure before that point (reset, truncation, timeout, cancellation) is **category 2**, even if a status line had arrived (LIB-F6f, LIB-F6g(c), LIB-B4).
- **Out of scope:** retries (D3), caller-configurable success rules, and following redirects. Adding any of these later would not break the API.
- **Rejected alternatives:**
  - A (any HTTP response is success): hides 5xx failures.
  - B′ (follow 307/308 only): the target would no longer be exactly the configured URL, and it adds loop and cross-host edge cases.
  - C (configurable success rule): unrequested API surface.

### D5: Every delivery attempt has a time limit configured at construction (resolves Q-TIMEOUT)

1. Each HTTP delivery attempt has a **timeout**, configurable when the client is **constructed**.
2. The timeout covers the **complete HTTP attempt**: establishing the connection, sending the request, and handling the response.
3. The **default value** is chosen during architecture design and will be documented. _[Selected in AD6: 5 s.]_
4. **Configuration rule** for the duration setting:
   - **zero** selects the documented default;
   - **negative** values are rejected at construction;
   - **positive** values override the default.
   So "no timeout" cannot be expressed, and every attempt is bounded.
5. **Queue waiting time is not covered** by the timeout. **Admitted messages have no separate expiration deadline while waiting in the queue.**
6. **Out of scope for now:** per-message cancellation and message TTL.
7. A timeout is reported as a **category-2 delivery error** ("no valid response"). The **outcome may be unknown** (D3, D4).
- **Rationale:**
  - Without a limit, a receiver that accepts connections and goes silent holds sending capacity and file descriptors forever.
  - The queue then fills, and every notify call is refused (D1) with no delivery error to explain why.
  - Graceful shutdown could not complete either.
- **Rejected alternatives:**
  - A (no limit).
  - B (fixed, not configurable): no single value fits every receiver.
  - D (per-message deadline/cancellation): misleading with a non-blocking notify call, which only performs admission.

### D6: Client lifecycle is a drain bounded by a caller-supplied shutdown context (resolves Q-LIFECYCLE, except Q-CLOSE-MULTI)

**Invariant:** every admitted message has **exactly one terminal outcome**:

| Terminal outcome    | Meaning                                                                                                         | Reported through                                                         |
| ------------------- | --------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------ |
| **Delivered**       | A 2xx response was received (HTTP-level success, D4).                                                           | Not reported (success is silent, D2).                                    |
| **Delivery failed** | Category 1 (non-2xx response) or category 2 (no valid response; outcome may be unknown), D4.                    | The caller-supplied error handler (D2).                                  |
| **Not attempted**   | The shutdown deadline expired before an HTTP attempt for this message started. No request was ever sent.        | The same handler, using a **distinguishable error value**.               |

Together with admission errors (D1), every submitted message is accounted for exactly once.

1. **Admission after shutdown:** once shutdown starts, every new notify call immediately returns a **closed-client admission error**.
2. **Drain first:** close first attempts to drain every admitted message, meaning each one gets its delivery attempt.
3. **When the caller's shutdown context expires:**
   - **in-flight attempts** are cancelled and reported as **delivery failed, category 2**, because delivery may be unknown;
   - **messages still waiting in the queue** are reported as **not attempted**. Their HTTP attempt definitely never started.
4. **"Not attempted" is not a delivery error in the strict sense.** It is a separate terminal outcome. It is still reported through the agreed error handler (D2), but with an error value the caller can tell apart from delivery errors.
5. **Resubmission:** a not-attempted message is safe to resubmit to a **new** client or another system, because no request was sent. The closing client itself rejects new submissions (point 1).
6. **Close reports its result:** whether draining **completed** or was **interrupted** by the caller's context.
7. **Blocking handlers delay shutdown:** a blocking handler can delay close, **even past the shutdown deadline**. The caller's handler must return promptly (it extends D2 contract item 2).
8. **Non-blocking scope:** LIB-N1 applies to notify only. Close is allowed to wait, and waiting is its purpose.
9. **Repeated or concurrent close calls:** defined in D7.
- **Rejected alternatives:**
  - A (full drain with no time limit): shutdown would depend on the receiver's health.
  - C (immediate stop): needlessly discards queued work when the receiver is healthy.
  - D (no lifecycle): leaks background work and makes graceful shutdown impossible.

### D7: Close is one shared, escalatable shutdown (resolves Q-CLOSE-MULTI and Q-AFTER-CLOSE)

**Close is a global lifecycle operation, not just a request to wait.** Every caller that calls close takes part in the client's one shared shutdown, and accepts that **its context may interrupt that shutdown for everyone**.

1. **One shared operation:** every close caller joins the same shutdown. The first call starts it, and later calls join it.
2. **Any participant can interrupt:** if **any** participating caller's context is cancelled or its deadline expires, the shared drain is interrupted (D6 point 3).
3. **Escalation:** a later close call can escalate an ongoing graceful shutdown, for example a second SIGINT calling close with an already-cancelled context.
4. **One-way:** once shutdown is interrupted, it **cannot return to draining**.
5. **Every call waits for the whole thing:** each close call returns only after the entire shutdown has finished, including reporting every terminal outcome and running every handler invocation.
6. **Same result for all:** every caller gets the same final result (**completed** or **interrupted**). A close called after shutdown has already finished returns that result immediately.
7. **No handler after close:** no error handler invocation can happen after **any** close call has returned.
- **Context scope:** the close context bounds the **drain decision**, i.e. when the drain is interrupted. It does **not** bound when close returns. A blocking error handler can delay the final return **beyond the context's deadline** (D2 item 4, D6 point 7).
- **Consequence:** with deadlines `d1 < d2` from concurrent callers, the effective interruption happens at about `d1`, whichever call came first. The behaviour does not depend on call order.
- **Rejected alternatives:**
  - A / E (the first caller owns the shutdown): which context governs depends on a race between concurrent callers, and E ignores a joiner's own context.
  - E′ (a joiner's context bounds only its own wait): makes the "no handler after close" guarantee conditional.
  - C (later calls return immediately): callers can't tell when shutdown has finished.
  - D (close may be called only once): fragile under ordinary Go patterns such as `defer` plus an explicit close.
  - The `http.Server`-style split (the context bounds only the wait, and a separate method forces the stop): would reopen D6.

### D8: No ordering guarantee (resolves Q-ORDER)

1. The library does **not** guarantee **dispatch order** (the order in which attempts start).
2. The library does **not** guarantee **HTTP arrival order** at the receiver.
3. The library does **not** guarantee **completion order**.
4. **Error-handler invocation order** is also unspecified (consistent with D2 item 3).
5. Messages **may reach the receiver in a different order** from their submission order. This applies to the executable too: stdin lines may arrive out of order.
6. Any FIFO-like behaviour that happens to result from the internal implementation is an **implementation detail, not a public API contract**.
- **Trade-off:** callers that need strict ordering need a different coordination mechanism (for example, serialising their own submissions) or a receiver-side protocol (for example, sequence numbers in the content). **Strict ordering is not part of this assignment.**
- **Clarification on waiting time:** bounded queue capacity does **not** bound how long a message waits in the queue. A blocked attempt (up to the timeout, D5) or a blocking error handler (D2 item 4) can delay progress, so no maximum queue-wait time is promised (consistent with D5 point 5).
- **Rejected alternatives:**
  - B (FIFO dispatch order as a contract): invisible to callers, and it locks in one queue design.
  - C (strict arrival order): contradicts LIB-N5.
  - D (per-key ordering): the PDF has no notion of a key.

### D9: Receiver protection is a caller-configurable concurrency limit, with no rate limiter (resolves Q-OVERLOAD)

1. The library limits the **maximum number of simultaneous in-flight HTTP delivery attempts**.
2. This **concurrency limit** is configurable when the client is **constructed**.
3. **Configuration rule** (same as D5): **zero** selects a documented default, **negative** values are rejected, **positive** values override the default.
4. The **default value** is chosen during architecture design. _[Selected in AD6: 16; maximum 64.]_
5. **No requests-per-second rate limiter** is included.
6. **No automatic adaptive concurrency** in response to `429`, `503`, or `Retry-After`. Those responses are reported to the caller as **delivery failed, category 1** (D4).
7. Rate limiting and adaptive concurrency remain **possible future extensions** that would not break the API.
- **Two separate guarantees.** The number of in-flight requests is **not** the same as the number of file descriptors. An HTTP transport can keep idle keep-alive connections open, and protocols such as HTTP/2 can multiplex many requests over one connection. So the implementation must ensure, **separately**:
  - **bounded application-level request concurrency** (LIB-N3), and
  - **bounded HTTP connection usage through the transport** (LIB-N4).
  The concurrency setting and the transport limits should be designed to be **consistent**, but the two guarantees stay **conceptually distinct** and are tested separately.
- **No rate ceiling:** a concurrency limit does **not** cap requests per second. A fast receiver can still receive requests very quickly. Throughput is about the concurrency limit divided by the receiver's latency.
- **Rejected alternatives:**
  - B (rate only): does not bound in-flight work or connections when the receiver slows down, and there is no rate figure to base it on.
  - C (concurrency plus an optional rate limit): unrequested surface area and an extra source of delay.
  - D (adaptive): complex, hard to test, and close to the retry logic ruled out in D3.

### D10: Payload and Content-Type contract (resolves Q-BODY)

**Payload**
1. The library API accepts **`[]byte`**.
2. The HTTP request body contains the **raw message bytes, unchanged**. There is no envelope and no transformation.
3. Notify creates an **independent, immutable snapshot** at admission time.
4. After notify returns, **whether admission succeeded or failed**, the caller may safely reuse or modify the original slice (made explicit in D12). The caller must not modify the slice **concurrently while notify is running**.
5. **Empty messages are valid.**
6. The library does **not interpret or validate** the payload encoding.

**Content-Type**
1. Default: **`application/octet-stream`**, which matches opaque bytes.
2. **Configurable** at client construction.
3. An **empty** configuration selects the default.
4. **Syntactically invalid** media types are rejected at construction.
5. The **executable** configures **`text/plain; charset=utf-8`**, because its input contract is text-based. Whether it validates UTF-8 was left to Q-LINE. _[Subsequently resolved by D21 L5: it validates.]_
- **Rejected alternatives:**
  - JSON envelope: invents a receiver contract.
  - A default of `text/plain` without validation: claims something the library never checks.
  - Validating UTF-8 in the library: contradicts opaque bytes.
  - `string` payload: implies text. `[]byte` plus a snapshot gives the same safety.
  - "The caller must not modify the slice": fragile, and a caller mistake would become a data race.
- **Out of scope:** extra caller-configurable headers (could be added later without breaking anything).

### D11: Maximum message size (resolves Q-MAXSIZE)

1. A configurable **MaxMessageSize**.
2. **Zero** selects a **finite**, documented default.
3. **Negative** values are rejected at construction.
4. **Positive** values override the default.
5. **Oversized messages** (size > MaxMessageSize) are rejected **synchronously** with an explicit admission error and are **never admitted**. A message of exactly MaxMessageSize bytes is admitted. Empty messages are always within the limit.
6. The exact default is chosen during architecture design. _[Selected in AD6: 64 KiB; maximum 64 MiB.]_
- **Retained-payload memory estimate:** **(Q + C) × S**, where `Q` is the queue capacity, `C` the maximum in-flight concurrency (D9), and `S` the maximum message size. At most `Q + C` admitted messages are unfinished at any time (the single admission budget, D26 as clarified by AD2).
  - This bounds **retained payload bytes only**, **not total process memory**.
  - HTTP buffers, request metadata, and response handling need separate consideration (AC2).
- **Admission-error kinds** now known, which callers must be able to tell apart:
  - **queue full**: transient, and resubmitting may succeed;
  - **client closed**: never succeeds on this client;
  - **message too large**: permanent with this configuration.
- **Rejected alternatives:**
  - No library limit: memory is then bounded only by the caller's input.
  - "Zero means unlimited": a client with default settings would have no bound.

### D12: The notify contract: concurrency, one message per call, correlation by content (resolves Q-API)

**1. Concurrency safety**
- Notify is safe for **concurrent calls** from multiple goroutines.
- Notify and close are safe to call **concurrently**.
- A notify that races with shutdown resolves **atomically into exactly one** outcome:
  - **admitted**: returns nil, and the message is **guaranteed a terminal outcome** under D6;
  - **rejected**: returns a synchronous admission error, such as client closed.
- **No admitted message may be lost during shutdown.**
- The exact synchronisation mechanism and **linearisation point** (the single instant at which a call takes effect: admitted, or refused) are **architecture decisions**. _[Selected in AD2 §3, AD3 §3.]_

**2. One message per call**
- One notify call accepts **exactly one** message.
- **No batch API.**
- Callers loop over their messages and handle each admission result on its own.

**3. Correlation by content (option A)**
- The error handler receives the **library-owned payload snapshot** and the **cause**.
- Notify returns **nil on admission** or a **distinguishable admission error**.
- There is **no** library-generated message ID and **no** caller-supplied correlation tag.
- Exact correlation between separate submissions with **identical payloads** is explicitly **not guaranteed**.
- Callers that need per-event identity must encode it in the payload (where their protocol allows) or keep correlation **outside** this library.
- **Acknowledged:** this is hard to reverse. Adding an ID or a tag later would change notify's signature, which is a breaking change in Go.

**Clarifications**
- **Admission errors** are returned synchronously and **never invoke the error handler**.
- **Delivery failures** and **not-attempted** outcomes (from an interrupted shutdown) for admitted work are reported **through the handler**, with distinguishable causes.
- **Slice ownership:** after notify returns, **whether admission succeeded or failed**, the caller may modify or reuse its input slice. The caller must **not** mutate the slice **concurrently while notify is running**.
- **Rejected alternatives:**
  - B (library-generated ID) and C (caller-supplied tag): API surface no requirement needs. C also retains extra caller data outside the memory estimate.
  - Batch API: partial-admission semantics would complicate D1.

### D13: An error handler is mandatory (resolves Q-NOHANDLER)

- Supplying an error handler is **mandatory** when constructing a client.
- A **missing or nil** handler causes an **explicit construction/configuration error**.
- The library **never silently substitutes** a no-op handler.
- The library **never writes to stdout, stderr, or a global logger** to report delivery outcomes. _[Scope narrowed by D29 to code owned by this module. Go's standard library may log on its own.]_
- A caller who intentionally wants to discard outcome reports must **explicitly provide a no-op handler**. The documentation states that this **discards delivery-failure and not-attempted reports**.
- The **executable must provide a real handler**. What it does is decided in D19.
- **Admission errors** remain synchronous notify return values and are **never** sent to the handler (D12).
- **Rejected alternatives:**
  - B (default logging handler): output policy imposed on the caller, and a risk of flooding the logs during spikes.
  - C (default no-op): silent loss of outcome reports.
  - D (fallback logger): two overlapping reporting channels.

### D14: Panic policy (resolves Q-PANIC)

**1. Panics in the caller's handler**
- The library does **not recover** panics raised by the caller's error handler.
- The handler runs on a **library-owned worker goroutine**. A panic left unrecovered there **terminates the process**, as with any unrecovered panic in a Go goroutine.
- The panic does **not** propagate to the goroutine that called notify.
- This behaviour is **documented explicitly**.
- Callers that need panic isolation must recover **inside their own handler wrapper**, where they understand how to handle or repair their own state.
- The library must **not silently swallow** handler panics.

**2. Library panic policy**
- The library must **not intentionally panic** in response to caller-controlled input, invalid configuration, or the remote receiver's behaviour.
- **Invalid configuration** is returned as a **construction error**.
- **Admission failures** are returned **synchronously** (D1, D12).
- **HTTP, transport, timeout, and receiver-response failures** are reported through the **error handler** (D2, D4).
- Panics in the library itself are reserved for **genuine internal invariant violations or programming defects**, not expected operational failures.

**3. Clarification of the D6 invariant**
- The terminal-outcome accounting applies **while the process remains alive**.
- An unrecovered panic in caller-provided handler code is **outside** the library's delivery-recovery guarantees. The library promises no durability and no recovery from process termination (D3 point 4).
- **Rejected alternatives:**
  - B (recover silently): swallows bugs, with nowhere to report them.
  - C (recover and report through close): delayed visibility while the caller's state may be corrupt.
  - D (recover and mark the client broken): a new client state, and the not-attempted outcomes would have to be reported through the handler that just panicked.

### D15: Executable timing model is continuous reading with per-tick submission and bounded pending input (resolves Q-INTERVAL)

**Timing model**
- The executable reads stdin **continuously**, independently of the periodic submission ticks.
- At each tick, it **attempts to submit every complete line currently pending**, using **one notify call per line**.
- Lines are submitted as **individual messages**. There is no batch API (D12).
- This **intentionally creates bursts at tick boundaries** and exercises the library's bounded concurrent delivery.

**Bounded pending buffer**
- Pending input must have a **finite resource bound**.
- When the bound is reached, the executable **pauses reading stdin** until pending capacity becomes available.
- Blocking the **executable's own input reader** is acceptable. The library's non-blocking notify contract (LIB-N1, D1) is unchanged.
- **A limit on the number of lines alone does not bound memory**, because line lengths vary. The pending-buffer policy must also account for **payload bytes** or enforce a **finite maximum line size**. The exact mechanism and values are architecture decisions, coordinated with the library's maximum message size `S` (D11).
- This bounds **pending input retention only**, **not total process memory**.

**Clarifications**
- "Submit all pending lines" means **attempt** a notify call for each pending line. It does **not** mean every call is admitted. Handling admission errors was left to Q-EXE-ADMIT. _[Subsequently resolved by D16.]_
- **Not decided here** (separate questions at the time, all since resolved):
  - first-tick timing and slow-batch behaviour (Q-TICK → **D22**);
  - EOF behaviour (Q-EOF → **D17**);
  - admission-refusal behaviour (Q-EXE-ADMIT → **D16**).
- **Rejected alternatives:**
  - I1 (one line per tick): makes the library's spike handling irrelevant, and contradicts the plural "messages".
  - I3 (read only at ticks): "available" is ill-defined for blocking stdin, and implies unbounded reads from files.
  - I4 (the interval as a rate limit): no rate is given, and it conflicts with D9.

### D16: What the executable does with admission errors (resolves Q-EXE-ADMIT, except client closed)

**1. Queue full: retain, and retry at the next tick**
- When notify returns **queue full**, the executable **stops submitting for the current tick**.
- The refused message and **every not-yet-submitted message** stay in the pending buffer.
- On a later tick, submission resumes **starting from the refused message**.
- **Admitted** messages are removed from the pending buffer and are **never submitted again** by the executable.
- This is an **admission retry, not a delivery retry** under D3: a refused message was never admitted, and no HTTP attempt was started, so no duplicate is possible.
- **No busy-waiting, polling, or repeated notify calls** within the same tick after a queue-full refusal.
- This **preserves input** and **propagates backpressure upstream**: receiver slow → library queue full → executable's pending buffer fills → the executable stops reading stdin (D15) → the upstream writer blocks.

**2. Message too large: report and skip**
- When notify returns **message too large**, the executable reports the line and the reason through its **error output**.
- The line is **dropped**, because retrying can't make it admissible under the current configuration.
- Processing **continues** with the following lines in the current tick.
- It **counts as an executable failure** for the exit-status policy (D20: exit 1).
- Whether Q-LINE could make this impossible by limiting input line size was open at the time. _[Subsequently resolved by D21 L4: the executable checks lines against the same `S`, so the library's refusal is only a defensive check.]_

**3. Client closed:** deferred to **Q-SHUTDOWN**. It is not treated as ordinary overload. _[Subsequently resolved by D18 point 5: treated as not submitted, never retried.]_

**State clarifications**
- A queue-full refusal must **not** cause earlier, already-admitted lines to be requeued or submitted a second time.
- Retained lines keep their **relative input order**. This is how the executable buffers its input; it is **not** a new delivery-order guarantee from the library (D8).
- **Rejected alternatives:**
  - B (keep trying within the tick): busy-waiting that blurs the tick model.
  - C (report and skip on queue full): loses input in every burst.
  - D (try every line and re-queue the refused ones): wasted calls and more complicated state.

### D17: EOF means natural completion (resolves Q-EOF)

**1. EOF means natural completion**
- EOF means **no more input will arrive**. It is **not a shutdown request**.
- The executable **stops reading** stdin.
- It **continues the normal tick schedule** until the pending buffer is empty.
- **D16 still applies:**
  - admitted lines are removed from pending;
  - a queue-full refusal and the lines after it stay pending for later ticks;
  - oversized lines are reported and skipped.
- Once the pending buffer is empty, it calls **close** and **drains** every message already admitted to the library.
- Natural completion uses a drain **without a time deadline**.
- After the drain completes, the executable exits with the status defined in **D20**.

**2. Why the natural drain is expected to finish**
- The pending buffer (D15) and the library queue (D1) are **bounded**.
- Every HTTP attempt has a **finite timeout** (D5).
- The error handler is required to **return promptly** (D2).
- **Guarantee, stated with that assumption:** the natural drain finishes **provided the handler returns promptly**. Termination is **not** unconditional: a caller-provided handler that blocks indefinitely can stall the drain (D6 point 7, D7). The executable's own handler must therefore return promptly (D19).

**3. Read errors**
- A stdin read error **other than EOF** is **reported** as an executable failure.
- After reporting it, input is **treated as ended**, and the same natural-completion and drain path is followed. Already-buffered and already-admitted work is **not** abandoned.
- Handling of a partial final line and line-reader errors (e.g. line too long) was left to **Q-LINE**. _[Subsequently resolved by D21 L2 and L4.]_
- _Clarification T1 (technical specification, 2026-11-27, §3.3):_ an **incomplete** line held by the reader when a non-EOF read error occurs is discarded and not counted as any message or outcome. Only the read error is counted, exactly once, and its diagnostic notes the discarded partial line. D21 L2 (the final line at EOF) is unchanged.

**4. SIGINT remains distinct**
- A **SIGINT at any point**, including after EOF while lines are still pending or while close is draining, switches to the **Q-SHUTDOWN** path. _[Subsequently resolved by D18, extended to SIGTERM by D24, with input-stop accounting in D28.]_
- The close/context design must be able to **interrupt** a natural EOF drain consistently with D7 (AC6).
- The detailed SIGINT policy is **not** defined here (Q-SHUTDOWN). _[Subsequently resolved by D18.]_
- **Rejected alternatives:**
  - B (keep running until SIGINT): the PDF's example would never exit by itself, and every normal run would end through the interruption path.
  - C (flush immediately at EOF): breaks the tick model and still has to handle queue-full refusals.
  - D (exit immediately): loses input.

### D18: Graceful shutdown on SIGINT (resolves Q-SHUTDOWN and the client-closed case of D16)

**1. First SIGINT: stop accepting new work**
- **Stop reading** stdin. _[Refined by D28: no further line is admitted to the pending buffer or submitted; physical OS reads that are already blocked are not awaited.]_
- **Stop submitting** pending lines to the library. Pending lines are **not** admitted, even if capacity is available.
- Report the pending lines as **not submitted**, as a **summary** (number of pending lines and the reason) rather than printing every payload to the error output.
- They **count as executable failures**. The exact exit status was left to Q-EXIT. _[Subsequently resolved by D20 and D24: 130 / 143.]_
- Input **not yet read** from stdin is outside the executable's responsibility.

**2. Graceful drain with a configurable grace period**
- Start closing the library with a context **bounded by a configurable grace period**.
- The grace period has a **documented default**. Its value and flag name were left to Q-CLI / architecture. _[Subsequently resolved by D23 C4: zero is allowed, negative is rejected; name and default remain architecture choices.]_
- During the grace period, the library follows **D6/D7** and attempts to drain admitted messages.
- When the grace period **expires**, its context interrupts the shared drain.

**3. Second SIGINT: immediate escalation**
- A **second SIGINT** cancels the shutdown context **immediately**, without waiting for the rest of the grace period.
- The library follows **D6**:
  - in-flight requests are cancelled and reported as **delivery failed** (category 2, outcome possibly unknown);
  - queued messages are reported as **not attempted**.
- A **third or later SIGINT** introduces no further shutdown mode.

**4. Completion and timing caveat**
- The executable **exits after close returns**, with the exit status from Q-EXIT. _[Subsequently resolved by D20 and D24.]_
- **D7's caveat applies:** the grace period bounds the **drain decision and the HTTP work**, but close can return **later** if an error handler is still running. The handler's prompt-return requirement remains an **assumption**.
- There is **no** claim of an unconditional hard deadline for the process to exit.

**5. Other cases**
- **SIGINT after EOF:**
  - if lines are still pending, point 1 applies to them;
  - if the natural drain (D17) is already in progress, the grace period now bounds it, and a second SIGINT interrupts it at once.
  Under D7 this works because a further close call carrying the grace-period context joins the shared shutdown, and its deadline can interrupt the drain.
- A **defensive client-closed** error from notify during shutdown is treated as a **line not submitted**, never retried.
- **SIGTERM** stays separate (Q-SIGTERM). _[Subsequently resolved by D24: SIGTERM follows the same path.]_
- **Rejected alternatives:**
  - P2 (also submit pending lines on SIGINT): blurs EOF and SIGINT, and makes Ctrl-C slow to take effect.
  - T1 (no grace period, only a second SIGINT): shutdown is unbounded when a script or supervisor sends the signal.

### D19: The executable reports outcomes with a non-blocking handler, exact counters, and best-effort details (resolves Q-EXE-REPORT)

**1. Non-blocking error handler**
- The executable's error handler **never writes directly to stdout or stderr**.
- It updates **exact per-outcome counters**.
- It hands off a **bounded diagnostic detail** to a **bounded reporting queue** using a **non-blocking** operation.
- If the reporting queue is full, the detail is **suppressed** and the exact **`details_suppressed`** counter is incremented.
- It does **not** start a goroutine per failure (no unbounded goroutines).
- It **returns promptly** and does **not retain the full payload**.
- Diagnostic excerpts are **truncated to a fixed maximum length** and **safely escaped**. The full payload is **never printed** by default.

**2. Asynchronous diagnostic output**
- A **single, separate writer** handles diagnostic details and **serialises** writes to stderr.
- The reporting queue and each detail's size are **bounded**.
- A slow or blocked stderr writer must **not** block the delivery workers or the error handler.
- Any detail that cannot be emitted, because the queue is full **or** the output fails, is counted in the **suppressed-details** count, with **no double-counting**.
- The exact queue size, excerpt limit, and writer lifecycle are **architecture decisions**. _[Selected in AD6 §4, AD10.]_

**3. Final summary**
- At termination, the executable **always attempts** to print a summary to **stderr**, including when every notification succeeded.
- **Stdout is unused during normal execution.** The only exception is explicit help mode (D23 C8).
- The summary includes:
  - **delivered**;
  - **delivery failed, category 1** (HTTP status);
  - **delivery failed, category 2** (transport error, timeout, or no valid response);
  - **not attempted**;
  - **too large**;
  - **invalid encoding** (added by D21);
  - **not submitted**;
  - **stdin read errors**;
  - **diagnostic details suppressed**.
- **Delivered** is derived from the D6 accounting invariant: *admitted − delivery failed − not attempted*. This is exact once close has returned (D7).
- **Not attempted** (admitted by the library, never attempted) is kept distinct from **not submitted** (never admitted, because the executable stopped at SIGINT).

**4. Limits on output**
- The contract is to **attempt** the final summary. It does **not** guarantee physical output if stderr is unavailable, fails, or blocks indefinitely.
- Failures of diagnostic output **must not** change delivery outcomes or the counters.
- There is **no** claim of a hard process-exit guarantee independent of how stderr behaves.
- **Note:** points 1 and 2 name mechanisms (a bounded reporting queue, a single writer). They were deliberately pinned at the requirements stage as constraints. Sizes and lifecycle are still left to architecture. _[Selected in AD6 §4, AD10.]_
- **Rejected alternatives:**
  - R1 (write to stderr inside the handler): the handler could block, which breaks the prompt-return assumption, and floods output.
  - R2 (counts only): no actionable detail.

### D20: Exit-status contract (resolves Q-EXIT)

| Code    | Meaning |
| ------- | ------- |
| **0**   | **Complete success.** Every input message was delivered, with no other failure outcome. |
| **1**   | Processing completed with **one or more failure outcomes**: delivery failed (category 1 or 2), not attempted, too large (skipped), **invalid encoding** (skipped, D21), not submitted (at shutdown), or a stdin read error. |
| **2**   | **Invalid invocation or configuration** detected **before** input processing begins. Examples: missing or malformed required flags, invalid interval or grace-period values, an invalid URL, library construction errors. |
| **130** | Shutdown was **initiated by SIGINT** (the first shutdown signal received). This takes **precedence over 1**, even if every admitted message was delivered during shutdown. |
| **143** | Shutdown was **initiated by SIGTERM** (added by D24; 128 + 15). Same precedence over 1 as 130. |

**Rules**
- **Exactly one failure** is enough for exit code 1. Partial success is not process success.
- **Diagnostic-output failures**, including stderr write failures and suppressed details, do **not** change the exit status.
- Exit code 0 requires that **every** input message was delivered, there were **no** read errors, **no** skipped (too large or invalid encoding) or unsubmitted messages, and **no** shutdown signal (SIGINT or SIGTERM). An empty input (zero lines) is vacuously complete and gives 0.
- The exit status reflects the **first** shutdown signal received (D24): SIGINT then SIGTERM → 130; SIGTERM then SIGINT → 143. Exit codes 0, 1, and 2 apply only to runs **without** a shutdown signal.
- **Signal cutoff** (clarified during architecture, AD9 §2, 2026-11-27):
  - "Received" means **observed by the executable before its run-completion commit**: the deterministic point after the library's close has returned and every already-queued signal has been drained.
  - A signal arriving **after** that commit can't change the already fixed result, summary, or exit status. SIGINT/SIGTERM stay registered until the process exits, so it is ignored rather than causing default termination.
- **No re-raising of signals**, and **no** separate exit codes for individual failure classes.
- The process exits **after shutdown and reporting complete**, subject to the documented blocking caveats for the handler and the output writer (D7, D18, D19).
- **Rejected alternatives:**
  - X2 (0/1 only): a run stopped with Ctrl-C could exit 0.
  - X3 (re-raise SIGINT): more correct for calling shells, but platform-specific and harder to test.
  - X4 (per-class codes): brittle, with awkward precedence rules.

### D21: Stdin line contract (resolves Q-LINE)

This is the **executable's** input contract. It is separate from the library's opaque-bytes payload contract (D10, D11).

**L1: Line terminators**
- **LF (`\n`)** is the line terminator, and it is removed.
- If the byte **immediately before** the LF is **CR (`\r`)**, exactly **that one CR** is also removed (CRLF normalisation).
- A **lone CR** is **not** a terminator.
- **No other bytes are trimmed.**

**L2: Final line**
- A **non-empty final line without a trailing LF** is a message.
- EOF **immediately after** a line terminator does **not** create an extra empty message.
- A final line ending in a lone CR without an LF **keeps that CR** as content. CR removal applies only to CRLF pairs.

**L3: Empty and whitespace-only lines**
- **Empty lines** are valid messages and are submitted **unchanged**.
- **Whitespace-only lines** are also submitted unchanged.
- **No trimming and no silent filtering.**
- An **empty input stream** produces **zero** messages.
- A stream containing a **single LF** produces **one empty message**.
- **Two consecutive LFs** produce **one empty message** between them.

**L4: Maximum line size**
- The limit is the **same `S`** configured as the library's MaxMessageSize (D11).
- Size is measured in **bytes after** removing the LF and the optional CR of a CRLF pair.
- A payload of **exactly `S`** bytes is **valid**. **`S+1` or more** is **too large**.
- Overlong lines are detected **without accumulating the whole line** in memory.
- The rest of an overlong line is **discarded up to the next LF (or EOF)**. The line is **reported as too large**, and reading **continues** with the next line.
- An overlong line is **not** a fatal stdin read error, and it is **never split** into several messages.
- The executable-level check is the **normal path**. The library's message-too-large refusal remains a **defensive** check.
- The specific bounded reader is an **architecture decision** (see AC7). _[Selected in AD7.]_

**L5: UTF-8 validation**
- Each **non-oversized, normalised** line is **validated as UTF-8** before submission.
- **Invalid UTF-8** lines are **reported and skipped**. They are **not** transformed or replaced.
- They form a distinct **invalid encoding** outcome, with an **exact summary counter** (D19).
- Invalid encoding is a **failure** for exit-status purposes: exit 1, unless SIGINT gives 130 (D20).
- A line already classified as **too large** is **not** also classified as invalid encoding.
- Diagnostic excerpts for invalid input use a **safe, escaped byte representation** (D19).

**Consistency examples:**
- `hello\n` → one message, `hello`.
- `hello\n\n` → `hello`, then one empty message.
- `hello\r\n` → `hello`.
- `abc\r` at EOF → `abc\r`.
- The bytes of valid payloads are preserved exactly, apart from the line-ending normalisation above.
- **Rejected alternatives:**
  - L1(a) (keep the CR) and L1(c) (lone CR as a terminator).
  - L2(b) (drop the last line).
  - L3(b/c) (skip blank lines): an unrequested, silent filter.
  - L4(a) (fatal on an overlong line): ends all input.
  - L4(c) (split the line): invents messages.
  - L5(a) (send unchanged): the header would lie.
  - L5(c) (replace invalid bytes): a transformation.
  - L5(d) (Content-Type per line): complexity.

### D22: Tick schedule (resolves Q-TICK)

**1. First tick: a fixed schedule**
- The schedule's **start point** is the beginning of the executable's run phase: **after** configuration validation and successful client construction, **immediately before** stdin reading begins.
- The **first tick** fires **exactly one interval** after that start point.
- Later ticks follow the fixed schedule **start + k × interval**, for k ≥ 1.
- There is **no immediate tick** at startup.
- **EOF does not trigger an early or final tick.** Pending messages keep following the same schedule (D17).

**2. Tick processing never overlaps**
- Only **one** tick's submission processing runs at a time.
- **No** concurrent tick handlers or goroutines process separate ticks.
- If one or more scheduled ticks fall due while a tick is still running, they are **coalesced into at most one pending tick**.
- As soon as the current tick finishes, that one pending tick (if any) is processed.
- **Additional missed ticks are dropped.** There is no catch-up loop.
- The schedule stays **anchored to the original start time**.

**3. Batch snapshot boundary**
- At the **beginning** of each tick, the batch is defined as **the lines pending at that moment**.
- Lines arriving **while the tick is processing** are **not** added to the current batch. They stay pending for a later tick.
- The snapshot is processed **in input order**, applying **D16**.
- On **queue full**, the tick stops at the refused line. The refused line and the rest of the snapshot stay pending **ahead of** any newer lines.
- This gives each tick a **finite, deterministic batch**, and continuously arriving input cannot extend a tick indefinitely.

**4. Interaction with EOF and shutdown**
- After EOF, the **same schedule** continues while lines remain pending.
- Once the pending buffer is **empty** and **no tick is processing**, natural completion goes on to close (D17) **without waiting for an unnecessary extra tick**.
- On **SIGINT**, ticking stops (D18).
- **Testing:** use a **controllable clock** (AC8). The actual timer/clock implementation is an architecture decision. _[Selected in AD8.]_
- **Rejected alternatives:**
  - F2 (a tick at startup): racy, and usually sends nothing.
  - F3 (a schedule that starts at the first line): timing depends on the input.
  - O2 (skip missed ticks until the next boundary): extra delay.
  - O3 (catch up on every missed tick): pointless bursts.
  - O4 (overlapping ticks): breaks D16's state.

### D23: Command-line interface (resolves Q-CLI)

**C1: Required URL**
- `--url` is **required**.
- Only an **absolute** URL with scheme **`http` or `https`** and a **non-empty host** is accepted.
- Invalid syntax, relative URLs, unsupported schemes, or a missing host → **exit 2**.
- Syntactic validation happens **before** reading stdin or making any HTTP request.
- **No connectivity check** at startup. Whether the receiver is available is a runtime concern.

**C2: Credentials in the URL (userinfo)**
- Credentials in the URL are **allowed**, for example `https://user:password@example.com/path`.
- The Go HTTP client uses them to build a **Basic `Authorization`** header when none is already present.
- The username and password are **never exposed** in stderr diagnostics, error messages, summaries, or any other application-generated output.
- URL userinfo is **redacted** whenever the URL is displayed or included in an error (see AC9: the standard library's own redaction keeps the username).
- The documentation states that Basic Authentication credentials are **not encrypted by themselves** and should generally be used with **HTTPS**.
- HTTP URLs are **not rejected** just because they contain userinfo, but the **security risk is documented**.

**C3: Interval**
- **Go duration syntax** (`500ms`, `5s`, `1m`).
- **Default `5s`**, as suggested by the assignment.
- Must be **strictly positive**. Zero and negative values → **exit 2**.
- Very short positive durations are allowed. D22's tick coalescing defines what happens on overrun.

**C4: Grace period**
- The grace period (D18) is **configurable**.
- **Zero is valid** and means the **first SIGINT interrupts the drain immediately**.
- **Negative** values → **exit 2**.
- The flag name and the non-zero default are left to the architecture/CLI naming stage.

**C5: Library tuning settings**
- Optional CLI settings are exposed for **request timeout**, **maximum concurrency**, **queue capacity**, and **maximum message size**.
- Explicitly provided values are **passed through** to the library's configuration, so validation has **one source of truth**: the library.
- Invalid values → construction/configuration failure → **exit 2**, before any HTTP traffic.
- **Timeout, concurrency, and maximum size** keep the agreed **zero-means-library-default** rule (D5, D9, D11).
- **Queue capacity:** resolved by **D26**. An omitted flag or an explicit zero selects the library default, as for the other three settings.
- Names, units, and defaults for these flags are left to the CLI/architecture stage.

**C6: Content-Type**
- The executable always uses **`text/plain; charset=utf-8`**.
- It validates UTF-8 as specified in D21.
- There is **no** Content-Type flag.

**C7: Positional arguments**
- Unexpected positional arguments are **rejected** with a clear usage error and **exit 2**.
- They are **never** treated as input files. Stdin remains the only input source.

**C8: Help and usage output**
- **`--help`** prints usage/help to **stdout** and exits **0**.
- **Usage/configuration errors** print an error and the usage to **stderr** and exit **2**.
- **D19 refinement:** stdout stays unused during normal execution. Explicit help mode is the **only** exception. The final execution summary stays on stderr.
- **Note:** `kingpin` (suggested by the PDF's usage text) is not required. Which flag parser to use is an architecture decision. _[Selected in AD11 (`cli` package; standard library only per D27).]_
- **Rejected alternatives:**
  - C1(a) (accept any string and fail later).
  - C2(a) (reject credentials).
  - C3(a) (allow a zero interval).
  - C4(a) (require a positive grace period).
  - C5(a) (no tuning flags).
  - Ignoring positional arguments.
  - C8(a) (help on stderr).

### D24: SIGTERM is treated like SIGINT (resolves Q-SIGTERM)

**1. SIGTERM follows the same graceful shutdown path as SIGINT**
- The **first SIGINT or SIGTERM** starts the D18 graceful shutdown:
  - stop reading stdin and stop submitting (precise boundary: D28);
  - report pending lines as **not submitted**;
  - start close with the **grace-period** context;
  - drain admitted messages according to D6/D7.
- This applies whether the signal arrives during normal execution or during the **EOF natural drain** (D17).

**2. Any second shutdown signal escalates**
- A **second SIGINT or SIGTERM**, of **either type**, immediately cancels the shared shutdown context. That covers SIGINT→SIGTERM, SIGTERM→SIGINT, SIGINT→SIGINT, and SIGTERM→SIGTERM.
- After escalation, **D6/D7** apply:
  - in-flight requests are cancelled and reported as **delivery failed** (possibly unknown outcome);
  - queued messages are reported as **not attempted**.
- **Third and later** shutdown signals introduce **no** further mode.

**3. Exit-status precedence** (updates D20)
- **143** (128 + 15) for runs whose shutdown was **started by SIGTERM**.
- **130** (128 + 2) stays for runs whose shutdown was **started by SIGINT**.
- The status reflects the **first** shutdown signal: SIGINT first → 130, even if SIGTERM follows; SIGTERM first → 143, even if SIGINT follows.
- Both signal codes take **precedence over 1**.
- Codes **0, 1, and 2** apply to runs **without** a shutdown signal.

**4. Other signals**
- **SIGKILL** can't be caught and is **outside** the graceful-shutdown guarantees: no drain, no reports, no summary.
- **SIGHUP, SIGQUIT, and other signals** are **out of scope**, and their normal platform/runtime behaviour is preserved, **except SIGPIPE** (amended during architecture, 2026-11-27, AD10 DR7, R-A1):
  - The executable registers a **dedicated SIGPIPE notification at process start**, so writes to a broken stdout or stderr pipe return **`EPIPE`** instead of terminating the process (required by D19 and EXE-R6).
  - SIGPIPE is **not** a graceful-shutdown signal and does **not** affect the 130/143 exit-status logic.
  - Its sink is **separate** from the SIGINT/SIGTERM channel, and the registration stays **active until the process exits**.
  - Every signal other than SIGINT, SIGTERM, and SIGPIPE keeps its default behaviour.

**5. Documenting the grace period**
- The documentation states that the configured grace period should **fit within the external supervisor/container termination window, with a safety margin** (for example, Docker sends SIGKILL 10 s after SIGTERM by default).
- The concrete default is an architecture/CLI decision.
- **D7's caveat still applies:** a blocked caller-provided handler can delay close beyond the grace period.
- **Rejected alternatives:**
  - S1 (Go's default, so SIGTERM kills at once): loses all reporting under supervisors.
  - S3 (always exit 130): misreports SIGTERM.
  - S4 (SIGTERM interrupts immediately): throws away a drain the supervisor's window would usually allow.

### D25: A nil payload is an empty message (resolves Q-NIL)

- A **nil `[]byte`** is treated **exactly like** an empty, non-nil `[]byte{}`.
- It is a **valid zero-length message**, subject to the normal admission rules (queue capacity, client lifecycle).
- If admitted, it produces an HTTP POST with an **empty request body**.
- If delivery fails, the error handler receives the library-owned snapshot with **`len(payload) == 0`**.
- The library does **not** promise whether that snapshot is nil or non-nil. Callers must rely only on its **length and content**.
- **No new admission-error kind** is introduced.
- Nil input must **never cause a panic** (D14).
- A nil payload still **uses one place in the admission budget** (D26), even though it retains zero payload bytes.
- **Rejected alternatives:**
  - N2 (refuse nil as an invalid message): un-idiomatic, and adds a fourth admission-error kind.
  - N3 (panic): forbidden by D14.

### D26: Queue capacity is configurable; zero means default (resolves Q-QCAP)

**1. Configurability**
- Queue capacity **Q** is configurable when the library client is **constructed**.
- It has a **documented finite default**, chosen during architecture design. _[Selected in AD6: 1 024; maximum 1 048 576.]_
- **Positive** values override the default.
- **Zero**, including an omitted field in Go's zero-value configuration, selects the **documented default**.
- **Negative** values are **rejected** as construction errors.
- The optional CLI queue-capacity flag **passes its value through** to the library configuration. An **omitted flag** and an **explicit zero** both select the library default (D23 C5).

**2. Precise definition of Q** _(clarified during architecture design, 2026-11-27, AD2; the externally observable capacity guarantee is unchanged)_
- The admission bound is a **single budget of `Q + C` admitted-but-unfinished messages**. A message holds its place in the budget from admission until its terminal outcome is complete, including the return of its error handler when one is called.
- **`C`** is the worker execution slots: at most **C** attempts (or handler invocations) run at once (D9).
- **`Q`** is the **additional waiting capacity while all `C` workers are occupied**. When all `C` workers are occupied, at most **Q** further messages can be admitted and waiting.
- A message admitted while a worker is idle may **briefly wait** before that worker starts it, so the number of messages physically waiting can **momentarily exceed `Q`**. `Q` is **not** a strict instantaneous upper bound on queue length. Admission decisions depend only on the budget count, never on scheduler timing.
- Therefore at most **Q + C** admitted messages are unfinished at any time.
- Queue capacity is measured in **messages, not bytes**.
- _Original wording (superseded): "Q counts admitted messages waiting for their delivery attempt to start … At most Q messages are waiting and at most C attempts are in flight." Taken literally, that made admission depend on whether an idle worker had been scheduled yet, which contradicts the scheduler-independent exactness of LIB-Q2._

**3. Memory accounting**
- D11's retained-payload estimate stands: at most **(Q + C) × S** payload bytes.
- This is **retained payload memory only**, not total process memory.
- **Empty and nil** payloads still **use one place in the admission budget**, even though they retain zero payload bytes (D25).
- Error handlers run **within C** (D2, AC4), so handler goroutines add no further unbounded payload retention.

**4. Explicitly out of scope**
- A **zero-capacity / direct-handoff** mode is **not** supported by the current contract.
- It may be considered later as a **separate explicit option**, but **zero must keep meaning the documented default**.
- **Rejected alternatives:**
  - A fixed capacity: callers couldn't adapt it.
  - Z2 (zero means direct handoff): a dangerous zero value, inconsistent with the other settings.
  - Z3 (zero is invalid): a zero-value configuration couldn't be constructed.

### D27: Language, dependencies, and Go version (resolves Q-LANG)

**G1: Language**
- **Go** is the confirmed implementation language for both the reusable library and the executable.

**G2: Runtime dependencies**
- **Standard library only** for production/runtime code.
- **No third-party runtime dependencies** in either the library or the executable.
- Standard packages such as `net/http`, `context`, `os/signal`, `flag`, `unicode/utf8`, and `testing` are used where appropriate.
- There is **no requirement** to use `kingpin` or any other CLI framework.

**G3: Test dependencies**
- Prefer the **standard library**, especially **`testing/synctest`** and **`net/http/httptest`**.
- **Test-only third-party dependencies** are allowed **only** when a specific acceptance criterion can't reasonably be met with the standard library.
- Any such dependency needs a **documented justification**.
- Test-only dependencies must **never** become runtime dependencies of the library or the executable.

**G4: Minimum Go version**
- The module must target a **currently supported** Go release.
- As of 2026-11-27 (**verified** against official Go release information, R3; re-check whenever toolchains are upgraded):
  - **Go 1.27.4** is the latest stable release;
  - **Go 1.26.11** is the preceding supported release;
  - **Go 1.25 is no longer supported**, since a release is supported until two newer major releases exist.
- So **Go 1.26** is the **minimum** module version, for compatibility with the preceding supported release.
- `testing/synctest` is in the standard library since **Go 1.25**, so Go 1.26 meets the testing needs.
- **Recorded in architecture:** the `go 1.26` directive (AD11 PK1), and the CI matrix {Ubuntu, macOS} × {latest Go 1.26.x, latest Go 1.27.x} (AD12 §1). Re-check the release information whenever toolchains are upgraded.

**What `synctest` does and doesn't guarantee**
- **`synctest.Wait()`** waits until the other goroutines in the bubble are **durably blocked**. That does **not** mean they have exited.
- **`synctest.Test()`** waits for **all goroutines started inside its bubble to exit** before returning.
- Use it for **self-contained, deterministic** concurrency and goroutine-lifecycle tests. **Don't claim** it detects every leak involving **external I/O** or goroutines **outside** the bubble (see AC10).
- **Rejected alternatives:**
  - Third-party runtime dependencies (e.g. `kingpin`): every importer of the module would carry them.
  - Go 1.25 as the minimum: no longer supported.

### D28: Stopping input on a shutdown signal, with an exact accounting boundary (resolves R1)

1. The **first shutdown signal** (SIGINT or SIGTERM, D24) **atomically** moves the executable into its **stopping-input** state.
2. After that transition, **no further line may be admitted to the pending buffer**, and **no further notify call may begin**.
3. **Complete, normalised lines already committed** to the pending buffer at the transition are reported as **not submitted** and included in the **exact** counter (D19).
4. A **partial line** held in the reader's local state, and **any bytes or lines returned by an OS read that was already blocked** when shutdown began, are **ignored and not counted**.
5. The executable must **never wait for an outstanding blocked stdin read** before proceeding with library shutdown, reporting, or process exit.
6. The exact synchronisation/linearisation mechanism is an **architecture decision** (AC12). _[Selected in AD7 §4, AD9.]_
- **Why:** Go can't portably cancel a read already blocked in the OS (e.g. a terminal, or a pipe whose writer is idle), and such a read may return data after the signal. The promise therefore concerns **admission to the pending buffer and submission**, not physical reads.
- **Effect on earlier decisions:** refines D18 point 1 and D24 point 1. EXE-F6 is reworded, EXE-S6 added.

### D29: The silence guarantee covers code owned by this module (resolves R2)

- **Library code** must **never** write to stdout or stderr, or call a logger, to report outcomes.
- It must **not modify** the process-global logger or its output configuration.
- This guarantee applies to **code owned by this module**, not to internal logging that **Go's standard library** performs on its own.
- The documentation states that Go's **`net/http.Transport`** may emit **rare internal diagnostics** through the global logger, for example when unexpected bytes arrive on an idle HTTP connection.
- The library does **not** redirect or disable the caller's global logger to suppress such messages.
- **Related scope clarifications:**
  - **EXE-C2:** guarantees that all **notifier-generated** output redacts the URL username and password. It claims no control over bytes a standard-library diagnostic might emit independently.
  - **EXE-R1 / EXE-R6:** cover the executable's **own** bounded diagnostic pipeline and error handler, not every internal log `net/http` might emit.
  - **D19 unchanged:** the executable's error handler itself never writes to, or waits on, stderr.
- **Effect on earlier decisions:** narrows D13. LIB-H4 rescoped.

### Architecture constraints carried forward

Constraints the design must satisfy. They stay normative. The mechanism selected for each is mapped in `docs/architecture.md` §3 (AC1–AC12 table).

| ID  | Constraint | Origin |
| --- | ---------- | ------ |
| AC1 | Copy-on-admission must not create **unbounded temporary allocations** under concurrent notify calls. The admission mechanism must **reserve capacity safely before** allocating and retaining the payload copy, or use another demonstrably bounded approach. Selected mechanism: AD2 §3 (reserve under the admission mutex, copy outside it). | D10, D11 |
| AC2 | **Response handling must be bounded.** The library must not read or buffer an unbounded response body. Together with HTTP buffers and request metadata, this sits outside the (Q + C) × S payload estimate and needs its own limit. | D11 |
| AC3 | The concurrency limit (D9) and the transport's connection limits must be **designed consistently**, while LIB-N3 and LIB-N4 are verified **separately**. | D9 |
| AC4 | Handler execution must count against the sending concurrency `C` (no goroutine per callback), so that the (Q + C) × S estimate holds. | D2, D11 |
| AC5 | The constructor must **validate all configuration before** starting any goroutine or acquiring externally managed resources, so a failed construction has nothing to clean up. | D13, D14 |
| AC6 | The natural-completion drain (close with a context that never expires, D17) must remain **interruptible** by a later SIGINT. Under D7 this is a later close call with a cancelled context, or cancelling a context the executable owns. Selected mechanism: AD9 §3 (one loop-owned, cancellable close context). | D7, D17 |
| AC7 | The bounded line reader must apply CRLF normalisation **before** measuring against `S`. In the worst case it therefore needs to look at `S + 1` bytes (to see whether byte `S + 1` is the CR of a CRLF) before classifying a line, while never retaining the rest of an overlong line. | D21 |
| AC8 | Timer behaviour must be testable with a **controllable clock**, so that timing assertions (EXE-T1…T5) are not flaky. Selected mechanism: AD8 (explicit anchored scheduler; `testing/synctest`). | D22 |
| AC9 | **No credentials in output, whatever the source** (D23 C2). Go's standard `url.URL.Redacted()` and the `*url.Error` values returned by the HTTP client mask only the **password** and keep the **username** visible. Any URL or error text that reaches application output (including delivery-error causes passed to the handler and printed by the executable) must therefore be sanitised so that **neither** username **nor** password appears. Selected mechanism: AD5 H6 (no URL in any library error text) and AD10 DR1/DR8. | D23 |
| AC10 | **Deterministic tests need in-bubble I/O.** Goroutines blocked on real network I/O (e.g. a `net/http/httptest` server on a real socket) are not "durably blocked" for `synctest`, so fake time won't advance past them, and a leak involving them isn't detected. Timing-sensitive tests (EXE-T*, LIB-F6h, LIB-L*, EXE-S*) therefore need an in-memory way to reach the receiver (e.g. in-memory connections) or another controllable seam. Selected mechanism: AD5 H2 (unexported dial hook + in-memory connections; spike pending). | D22, D27 |
| AC11 | **The pending buffer must hold at least one maximum-size line** (derived from D15 + D21): if the executable's pending byte bound were below `S`, a valid line of `S` bytes could never be buffered, and input would stall for good. The pending bound must be ≥ `S` (plus any per-line overhead). | D15, D21 |
| AC12 | **Stdin accounting boundary and no waiting on reads** (D28). The first shutdown signal **atomically** moves the executable into its stopping-input state. After that moment no line may be committed to the pending buffer and no notify call may begin. Lines **committed before** the transition are counted exactly as *not submitted*. A **partial line** in reader-local state, and **any data** returned by an OS read that was already blocked, are **ignored and not counted**. Library shutdown, reporting, and exit **never wait** for an outstanding stdin read. Selected mechanism: AD7 §3–§4 and AD9 §5 (single-owner loop; commit = receive; reader never joined). | D18, D28 |

---

## 5. Requirements vs. engineering solutions

These are **solutions**, not requirements. The PDF requires none of them. The architecture has since **selected or rejected** each one (see the Note column and `docs/architecture.md`).

| Possible solution                                      | Requirement it would serve | Note |
| ------------------------------------------------------ | -------------------------- | ---- |
| Worker pool / semaphore limiting concurrent requests    | LIB-N3, LIB-N4, LIB-N5     | The PDF requires bounded *and* parallel sending, not a specific mechanism. |
| In-memory queue / buffered channel                      | LIB-N1, LIB-N2             | Policy decided (D1: bounded, reject when full); capacity configurable (D26); default value and mechanism are architecture decisions. |
| HTTP connection reuse (keep-alive) and connection limits | LIB-N4                     | It is a means of saving file descriptors, not a requirement in itself. |
| Retries with backoff                                    | LIB-F6?                    | Out of scope (D3). |
| Rate limiter (requests per second)                      | LIB-N3?                    | Out of scope (D9). |
| Batching several messages into one request              | LIB-N5?                    | Excluded: one message per request (D10, D12). |
| Circuit breaker                                         | LIB-N3?                    | Not requested. |
| Error callback / error channel / returned result handle | LIB-F6                     | Callback chosen (D2). |
| `kingpin` CLI library                                   | §1.4                       | Excluded: standard library only (D27). |

---

## 6. Technical concepts the design relies on

- **Non-blocking vs. asynchronous vs. backpressure.** A call can return early (asynchronous), refuse work (load shedding), or make the producer wait (backpressure). "Non-blocking" rules out only the last one. Notify sheds load (D1). The executable applies backpressure to its *own* reader (D15, D16).
- **Bounded vs. unbounded buffering.** Queues smooth out spikes, but an unbounded queue just turns a spike into memory growth. Count bounds and byte bounds are different (D11, D15, D26).
- **Little's law.** Throughput ≈ concurrency ÷ latency. That's why a concurrency limit slows down by itself when the receiver slows, and why it is not a rate limit (D9).
- **File descriptors, TCP connections, keep-alive, HTTP/2 multiplexing.** In-flight requests ≠ open connections. Idle pooled connections hold file descriptors, and HTTP/2 multiplexes requests over one connection (D9, AC3).
- **HTTP status classes and redirects.** 2xx/3xx/4xx/5xx. Redirect-following can turn a POST into a GET (301/302/303) (D4).
- **Delivery semantics.** At-most-once vs. at-least-once vs. exactly-once, idempotency, and "unknown outcome" after a timeout (D3, D4).
- **Timeouts and cancellation (`context`).** Per-attempt bounds vs. a shutdown deadline. A context bounds a *decision*, not when a blocking callback returns (D5, D7).
- **Linearisation point.** The single instant at which a concurrent operation takes effect; for notify, the moment it is admitted or refused (D12).
- **Go panics and `recover`.** An unrecovered panic in any goroutine terminates the process, and `recover` works only on the panicking goroutine (D14).
- **Signals.** SIGINT, SIGTERM, SIGKILL, exit statuses 128 + n, escalation on a second signal (D18, D24).
- **Line-oriented reading.** EOF, CRLF, over-long lines (`bufio.Scanner`'s `ErrTooLong` trap), and UTF-8 validity (D21).
- **Tickers.** A fixed schedule, coalescing of missed ticks, and snapshot batches (D22).
- **URL userinfo and Basic auth.** Credentials embedded in a URL, and the standard library's partial redaction (D23, AC9).
- **`testing/synctest`.** Fake time in a bubble. `Wait` means durably blocked, not exited. Real network I/O is outside its guarantees (D27, AC10).
