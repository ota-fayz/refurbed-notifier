package notifier_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// holdingReceiver holds every request open until the test releases it, one
// at a time (release) or all at once (releaseAll). status is the answer.
type holdingReceiver struct {
	*receiver
	gate chan struct{}
	once sync.Once
}

func newHoldingReceiver(status int) *holdingReceiver {
	h := &holdingReceiver{gate: make(chan struct{})}
	h.receiver = &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
		<-h.gate
		w.WriteHeader(status)
	}}
	return h
}

// release lets exactly one held request answer.
func (h *holdingReceiver) release() { h.gate <- struct{}{} }

// releaseAll lets every held and later request answer at once.
func (h *holdingReceiver) releaseAll() { h.once.Do(func() { close(h.gate) }) }

// newHeldEnv builds a client whose receiver holds requests. When the test
// ends, also after a Fatalf, the receiver is released and the client closed,
// so no held request or worker outlives the test (in a bubble that would be a
// deadlock panic instead of a clean failure). Close is joinable: a test that
// closes the client itself is unaffected.
func newHeldEnv(t *testing.T, cfg notifier.Config, status int) (*env, *holdingReceiver) {
	t.Helper()
	h := newHoldingReceiver(status)
	e := newEnv(t, cfg, h.receiver)
	t.Cleanup(func() {
		h.releaseAll()
		e.client.Close(context.Background())
	})
	return e, h
}

// fillInFlight admits C messages and waits until all C are held at the
// receiver, so every worker is busy.
func fillInFlight(t *testing.T, e *env, C int) {
	t.Helper()
	for i := range C {
		mustNotify(t, e.client, fmt.Appendf(nil, "inflight-%d", i))
	}
	synctest.Wait()
	if n := len(e.recv.Requests()); n != C {
		t.Fatalf("%d requests in flight at the receiver, want C = %d", n, C)
	}
}

// admitUntilFull calls Notify with msg until it is refused and returns how
// many were admitted (capped at limit to stay bounded if the budget leaks).
func admitUntilFull(t *testing.T, e *env, msg []byte, limit int) int {
	t.Helper()
	for i := range limit + 1 {
		err := e.client.Notify(msg)
		if errors.Is(err, notifier.ErrQueueFull) {
			return i
		}
		if err != nil {
			t.Fatalf("Notify = %v, want nil or ErrQueueFull", err)
		}
	}
	return limit + 1
}

// LIB-Q1: with all C workers busy, QueueCapacity 0 admits exactly the
// default 1 024 further messages, and an explicit Q exactly Q.
func TestQueueCapacity_DefaultAndExplicit(t *testing.T) {
	for _, tc := range []struct{ configured, want int }{{0, 1024}, {1, 1}, {7, 7}} {
		t.Run(fmt.Sprint(tc.configured), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const C = 2
				e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: tc.configured}, 200)
				fillInFlight(t, e, C)
				if got := admitUntilFull(t, e, []byte("q"), 2000); got != tc.want {
					t.Errorf("admitted %d waiting messages, want %d", got, tc.want)
				}
				h.releaseAll()
				e.closeClient(t)
			})
		})
	}
}

