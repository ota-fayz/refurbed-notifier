package notifier_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// closeAsync starts Close(ctx) in a goroutine. wait blocks until it returns
// and reports the fake time at which it did and its result; returned reports
// whether it has returned yet.
func closeAsync(ctx context.Context, c *notifier.Client) (wait func() (time.Time, error), returned func() bool) {
	type res struct {
		err error
		at  time.Time
	}
	ch := make(chan res, 1)
	var done atomic.Bool
	go func() {
		err := c.Close(ctx)
		done.Store(true)
		ch <- res{err, time.Now()}
	}()
	var once sync.Once
	var r res
	return func() (time.Time, error) { once.Do(func() { r = <-ch }); return r.at, r.err }, done.Load
}

// wantInterrupted checks err is the shared interrupted result for trigger.
func wantInterrupted(t *testing.T, err, trigger error) {
	t.Helper()
	if !errors.Is(err, notifier.ErrInterrupted) || !errors.Is(err, trigger) {
		t.Errorf("Close = %v, want a result matching ErrInterrupted and %v", err, trigger)
	}
}

// failuresBy splits handler calls into in-flight interruptions (category 2,
// matching ErrInterrupted) and not-attempted messages, failing on anything
// else.
func failuresBy(t *testing.T, fs []notifier.Failure) (interrupted, notAttempted []string) {
	t.Helper()
	for _, f := range fs {
		switch {
		case errors.Is(f.Cause(), notifier.ErrNotAttempted):
			notAttempted = append(notAttempted, string(f.Message()))
		case isCategory2(f.Cause()) && errors.Is(f.Cause(), notifier.ErrInterrupted):
			interrupted = append(interrupted, string(f.Message()))
		default:
			t.Errorf("%s: cause %v, want an interrupted attempt or ErrNotAttempted", f.Message(), f.Cause())
		}
	}
	return interrupted, notAttempted
}

// LIB-L1: once Close has started, every Notify returns ErrClosed at once:
// while the drain is still running, and after Close has returned.
func TestClose_RefusesImmediately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: 1, QueueCapacity: 4}, 200)
		fillInFlight(t, e, 1)
		wait, returned := closeAsync(context.Background(), e.client)
		synctest.Wait()
		if returned() {
			t.Fatal("Close returned while a message was still in flight")
		}
		start := time.Now()
		for _, msg := range [][]byte{[]byte("during drain"), nil, {}} {
			if err := e.client.Notify(msg); !errors.Is(err, notifier.ErrClosed) {
				t.Errorf("Notify(%q) during the drain = %v, want ErrClosed", msg, err)
			}
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("refusals during the drain took %v of fake time, want none", elapsed)
		}
		h.releaseAll()
		if _, err := wait(); err != nil {
			t.Errorf("Close = %v, want nil", err)
		}
		assertClosedClean(t, e.client, e.net)
		if err := e.client.Notify([]byte("after")); !errors.Is(err, notifier.ErrClosed) {
			t.Errorf("Notify after Close = %v, want ErrClosed", err)
		}
		if n := len(e.recv.Requests()); n != 1 {
			t.Errorf("receiver saw %d requests, want only the one admitted before Close", n)
		}
	})
}

// LIB-L3: when Close's context expires, in-flight attempts are interrupted
// (category 2, matching ErrInterrupted) and queued messages are reported as
// not attempted, all at the deadline; Close returns the interrupted result.
func TestClose_InterruptedDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const C, Q = 2, 4
		e, _ := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: Q}, 200)
		fillInFlight(t, e, C)
		for i := range Q {
			mustNotify(t, e.client, fmt.Appendf(nil, "queued-%d", i))
		}
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err := e.client.Close(ctx)
		if at := time.Since(start); at != time.Second {
			t.Errorf("Close returned after %v, want exactly the 1 s deadline", at)
		}
		wantInterrupted(t, err, context.DeadlineExceeded)
		assertClosedClean(t, e.client, e.net)
		interrupted, notAttempted := failuresBy(t, e.failed.All())
		if len(interrupted) != C || len(notAttempted) != Q {
			t.Errorf("interrupted %v, not attempted %v; want %d and %d", interrupted, notAttempted, C, Q)
		}
		for _, at := range e.failed.Times() {
			if at.Sub(start) != time.Second {
				t.Errorf("an outcome was reported after %v, want at the deadline", at.Sub(start))
			}
		}
		if n := len(e.recv.Requests()); n != C {
			t.Errorf("receiver saw %d requests, want %d (no queued message attempted)", n, C)
		}
		if got := e.outcomes.Count(notifier.OutcomeNotAttempted); got != Q {
			t.Errorf("onOutcome counted %d not attempted, want %d", got, Q)
		}
	})
}

