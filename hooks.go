package notifier

import "crypto/tls"

// hooks are the unexported test seams (spec §4.8). The zero value is
// production behaviour; New always passes hooks{}.
type hooks struct {
	dialContext     dialFunc
	tlsClientConfig *tls.Config   // cloned before use
	onOutcome       func(outcome) // once per terminal outcome, outside mu
}

// outcome is the kind of a terminal outcome.
type outcome int

const (
	outcomeDelivered outcome = iota
	outcomeCategory1
	outcomeCategory2
	outcomeNotAttempted
)