// LIB-Q2: exactly Q + C are admitted (C in flight, Q waiting) and the next
// is refused; each completed outcome (including its handler's return) frees
// exactly one place. Exactness does not depend on scheduling: synctest.Wait
// after each release.
func TestAdmissionBudget_Exact(t *testing.T) {
	t.Run("delivered", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const C, Q = 2, 3
			e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q}, 200)
			fillInFlight(t, e, C)
			if got := admitUntilFull(t, e, []byte("w"), 100); got != Q {
				t.Fatalf("admitted %d beyond the C in flight, want Q = %d", got, Q)
			}
			for round := range 4 {
				h.release() // one held request answers
				synctest.Wait()
				if got := admitUntilFull(t, e, []byte("w"), 100); got != 1 {
					t.Fatalf("round %d: one completion freed %d places, want exactly 1", round, got)
				}
			}
			h.releaseAll()
			e.closeClient(t)
		})
	})
	t.Run("handler return frees the place", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const C, Q = 1, 1
			bh := newBlockingHandler()
			e := newEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q, ErrorHandler: bh.handle}, always500())
			t.Cleanup(func() { // also after a Fatalf: no blocked handler or worker outlives the bubble
				bh.releaseAll()
				e.client.Close(context.Background())
			})
			mustNotify(t, e.client, []byte("a")) // fails; its handler blocks
			synctest.Wait()
			mustNotify(t, e.client, []byte("b")) // waits behind the blocked worker
			if err := e.client.Notify([]byte("c")); !errors.Is(err, notifier.ErrQueueFull) {
				t.Errorf("Notify with a handler still running = %v, want ErrQueueFull", err) // Errorf: the handlers must still be released
			}
			if got := e.client.Unfinished(); got != Q+C {
				t.Errorf("Unfinished() = %d, want %d", got, Q+C)
			}
			bh.releaseAll() // a's handler returns; then b fails and its handler returns too
			synctest.Wait()
			if got := admitUntilFull(t, e, []byte("d"), 100); got != Q+C {
				t.Errorf("after both handlers returned, %d places were free, want %d", got, Q+C)
			}
			e.closeClient(t)
		})
	})
}

// LIB-Q3: the budget counts messages, not bytes: Q empty messages and Q
// messages of the maximum size S fill the waiting places equally.
func TestAdmissionBudget_CountNotBytes(t *testing.T) {
	const C, Q, S = 1, 4, 1024
	for name, msg := range map[string][]byte{"empty": {}, "maximum size": []byte(strings.Repeat("s", S))} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q, MaxMessageSize: S}, 200)
				fillInFlight(t, e, C)
				if got := admitUntilFull(t, e, msg, 100); got != Q {
					t.Errorf("admitted %d %s messages, want Q = %d", got, name, Q)
				}
				h.releaseAll()
				e.closeClient(t)
			})
		})
	}
}

// LIB-NIL4: nil takes a place in the budget like any message.
func TestNil_UsesBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const C, Q = 2, 3
		e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q}, 200)
		fillInFlight(t, e, C)
		if got := admitUntilFull(t, e, nil, 100); got != Q {
			t.Errorf("admitted %d nil messages, want Q = %d", got, Q)
		}
		h.releaseAll()
		e.closeClient(t)
		if got := e.outcomes.Count(notifier.OutcomeDelivered); got != C+Q {
			t.Errorf("delivered = %d, want %d", got, C+Q)
		}
	})
}

// LIB-N1: with the admission budget full and a receiver that never answers, Notify
// returns at once: no fake time passes and nothing blocks. The real-time
// bound is checked separately, outside a bubble.
func TestNotify_NonBlockingWhenFull(t *testing.T) {
	t.Run("fake clock", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const C, Q = 2, 2
			e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q}, 200)
			fillInFlight(t, e, C)
			admitUntilFull(t, e, []byte("w"), 100)
			start := time.Now()
			for range 1000 {
				if err := e.client.Notify([]byte("x")); !errors.Is(err, notifier.ErrQueueFull) {
					t.Fatalf("Notify = %v, want ErrQueueFull", err)
				}
			}
			if elapsed := time.Since(start); elapsed != 0 {
				t.Errorf("1000 refused Notify calls took %v of fake time, want none", elapsed)
			}
			h.releaseAll()
			e.closeClient(t)
		})
	})
	t.Run("real time", func(t *testing.T) {
		if testing.Short() {
			t.Skip("real-time bound")
		}
		const C, Q, calls = 2, 2, 10_000
		e, _ := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q}, 200)
		for i := range C + Q {
			mustNotify(t, e.client, fmt.Appendf(nil, "fill-%d", i))
		}
		start := time.Now()
		slowest := time.Duration(0)
		for range calls {
			t0 := time.Now()
			if err := e.client.Notify([]byte("x")); !errors.Is(err, notifier.ErrQueueFull) {
				t.Fatalf("Notify = %v, want ErrQueueFull", err)
			}
			slowest = max(slowest, time.Since(t0))
		}
		total := time.Since(start)
		// Generous bounds: they only have to be independent of the receiver,
		// which never answers here.
		if total > 2*time.Second || slowest > 100*time.Millisecond {
			t.Errorf("%d refused calls took %v (slowest %v), want well under 2 s and 100 ms each", calls, total, slowest)
		}
		t.Logf("%d refused Notify calls: total %v, slowest %v", calls, total, slowest)
	})
}