// LIB-L5: an ErrorHandler that is running and blocked delays Close beyond its
// expired context: Close returns only after the handler returns.
func TestClose_WaitsForBlockingHandler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		bh := newBlockingHandler()
		e := newEnv(t, notifier.Config{MaxConcurrency: 1, QueueCapacity: 1, ErrorHandler: bh.handle}, always500())
		t.Cleanup(func() { bh.releaseAll(); e.client.Close(context.Background()) })
		mustNotify(t, e.client, []byte("fails"))
		synctest.Wait() // its handler is running and blocked
		mustNotify(t, e.client, []byte("queued"))
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		wait, returned := closeAsync(ctx, e.client)
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if returned() {
			t.Fatal("Close returned while a handler was still blocked")
		}
		bh.releaseAll()
		at, err := wait()
		if at.Sub(start) != 10*time.Second {
			t.Errorf("Close returned after %v, want when the handler returned (10 s)", at.Sub(start))
		}
		wantInterrupted(t, err, context.DeadlineExceeded)
		assertClosedClean(t, e.client, e.net)
		if _, _, calls := bh.stats(); calls != 2 {
			t.Errorf("handler called %d times, want 2 (the failure, then the queued message as not attempted)", calls)
		}
	})
}

// LIB-L6: a second, concurrent Close with a short deadline interrupts a drain
// that a first Close with a long deadline started; both return the same
// result at the short deadline. Also with a second context that is already
// cancelled: the interrupt then happens at once (spec §4.7 step 4).
func TestClose_Escalation(t *testing.T) {
	for _, alreadyCancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("alreadyCancelled=%v", alreadyCancelled), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const C = 2
				e, _ := newHeldEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: 2}, 200)
				fillInFlight(t, e, C)
				mustNotify(t, e.client, []byte("queued"))
				start := time.Now()
				long, cancelLong := context.WithTimeout(context.Background(), time.Hour)
				defer cancelLong()
				waitA, returnedA := closeAsync(long, e.client)
				time.Sleep(2 * time.Second)
				synctest.Wait()
				if returnedA() {
					t.Fatal("the long Close returned while messages were in flight")
				}
				short, cancelShort := context.WithTimeout(context.Background(), time.Second)
				defer cancelShort()
				wantAt, trigger := 3*time.Second, context.DeadlineExceeded
				if alreadyCancelled {
					cancelShort()
					wantAt, trigger = 2*time.Second, context.Canceled
				}
				errB := e.client.Close(short)
				atA, errA := waitA()
				if atA.Sub(start) != wantAt || time.Since(start) != wantAt {
					t.Errorf("Close calls returned at %v and %v, want both at %v", atA.Sub(start), time.Since(start), wantAt)
				}
				wantInterrupted(t, errB, trigger)
				if errA != errB {
					t.Errorf("first Close = %v, second = %v; want the same result", errA, errB)
				}
				assertClosedClean(t, e.client, e.net)
				interrupted, notAttempted := failuresBy(t, e.failed.All())
				if len(interrupted) != C || len(notAttempted) != 1 {
					t.Errorf("interrupted %v, not attempted %v; want %d and 1", interrupted, notAttempted, C)
				}
			})
		})
	}
}

// LIB-L7: with deadlines d1 < d2, the drain is interrupted at d1 whichever
// Close call came first.
func TestClose_OrderIndependentDeadlines(t *testing.T) {
	const d1, d2 = time.Second, 3 * time.Second
	for _, shortFirst := range []bool{true, false} {
		t.Run(fmt.Sprintf("shortFirst=%v", shortFirst), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, _ := newHeldEnv(t, notifier.Config{MaxConcurrency: 1, QueueCapacity: 1}, 200)
				fillInFlight(t, e, 1)
				mustNotify(t, e.client, []byte("queued"))
				start := time.Now()
				ctx1, cancel1 := context.WithDeadline(context.Background(), start.Add(d1))
				defer cancel1()
				ctx2, cancel2 := context.WithDeadline(context.Background(), start.Add(d2))
				defer cancel2()
				first, second := ctx1, ctx2
				if !shortFirst {
					first, second = ctx2, ctx1
				}
				waitFirst, _ := closeAsync(first, e.client)
				synctest.Wait() // the first call is the one that began the shutdown
				waitSecond, _ := closeAsync(second, e.client)
				atF, errF := waitFirst()
				atS, errS := waitSecond()
				if atF.Sub(start) != d1 || atS.Sub(start) != d1 {
					t.Errorf("Close calls returned at %v and %v, want both at d1 = %v", atF.Sub(start), atS.Sub(start), d1)
				}
				wantInterrupted(t, errF, context.DeadlineExceeded)
				if errF != errS {
					t.Errorf("results %v and %v, want the same", errF, errS)
				}
				assertClosedClean(t, e.client, e.net)
				if _, notAttempted := failuresBy(t, e.failed.All()); len(notAttempted) != 1 {
					t.Errorf("not attempted %v, want the queued message", notAttempted)
				}
			})
		})
	}
}

