# Notifier

A library and command-line program that deliver messages to a single HTTP endpoint as notifications, without blocking the code that hands them over.

## Language

### Parties

**Caller**:
The code that hands messages to the client, either our executable or any other program using the library.
_Avoid_: user, producer, client code

**Receiver**:
The HTTP service at the configured URL that notifications are sent to. The PDF calls it the "event-handling service".
_Avoid_: server, endpoint, target, backend

### Message lifecycle

**Message**:
A single piece of content the caller wants the receiver to be notified about. In the executable, one input line.
_Avoid_: event, payload, item

**Notification**:
The delivery of one message to the receiver as an HTTP POST.
_Avoid_: request, call, ping

**Admission**:
The moment the client either takes responsibility for a message or refuses it. After admission, the message's outcome is the client's responsibility.
_Avoid_: enqueue, accept, submit

**Admission error**:
An immediate refusal to admit a message, returned to the caller by the notify call. The caller still holds the message.
_Avoid_: rejection error, queue error, backpressure

**Admission budget**:
The maximum number of admitted but unfinished messages, Q + C. C is the delivery capacity (how many messages can be in delivery at once), and Q is the additional waiting capacity while all of that is occupied. A message holds its place in the budget from admission until its terminal outcome is complete, including the handler call for a reported outcome.
_Avoid_: queue size, buffer size, capacity (unqualified)

**Delivery attempt**:
The single notification the client sends for an admitted message. The client makes one attempt per admission and never retries on its own.
_Avoid_: try, send, retry

**Delivery error**:
The report that a delivery attempt for an admitted message was not confirmed as successful. The receiver may still have processed the message.
_Avoid_: send error, request error, HTTP error, "not delivered"

### Terminal outcomes

Every admitted message ends in exactly one of these.

**Delivered**:
The delivery attempt received a 2xx response. This is HTTP-level success only. It does not prove the receiver's business processing happened, or happened exactly once.
_Avoid_: processed, acknowledged, succeeded

**Delivery failed**:
The delivery attempt ended in a non-2xx response or in no valid response. It is reported as a delivery error.
_Avoid_: undelivered, lost

**Not attempted**:
The client shut down before the message's delivery attempt started, so no request was ever sent. It is not a delivery error, but it is reported through the same handler.
_Avoid_: dropped, discarded, cancelled, expired

### Lifecycle

**Shutdown**:
The single, one-way end of a client's life. New messages are refused, and admitted messages are drained until any participant interrupts. Every close call joins the same shutdown.
_Avoid_: stop, terminate, dispose

**Drain**:
The part of shutdown in which every admitted message still gets its delivery attempt.
_Avoid_: flush

**Grace period**:
The time the executable allows a signal-initiated shutdown to drain before it interrupts it.
_Avoid_: timeout, shutdown timeout

**Interrupted shutdown**:
A shutdown whose drain was cut short because a participant's context ended. Unfinished messages end as delivery failed (if in flight) or not attempted (if queued).
_Avoid_: aborted, forced, killed

### Executable

**Line**:
A sequence of stdin bytes ended by a line feed, or the final non-empty sequence before end of input when there is no line feed. The line feed, and one carriage return directly before it, are not part of the line. Each line is one message.
_Avoid_: record, row, entry

**Pending line**:
A complete, normalised line committed to the executable's pending buffer and not yet admitted by the client. Bytes of an unfinished line are not yet a pending line.
_Avoid_: buffered message, queued line

**Stopping input**:
The executable's state from the first shutdown signal onwards. No further line becomes pending and no further message is offered for admission, and the executable never waits for input still being read.
_Avoid_: stop reading, input closed

**Tick**:
One firing of the executable's fixed submission schedule, once per interval. At each tick the pending lines are submitted.
_Avoid_: flush, batch run

**Not submitted**:
The outcome of a pending line that was never offered for admission because the executable entered stopping input. Only lines already pending at that moment receive it. Partial lines and input arriving afterwards are ignored and not counted. Distinct from not attempted, which applies to admitted messages.
_Avoid_: dropped, not attempted

**Too large**:
The outcome of a line or message longer than the maximum message size. It is reported and skipped, never split.
_Avoid_: truncated, oversized error

**Invalid encoding**:
The outcome of a line that is not valid UTF-8. It is reported and skipped, never repaired.
_Avoid_: bad line, malformed message