// LIB-N2: a burst far larger than the budget neither crashes nor deadlocks,
// never holds more than Q + C admitted messages, and accounts for every
// message: each is refused or reaches exactly one outcome.
//
// "held" is the deterministic proof of the Q + C bound under concurrent
// admissions. The receiver holds every request, so no message can complete
// during a round: Unfinished() can only rise, and its value after the round is
// the round's high-water mark. Many goroutines, released together by a
// barrier, race for the free places; exactly that many calls must succeed and
// Unfinished() must end at exactly Q + C. An overshoot could not be undone
// without a completion, so it would show in both. Between rounds the test
// releases an exact number of held requests and waits for their outcomes, so
// each round starts from a known count.
//
// "completing" adds completions during the burst (N = 100·(Q+C), a receiver
// that answers after 10 ms). It proves the accounting. Its Unfinished()
// samples are only a lower bound on the true peak, because a completion can
// land between an admission and the next sample; the bound itself is proved
// by "held".
func TestBurst_BoundedAndAccounted(t *testing.T) {
	t.Run("held", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const C, Q, senders, callsEach = 4, 16, 32, 50
			e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q}, 200)
			completed := 0
			for round, release := range []int{0, 1, 3, C, 2} { // held requests released before each round
				for range release {
					h.release()
				}
				synctest.Wait() // the released messages have their outcomes; every place they held is free
				completed += release
				if got := e.outcomes.Total(); got != completed {
					t.Fatalf("round %d: %d outcomes, want %d", round, got, completed)
				}
				free := Q + C - e.client.Unfinished()
				wantFree := Q + C
				if round > 0 {
					wantFree = release
				}
				if free != wantFree {
					t.Fatalf("round %d: %d free places before the round, want %d", round, free, wantFree)
				}

				start := make(chan struct{})
				var mu sync.Mutex
				admitted, refused, maxSeen := 0, 0, 0
				var wg sync.WaitGroup
				for s := range senders {
					wg.Go(func() {
						<-start
						for i := range callsEach {
							err := e.client.Notify(fmt.Appendf(nil, "r%d-s%d-%d", round, s, i))
							u := e.client.Unfinished()
							mu.Lock()
							maxSeen = max(maxSeen, u)
							switch {
							case err == nil:
								admitted++
							case errors.Is(err, notifier.ErrQueueFull):
								refused++
							default:
								t.Errorf("Notify = %v, want nil or ErrQueueFull", err)
							}
							mu.Unlock()
						}
					})
				}
				close(start)
				wg.Wait()
				synctest.Wait()
				if admitted != free || refused != senders*callsEach-free {
					t.Errorf("round %d: %d admitted, %d refused; want exactly %d admitted (the free places) and %d refused",
						round, admitted, refused, free, senders*callsEach-free)
				}
				if u := e.client.Unfinished(); u != Q+C || maxSeen > Q+C {
					t.Errorf("round %d: Unfinished() = %d after the round, highest seen %d; want exactly Q + C = %d and never more",
						round, u, maxSeen, Q+C)
				}
				if got := e.outcomes.Total(); got != completed {
					t.Errorf("round %d: %d outcomes during a held round, want none new (%d)", round, got, completed)
				}
			}
			h.releaseAll()
			e.closeClient(t)
			if got, want := e.outcomes.Total(), Q+C+completed; got != want {
				t.Errorf("%d outcomes in total, want %d (every admitted message exactly once)", got, want)
			}
		})
	})
	t.Run("completing", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const C, Q, senders = 4, 16, 8
			const N = 100 * (Q + C)
			e := newEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q}, slowReceiver(10*time.Millisecond))
			var mu sync.Mutex
			refused, maxSampled := 0, 0
			var wg sync.WaitGroup
			for s := range senders {
				wg.Go(func() {
					for i := range N / senders {
						err := e.client.Notify(fmt.Appendf(nil, "s%d-%d", s, i))
						u := e.client.Unfinished()
						mu.Lock()
						maxSampled = max(maxSampled, u) // a lower bound on the true peak; see the doc comment
						if err != nil {
							if !errors.Is(err, notifier.ErrQueueFull) {
								t.Errorf("Notify = %v, want nil or ErrQueueFull", err)
							}
							refused++
						}
						mu.Unlock()
						if i%50 == 0 {
							time.Sleep(time.Millisecond) // let some messages complete mid-burst
						}
					}
				})
			}
			wg.Wait()
			e.closeClient(t)
			if maxSampled > Q+C {
				t.Errorf("sampled Unfinished() = %d, want ≤ Q + C = %d", maxSampled, Q+C)
			}
			if got := refused + e.outcomes.Total(); got != N {
				t.Errorf("refused %d + outcomes %d = %d, want N = %d", refused, e.outcomes.Total(), got, N)
			}
			if e.outcomes.Total() == 0 || refused == 0 {
				t.Errorf("burst admitted %d and refused %d; want both non-zero (the burst must overflow the budget)", e.outcomes.Total(), refused)
			}
		})
	})
}