// LIB-L7, LIB-C2, LIB-L3 (§5.10): the first Close's context ends while an
// admitted message's handoff is still pending. The interrupt happens at the
// deadline anyway: the in-flight attempt is interrupted and the queued
// message is not attempted while the handoff is still pending; the pending
// message is then not attempted too, and gets exactly one outcome.
func TestClose_InterruptsDuringPendingHandoff(t *testing.T) {
	for _, alreadyCancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("alreadyCancelled=%v", alreadyCancelled), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, _ := newHeldEnv(t, notifier.Config{MaxConcurrency: 1, QueueCapacity: 4}, 200)
				mustNotify(t, e.client, []byte("m1"))
				synctest.Wait() // m1 is in flight
				mustNotify(t, e.client, []byte("m2"))
				if err := e.client.ReserveForTest(len("m3")); err != nil {
					t.Fatalf("ReserveForTest = %v, want nil", err)
				}
				start := time.Now()
				deadline, trigger := time.Second, error(context.DeadlineExceeded)
				ctx, cancel := context.WithDeadline(context.Background(), start.Add(deadline))
				defer cancel()
				if alreadyCancelled {
					deadline, trigger = 0, context.Canceled
					cancel()
				}
				wait, returned := closeAsync(ctx, e.client)
				time.Sleep(deadline)
				synctest.Wait()

				// m3's handoff is still pending.
				if returned() {
					t.Fatal("Close returned while m3's handoff was pending")
				}
				fs, times := e.failed.All(), e.failed.Times()
				if len(fs) != 2 {
					e.client.HandoffForTest([]byte("m3"))
					t.Fatalf("handler got %d calls before the handoff, want 2 (m1 interrupted, m2 not attempted)", len(fs))
				}
				for i, f := range fs {
					want := map[string]bool{"m1": true, "m2": false}[string(f.Message())] // true: interrupted
					if want && !(isCategory2(f.Cause()) && errors.Is(f.Cause(), notifier.ErrInterrupted)) ||
						!want && !errors.Is(f.Cause(), notifier.ErrNotAttempted) {
						t.Errorf("%s: cause %v", f.Message(), f.Cause())
					}
					if at := times[i].Sub(start); at != deadline {
						t.Errorf("%s reported at %v, want exactly %v", f.Message(), at, deadline)
					}
				}
				if n := len(e.recv.Requests()); n != 1 {
					t.Errorf("receiver saw %d requests, want 1", n)
				}

				e.client.HandoffForTest([]byte("m3"))
				_, err := wait()
				wantInterrupted(t, err, trigger)
				assertClosedClean(t, e.client, e.net)
				fs = e.failed.All()
				if len(fs) != 3 || string(fs[2].Message()) != "m3" || !errors.Is(fs[2].Cause(), notifier.ErrNotAttempted) {
					t.Errorf("handler calls %v, want m3 last, as not attempted", fs)
				}
				if n := e.outcomes.Total(); n != 3 {
					t.Errorf("onOutcome counted %d outcomes, want 3", n)
				}
				if n := len(e.recv.Requests()); n != 1 {
					t.Errorf("receiver saw %d requests, want still 1", n)
				}
			})
		})
	}
}