// clientState is a state a test client is brought into before Notify.
type clientState string

const (
	stateOpenFree clientState = "open with free places"
	stateOpenFull clientState = "open with the budget full"
	stateDraining clientState = "draining"
	stateFinished clientState = "finished"
)

var allClientStates = []clientState{stateOpenFree, stateOpenFull, stateDraining, stateFinished}

// inState builds a client with C = 1, Q = 1 and maximum size S and brings it
// into state st. Draining is also full (one message held in flight, one
// waiting), so a Notify that checked the budget before the state would
// return queue full instead of closed. The returned cleanup releases the
// receiver and finishes any Close in progress; call it before the test ends.
func inState(t *testing.T, st clientState, S int) (e *env, cleanup func()) {
	t.Helper()
	e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: 1, QueueCapacity: 1, MaxMessageSize: S}, 200)
	var closed chan error // non-nil while a Close started here is in progress
	switch st {
	case stateOpenFull, stateDraining:
		fillInFlight(t, e, 1)
		mustNotify(t, e.client, []byte("waiting"))
		if st == stateDraining {
			closed = make(chan error, 1)
			go func() { closed <- e.client.Close(t.Context()) }()
			synctest.Wait()
		}
	case stateFinished:
		e.closeClient(t)
	}
	return e, func() {
		h.releaseAll()
		if closed != nil {
			if err := <-closed; err != nil {
				t.Errorf("Close = %v, want nil", err)
			}
		}
		e.closeClient(t)
	}
}

// admissionResult is the expected Notify result per state for a message
// within the size limit (AD4 P8 steps 2–4).
var admissionResult = map[clientState]error{
	stateOpenFree: nil,
	stateOpenFull: notifier.ErrQueueFull,
	stateDraining: notifier.ErrClosed, // and full: state is checked before budget
	stateFinished: notifier.ErrClosed,
}

// LIB-F3a (AD4 P8): Notify checks size, then state, then budget, for every
// combination of message and client state.
func TestNotify_AdmissionPrecedence(t *testing.T) {
	const S = 16
	for _, st := range allClientStates {
		for _, oversized := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/oversized=%v", st, oversized), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					e, cleanup := inState(t, st, S)
					defer cleanup()
					msg := []byte(strings.Repeat("v", S))
					if oversized {
						msg = append(msg, 'x')
					}
					want := admissionResult[st]
					if oversized {
						want = notifier.ErrMessageTooLarge // step 1, whatever the state
					}
					// Exact identity: Notify returns the sentinels themselves.
					if err := e.client.Notify(msg); err != want {
						t.Errorf("Notify = %v, want %v", err, want)
					}
				})
			})
		}
	}
}