// LIB-L8: no handler starts, and none is still running, once any Close with
// a non-nil context has returned, across concurrent calls and repeated calls
// after shutdown. Each Close sets a flag the moment it
// returns; every handler checks the flag when it starts and when it ends.
// Close(nil) returns an ordinary error at once and gives no such guarantee,
// so it is not part of this check.
func TestClose_NoHandlerAfterReturn(t *testing.T) {
	deadlines := []time.Duration{-1, 0, 50 * time.Millisecond, time.Second, time.Hour} // -1: already cancelled
	for _, d := range deadlines {
		t.Run(fmt.Sprintf("deadline=%v", d), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var closed atomic.Bool
				var violations atomic.Int32
				handler := func(f notifier.Failure) {
					if closed.Load() {
						violations.Add(1)
					}
					time.Sleep(20 * time.Millisecond)
					if closed.Load() {
						violations.Add(1)
					}
				}
				recv := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
					time.Sleep(30 * time.Millisecond)
					w.WriteHeader(http.StatusServiceUnavailable)
				}}
				e := newEnv(t, notifier.Config{MaxConcurrency: 2, QueueCapacity: 16, ErrorHandler: handler}, recv)
				for i := range 18 {
					mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
				}
				if err := e.client.Close(nil); err == nil || errors.Is(err, notifier.ErrInterrupted) {
					t.Errorf("Close(nil) = %v, want an ordinary error", err)
				}
				var wg sync.WaitGroup
				for _, dd := range []time.Duration{d, d + 10*time.Millisecond, time.Hour} {
					wg.Go(func() {
						ctx, cancel := context.WithTimeout(context.Background(), dd)
						defer cancel()
						if dd < 0 {
							cancel()
						}
						e.client.Close(ctx)
						closed.Store(true)
					})
				}
				wg.Wait()
				// Repeated calls after shutdown finished: no handler may run either.
				for _, dd := range []time.Duration{-1, time.Second} {
					ctx, cancel := context.WithTimeout(context.Background(), dd)
					e.client.Close(ctx)
					cancel()
				}
				synctest.Wait()
				time.Sleep(time.Second) // a late handler would run meanwhile
				if n := violations.Load(); n != 0 {
					t.Errorf("%d handler starts or ends after a Close returned, want none", n)
				}
				if n := e.outcomes.Total(); n != 18 {
					t.Errorf("%d outcomes, want 18", n)
				}
				assertClosedClean(t, e.client, e.net)
			})
		})
	}
}

// LIB-L9: after shutdown, Close returns the same result at once, whatever its
// context, with no other effect.
func TestClose_Repeated(t *testing.T) {
	for _, interrupt := range []bool{false, true} {
		t.Run(fmt.Sprintf("interrupted=%v", interrupt), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e, h := newHeldEnv(t, notifier.Config{MaxConcurrency: 1, QueueCapacity: 1}, 200)
				fillInFlight(t, e, 1)
				mustNotify(t, e.client, []byte("queued"))
				ctx, cancel := context.WithCancel(context.Background())
				if interrupt {
					cancel()
				} else {
					h.releaseAll()
				}
				first := e.client.Close(ctx)
				cancel()
				if interrupt {
					wantInterrupted(t, first, context.Canceled)
				} else if first != nil {
					t.Fatalf("Close = %v, want nil", first)
				}
				outcomes, calls, reqs := e.outcomes.Total(), len(e.failed.All()), len(e.recv.Requests())
				expired, cancelExpired := context.WithCancel(context.Background())
				cancelExpired()
				deadline, cancelDeadline := context.WithTimeout(context.Background(), time.Nanosecond)
				defer cancelDeadline()
				start := time.Now()
				for i, c := range []context.Context{context.Background(), expired, deadline, ctx} {
					if err := e.client.Close(c); err != first {
						t.Errorf("repeat %d: Close = %v, want the same result %v", i, err, first)
					}
				}
				if elapsed := time.Since(start); elapsed != 0 {
					t.Errorf("repeated Close calls took %v of fake time, want none", elapsed)
				}
				synctest.Wait()
				if e.outcomes.Total() != outcomes || len(e.failed.All()) != calls || len(e.recv.Requests()) != reqs {
					t.Errorf("a repeated Close changed outcomes, handler calls or requests")
				}
				assertClosedClean(t, e.client, e.net)
			})
		})
	}
}