// LIB-F3: Notify takes one []byte and returns nil or exactly one of the three
// admission sentinels, which are distinct; an admission error never calls
// the handler and never produces an outcome.
func TestNotify_ReturnShape(t *testing.T) {
	var _ func([]byte) error = (*notifier.Client)(nil).Notify // the shape, checked at compile time
	sentinels := []error{notifier.ErrQueueFull, notifier.ErrClosed, notifier.ErrMessageTooLarge}
	for i, a := range sentinels {
		for j, b := range sentinels {
			if i != j && errors.Is(a, b) {
				t.Errorf("%v matches %v; the admission errors must be distinguishable", a, b)
			}
		}
	}
	synctest.Test(t, func(t *testing.T) {
		const S = 8
		e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: 1, QueueCapacity: 1, MaxMessageSize: S}, 200)
		got := map[error]int{}
		got[e.client.Notify([]byte("ok"))]++                     // nil
		got[e.client.Notify([]byte("ok"))]++                     // nil (waiting)
		got[e.client.Notify([]byte("full"))]++                   // queue full
		got[e.client.Notify([]byte(strings.Repeat("x", S+1)))]++ // too large
		h.releaseAll()
		e.closeClient(t)
		got[e.client.Notify([]byte("late"))]++ // closed
		wantGot := map[error]int{nil: 2, notifier.ErrQueueFull: 1, notifier.ErrMessageTooLarge: 1, notifier.ErrClosed: 1}
		for k, n := range wantGot {
			if got[k] != n {
				t.Errorf("results %v, want %v", got, wantGot)
				break
			}
		}
		if n := e.outcomes.Total(); n != 2 || len(e.failed.All()) != 0 {
			t.Errorf("%d outcomes, %d handler calls; want 2 outcomes (the admitted messages) and no handler call", n, len(e.failed.All()))
		}
	})
}

// LIB-F6a: with the budget full Notify refuses at once, and the caller keeps
// the message: the caller changes its buffer afterwards, and the receiver
// sees neither the refused content nor the changed one.
func TestNotify_QueueFullImmediate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const C, Q = 1, 1
		e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q}, 200)
		fillInFlight(t, e, C)
		mustNotify(t, e.client, []byte("waiting"))
		buf := []byte("refused")
		start := time.Now()
		if err := e.client.Notify(buf); !errors.Is(err, notifier.ErrQueueFull) {
			t.Fatalf("Notify with the budget full = %v, want ErrQueueFull", err)
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("refusal took %v of fake time, want none", elapsed)
		}
		copy(buf, "MUTATED") // the caller still owns its buffer
		h.releaseAll()
		e.closeClient(t)
		for _, r := range e.recv.Requests() {
			if s := string(r.Body); s == "refused" || s == "MUTATED" {
				t.Errorf("receiver saw %q; a refused message must never be sent", s)
			}
		}
		if n := len(e.recv.Requests()); n != C+Q {
			t.Errorf("receiver saw %d requests, want %d", n, C+Q)
		}
	})
}

// LIB-P3: exactly S bytes is admitted and delivered; S + 1 is refused at
// once and never sent. The default S is 65 536.
func TestMaxMessageSize(t *testing.T) {
	for _, tc := range []struct{ configured, S int }{{1000, 1000}, {0, 65536}} {
		t.Run(fmt.Sprintf("configured=%d", tc.configured), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, notifier.Config{MaxMessageSize: tc.configured}, &receiver{})
				mustNotify(t, e.client, []byte(strings.Repeat("a", tc.S)))
				if err := e.client.Notify([]byte(strings.Repeat("b", tc.S+1))); !errors.Is(err, notifier.ErrMessageTooLarge) {
					t.Errorf("Notify(S + 1) = %v, want ErrMessageTooLarge", err)
				}
				e.closeClient(t)
				reqs := e.recv.Requests()
				if len(reqs) != 1 || len(reqs[0].Body) != tc.S {
					t.Errorf("receiver saw %d requests, want one of exactly %d bytes", len(reqs), tc.S)
				}
			})
		})
	}
}

// LIB-NIL1: nil and []byte{} give identical results on a free queue, a full
// queue and a closed client, and neither panics.
func TestNil_AdmissionParity(t *testing.T) {
	for _, st := range allClientStates {
		t.Run(string(st), func(t *testing.T) {
			results := map[string]error{}
			for name, msg := range map[string][]byte{"nil": nil, "empty": {}} {
				synctest.Test(t, func(t *testing.T) {
					e, cleanup := inState(t, st, 16)
					defer cleanup()
					results[name] = e.client.Notify(msg)
				})
			}
			if want := admissionResult[st]; results["nil"] != want || results["empty"] != want {
				t.Errorf("Notify(nil) = %v, Notify([]byte{}) = %v; want both %v", results["nil"], results["empty"], want)
			}
		})
	}
}

// LIB-P4: a refused Notify allocates nothing, whichever admission error it
// returns: the reservation is decided before any copy. Outside a bubble,
// because AllocsPerRun measures the calling goroutine's real allocations.
func TestRefusedNotify_ZeroAllocs(t *testing.T) {
	const C, Q, S = 1, 1, 1024
	e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q, MaxMessageSize: S}, 200)
	mustNotify(t, e.client, []byte("in flight"))
	mustNotify(t, e.client, []byte("waiting"))
	valid, oversized := []byte(strings.Repeat("v", S)), []byte(strings.Repeat("o", S+1))
	check := func(name string, msg []byte, want error) {
		t.Helper()
		// One call first: if it is admitted instead of refused, measuring
		// 1000 more would fill the work channel and block.
		if err := e.client.Notify(msg); err != want { // exact sentinel identity
			t.Errorf("%s: Notify = %v, want %v", name, err, want)
			return
		}
		var wrong error
		allocs := testing.AllocsPerRun(1000, func() {
			if err := e.client.Notify(msg); err != want { // exact sentinel identity
				wrong = err
			}
		})
		if wrong != nil {
			t.Errorf("%s: Notify = %v, want %v", name, wrong, want)
		}
		if allocs != 0 {
			t.Errorf("%s: a refused Notify allocated %v times, want 0", name, allocs)
		}
	}
	check("queue full", valid, notifier.ErrQueueFull)
	check("too large", oversized, notifier.ErrMessageTooLarge)
	h.releaseAll()
	e.closeClient(t)
	check("closed", valid, notifier.ErrClosed)
}

// LIB-P4: a storm of refused Notify calls from many goroutines against a full
// budget retains no message copy. The live heap the client adds stays within
// the (Q + C) × S its admitted messages may hold, plus a fixed 512 KiB for
// the client, transport and in-memory network (the receiver's records of the
// C bodies it has read are the test's, and subtracted); the storm alone grows
// the heap by under a quarter of one message. In a bubble, so synctest.Wait settles the
// in-flight transfers before each measurement. Run under -race too (Ur).
func TestRefusalStorm_RetainedWithinBudget(t *testing.T) {
	const C, Q, S = 2, 2, 1 << 20
	const goroutines, callsEach = 16, 2000
	const fixed = 512 << 10 // client, transport and in-memory network
	heap := func() int64 {
		synctest.Wait()
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int64(m.HeapAlloc)
	}
	synctest.Test(t, func(t *testing.T) {
		msg := []byte(strings.Repeat("p", S))
		before := heap()
		e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q, MaxMessageSize: S}, 200)
		for range C + Q {
			mustNotify(t, e.client, msg)
		}
		full := heap()
		var wg sync.WaitGroup
		var mu sync.Mutex
		var unexpected []error
		for range goroutines {
			wg.Go(func() {
				for range callsEach {
					if err := e.client.Notify(msg); !errors.Is(err, notifier.ErrQueueFull) {
						mu.Lock()
						unexpected = append(unexpected, err)
						mu.Unlock()
					}
				}
			})
		}
		wg.Wait()
		after := heap()
		h.releaseAll()
		e.closeClient(t)
		if len(unexpected) > 0 {
			t.Errorf("%d storm calls were not refused with ErrQueueFull, e.g. %v", len(unexpected), unexpected[0])
		}
		receiverRecords := int64(C * S) // the held requests' bodies, recorded by the test receiver
		retained, storm := after-before-receiverRecords, after-full
		budget := int64((Q+C)*S + fixed)
		t.Logf("%d refused calls of %d bytes: client retains %d bytes (budget %d), storm %+d",
			goroutines*callsEach, S, retained, budget, storm)
		if retained > budget {
			t.Errorf("the client retains %d bytes, want ≤ (Q + C) × S + fixed = %d", retained, budget)
		}
		if storm >= S/4 {
			t.Errorf("the refusal storm alone grew the live heap by %d bytes, want under S / 4 = %d", storm, S/4)
		}
		runtime.KeepAlive(msg)
	})
}