// raceNotifyAgainstClose has senders call Notify while Close (with ctx)
// starts part-way through, then checks that every nil return has exactly one
// terminal outcome and every other return is an admission error.
func raceNotifyAgainstClose(t *testing.T, ctx context.Context, e *env, senders, callsEach int) (admitted int) {
	t.Helper()
	var mu sync.Mutex
	counts := map[error]int{}
	var wg sync.WaitGroup
	start := make(chan struct{})
	closeErr := make(chan error, 1)
	for g := range senders {
		wg.Go(func() {
			<-start
			// At least callsEach calls, and on until this sender has seen
			// ErrClosed, so every sender overlaps the start of Close however
			// the goroutines are scheduled (capped, in case Close never starts).
			for i := 0; i < 100*callsEach; i++ {
				err := e.client.Notify(fmt.Appendf(nil, "g%d-%d", g, i))
				mu.Lock()
				counts[err]++
				mu.Unlock()
				if g == 0 && i == callsEach/3 {
					go func() { closeErr <- e.client.Close(ctx) }()
				}
				if i >= callsEach && err == notifier.ErrClosed {
					break
				}
				if i%20 == 19 {
					runtime.Gosched() // give the Close goroutine a chance to run
				}
			}
		})
	}
	close(start)
	wg.Wait()
	err := <-closeErr
	if err != nil && !errors.Is(err, notifier.ErrInterrupted) {
		t.Errorf("Close = %v, want nil or an interrupted result", err)
	}
	assertClosedClean(t, e.client, e.net)
	for k, n := range counts {
		if k != nil && k != notifier.ErrQueueFull && k != notifier.ErrClosed {
			t.Errorf("Notify returned %v %d times, want nil or an admission error", k, n)
		}
	}
	if got := e.outcomes.Total(); got != counts[nil] {
		t.Errorf("%d nil returns but %d terminal outcomes, want them equal", counts[nil], got)
	}
	if counts[notifier.ErrClosed] < senders {
		t.Errorf("%d calls saw ErrClosed, want at least one per sender (%d): Close did not race the senders", counts[notifier.ErrClosed], senders)
	}
	return counts[nil]
}

// settleReceiver lets fake time run until receiver-side handlers whose client
// went away (interrupted attempts on a slow receiver) finish sleeping, so the
// bubble ends with no goroutine left.
func settleReceiver() {
	time.Sleep(time.Second)
	synctest.Wait()
}

// LIB-C2: Notify racing Close: nil returns equal the total of terminal
// outcomes. Under synctest (healthy, slow and hanging receivers, with and
// without an interrupt), and with real goroutines under -race (Ur).
func TestNotifyRacingClose(t *testing.T) {
	receivers := map[string]func() *receiver{
		"healthy": func() *receiver { return &receiver{} },
		"slow":    func() *receiver { return slowReceiver(20 * time.Millisecond) },
		"hanging": func() *receiver { return behaving(hanging) },
	}
	for name, mk := range receivers {
		for _, d := range []time.Duration{time.Hour, 50 * time.Millisecond} {
			if name == "hanging" && d == time.Hour {
				d = 5 * time.Second // a hanging receiver needs the interrupt to finish
			}
			t.Run(fmt.Sprintf("synctest/%s/deadline=%v", name, d), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					e := newEnv(t, notifier.Config{MaxConcurrency: 4, QueueCapacity: 8, RequestTimeout: time.Minute}, mk())
					ctx, cancel := context.WithTimeout(context.Background(), d)
					defer cancel()
					raceNotifyAgainstClose(t, ctx, e, 16, 60)
					settleReceiver()
				})
			})
		}
	}
	t.Run("real goroutines", func(t *testing.T) {
		for range 5 {
			e := newEnv(t, notifier.Config{MaxConcurrency: 4, QueueCapacity: 8}, &receiver{})
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Millisecond)
			raceNotifyAgainstClose(t, ctx, e, 32, 200)
			cancel()
		}
	})
}