// LIB-N3: against a receiver that holds every request open, a burst of
// N ≫ C messages never has more than C attempts in flight at the receiver,
// and reaches exactly C. MaxConcurrency 0 selects the default 16. (A
// negative value is rejected at construction: TestConfigValidation.)
func TestInFlightBound(t *testing.T) {
	for _, tc := range []struct{ configured, C int }{{1, 1}, {4, 4}, {0, 16}} {
		t.Run(fmt.Sprintf("configured=%d", tc.configured), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: tc.configured, QueueCapacity: 1024}, 200)
				n := 50 * tc.C
				for i := range n {
					mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
				}
				synctest.Wait()
				if p := e.recv.MaxInFlight(); p != tc.C {
					t.Errorf("held at once: %d, want exactly C = %d", p, tc.C)
				}
				for range n - tc.C { // release one at a time; the bound must hold throughout
					h.release()
					synctest.Wait()
				}
				h.releaseAll()
				e.closeClient(t)
				if p := e.recv.MaxInFlight(); p != tc.C {
					t.Errorf("peak in flight over the whole burst: %d, want C = %d", p, tc.C)
				}
				if d := e.outcomes.Count(notifier.OutcomeDelivered); d != n {
					t.Errorf("delivered %d, want %d", d, n)
				}
			})
		})
	}
}

// LIB-C1: many goroutines call Notify concurrently, while messages complete
// and Close starts part-way through; under -race nothing is reported, every
// call returns nil or an admission error, and every admitted message has
// exactly one outcome. Real goroutines and real time, outside a bubble.
func TestConcurrentNotify_Race(t *testing.T) {
	const C, Q, goroutines, callsEach = 4, 8, 32, 200
	e := newEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q}, &receiver{})
	var mu sync.Mutex
	counts := map[error]int{}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for g := range goroutines {
		wg.Go(func() {
			<-start
			for i := range callsEach {
				err := e.client.Notify(fmt.Appendf(nil, "g%d-%d", g, i))
				mu.Lock()
				counts[err]++
				mu.Unlock()
				if g == 0 && i == callsEach/2 {
					go e.client.Close(t.Context()) // shutdown races the remaining calls
				}
			}
		})
	}
	close(start)
	wg.Wait()
	e.closeClient(t)
	total := 0
	for err, n := range counts {
		switch err {
		case nil, notifier.ErrQueueFull, notifier.ErrClosed:
		default:
			t.Errorf("Notify returned %v (%d times), want nil or an admission error", err, n)
		}
		total += n
	}
	if total != goroutines*callsEach {
		t.Errorf("%d calls returned, want %d", total, goroutines*callsEach)
	}
	if got := e.outcomes.Total(); got != counts[nil] {
		t.Errorf("%d outcomes for %d admitted messages, want exactly one each", got, counts[nil])
	}
	t.Logf("admitted %d, queue full %d, closed %d", counts[nil], counts[notifier.ErrQueueFull], counts[notifier.ErrClosed])
}