// LIB-L4: delivered + delivery failed + not attempted equals admitted, for
// seeded random mixes of receiver behaviour (per message), concurrency,
// queue size, burst size, and one or two Close calls with random deadlines.
// Each message reaches exactly one outcome: a delivered message is never
// also reported to the handler, and no message is reported twice.
func TestOutcomeInvariant_Randomized(t *testing.T) {
	behaviours := []string{"ok", "500", "slow", "hang", "reset"}
	for seed := uint64(1); seed <= 40; seed++ {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := rand.New(rand.NewPCG(seed, 0x09))
				C, Q := 1+r.IntN(4), r.IntN(8)
				recv := &receiver{respond: func(w http.ResponseWriter, req *http.Request) {
					kind, _, _ := strings.Cut(bodyOf(req), ":")
					switch kind {
					case "500":
						w.WriteHeader(http.StatusInternalServerError)
					case "slow":
						time.Sleep(200 * time.Millisecond)
					case "hang":
						<-req.Context().Done()
						panic(http.ErrAbortHandler)
					case "reset":
						panic(http.ErrAbortHandler) // the server drops the connection
					}
				}}
				e := newEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: max(Q, 1), RequestTimeout: 2 * time.Second}, recv)
				admitted := map[string]bool{}
				for i := range 5 + r.IntN(30) {
					msg := fmt.Sprintf("%s:%d", behaviours[r.IntN(len(behaviours))], i)
					if err := e.client.Notify([]byte(msg)); err == nil {
						admitted[msg] = true
					} else if !errors.Is(err, notifier.ErrQueueFull) {
						t.Errorf("Notify = %v, want nil or ErrQueueFull", err)
					}
					if r.IntN(4) == 0 {
						time.Sleep(time.Duration(r.IntN(300)) * time.Millisecond)
					}
				}
				var wg sync.WaitGroup
				for range 1 + r.IntN(2) {
					d := time.Duration(r.IntN(3000)) * time.Millisecond
					wg.Go(func() {
						ctx, cancel := context.WithTimeout(context.Background(), d)
						defer cancel()
						if err := e.client.Close(ctx); err != nil && !errors.Is(err, notifier.ErrInterrupted) {
							t.Errorf("Close = %v", err)
						}
					})
				}
				wg.Wait()
				assertClosedClean(t, e.client, e.net)
				settleReceiver()

				delivered := e.outcomes.Count(notifier.OutcomeDelivered)
				cat1 := e.outcomes.Count(notifier.OutcomeCategory1)
				cat2 := e.outcomes.Count(notifier.OutcomeCategory2)
				notAttempted := e.outcomes.Count(notifier.OutcomeNotAttempted)
				t.Logf("C=%d Q=%d admitted %d: delivered %d, category 1 %d, category 2 %d, not attempted %d",
					C, Q, len(admitted), delivered, cat1, cat2, notAttempted)
				if sum := delivered + cat1 + cat2 + notAttempted; sum != len(admitted) || e.outcomes.Total() != sum {
					t.Errorf("delivered %d + category 1 %d + category 2 %d + not attempted %d = %d, want admitted = %d",
						delivered, cat1, cat2, notAttempted, sum, len(admitted))
				}
				reported := map[string]bool{}
				for _, f := range e.failed.All() {
					m := string(f.Message())
					if !admitted[m] || reported[m] {
						t.Errorf("%s reported to the handler unexpectedly or twice", m)
					}
					reported[m] = true
				}
				if len(reported) != cat1+cat2+notAttempted {
					t.Errorf("%d handler calls, want one per failure (%d)", len(reported), cat1+cat2+notAttempted)
				}
			})
		})
	}
}

// LIB-L2: with a healthy receiver and a non-expiring context, Close returns
// nil only after every admitted message was delivered (D6).
func TestClose_FullDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const n, C, d = 10, 2, 100 * time.Millisecond
		// One message takes 20·d, so one worker exits while the other is still
		// busy: a Close that returned when the first worker exited is visible.
		rv := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Content-Length") == "4" { // "slow"
				time.Sleep(20 * d)
				return
			}
			time.Sleep(d)
		}}
		e := newEnv(t, notifier.Config{MaxConcurrency: C, QueueCapacity: n}, rv)
		mustNotify(t, e.client, []byte("slow"))
		for i := range n - 1 {
			mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
		}
		start := time.Now()
		closed := make(chan error, 1)
		go func() { closed <- e.client.Close(context.Background()) }()

		time.Sleep(d) // part-way through the drain
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatalf("Close returned %v after %v with %d of %d delivered", err, time.Since(start), e.outcomes.Count(notifier.OutcomeDelivered), n)
		default:
		}
		if err := <-closed; err != nil {
			t.Fatalf("Close = %v, want nil", err)
		}
		if got := e.outcomes.Count(notifier.OutcomeDelivered); got != n {
			t.Errorf("delivered when Close returned = %d, want %d", got, n)
		}
		if got := len(e.recv.Requests()); got != n {
			t.Errorf("receiver saw %d requests, want %d", got, n)
		}
		// Worker A spends 20·d on "slow" while worker B delivers the other 9
		// and exits at 9·d; the drain ends when A finishes, at 20·d.
		if want := 20 * d; time.Since(start) != want {
			t.Errorf("drain took %v of fake time, want %v", time.Since(start), want)
		}
		if err := e.client.Notify([]byte("late")); !errors.Is(err, notifier.ErrClosed) {
			t.Errorf("Notify after Close = %v, want ErrClosed", err)
		}
		e.closeClient(t) // a repeated Close returns the same nil result
	})
}
