package notifier_test

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// largeBodyReceiver answers 200 with a 1 MiB body, far above L, so the
// client closes the body early. (Go 1.27 then drains up to 256 KiB after
// Close; Go 1.26 does not. Both versions run in CI.)
func largeBodyReceiver() *receiver {
	return &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte("b"), 1<<20))
	}}
}

// clientPath is one of the three client paths of LIB-T1.
type clientPath struct {
	name, proto string
	build       func(t *testing.T, cfg notifier.Config, recv *receiver) *env
}

var (
	pathHTTP1, pathTLSHTTP1, pathTLSHTTP2 = transports[0], transports[1], transports[2]
)

var transports = []clientPath{
	{"HTTP1", "HTTP/1.1", func(t *testing.T, cfg notifier.Config, recv *receiver) *env { return newEnv(t, cfg, recv) }},
	{"TLS-http1.1", "HTTP/1.1", func(t *testing.T, cfg notifier.Config, recv *receiver) *env {
		return newEnvHTTPS(t, cfg, recv, http1OnlyTLS)
	}},
	{"TLS-HTTP2", "HTTP/2.0", func(t *testing.T, cfg notifier.Config, recv *receiver) *env {
		return newEnvHTTPS(t, cfg, recv, nil)
	}},
}

// LIB-T1: after Close returns, every dialled connection is closed and the
// registry is empty, at that very moment (wait bound 0, stricter than the
// criterion's bounded wait), on HTTP/1, TLS with http/1.1 and TLS with
// HTTP/2, after idle deliveries, interrupted attempts, timed-out attempts and
// an early Body.Close of a large body. Then no client-connection goroutine
// remains.
func TestClose_NoPooledConnections(t *testing.T) {
	const C = 3
	scenarios := []struct {
		name        string
		recv        func() *receiver
		cfg         notifier.Config
		run         func(t *testing.T, e *env) error // sends and closes; returns Close's result
		interrupted bool                             // Close's result is interrupted; otherwise nil
		want        func(t *testing.T, e *env)
	}{
		{"idle after deliveries", func() *receiver { return &receiver{} }, notifier.Config{},
			func(t *testing.T, e *env) error {
				for i := range 2 * C {
					mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
				}
				synctest.Wait()
				return e.client.Close(context.Background())
			}, false,
			func(t *testing.T, e *env) {
				if d := e.outcomes.Count(notifier.OutcomeDelivered); d != 2*C {
					t.Errorf("delivered %d, want %d", d, 2*C)
				}
			}},
		{"interrupted in flight", func() *receiver { return behaving(hanging) }, notifier.Config{},
			func(t *testing.T, e *env) error {
				fillInFlight(t, e, C)
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				return e.client.Close(ctx)
			}, true,
			func(t *testing.T, e *env) {
				if interrupted, _ := failuresBy(t, e.failed.All()); len(interrupted) != C {
					t.Errorf("%d interrupted attempts, want %d", len(interrupted), C)
				}
			}},
		{"timed out", func() *receiver { return behaving(hanging) }, notifier.Config{RequestTimeout: time.Second},
			func(t *testing.T, e *env) error {
				fillInFlight(t, e, C)
				time.Sleep(2 * time.Second)
				synctest.Wait()
				return e.client.Close(context.Background())
			}, false,
			func(t *testing.T, e *env) {
				if n := e.outcomes.Count(notifier.OutcomeCategory2); n != C {
					t.Errorf("%d category-2 outcomes, want %d timed out", n, C)
				}
			}},
		{"early Body.Close of a large body", largeBodyReceiver, notifier.Config{},
			func(t *testing.T, e *env) error {
				for i := range C {
					mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
				}
				synctest.Wait()
				return e.client.Close(context.Background())
			}, false,
			func(t *testing.T, e *env) {
				if d := e.outcomes.Count(notifier.OutcomeDelivered); d != C {
					t.Errorf("delivered %d, want %d", d, C)
				}
			}},
	}
	for _, tr := range transports {
		for _, sc := range scenarios {
			t.Run(tr.name+"/"+sc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					cfg := sc.cfg
					cfg.MaxConcurrency = C
					e := tr.build(t, cfg, sc.recv())
					err := sc.run(t, e)
					assertClosedClean(t, e.client, e.net) // before any synctest.Wait
					if sc.interrupted {
						wantInterrupted(t, err, context.DeadlineExceeded)
					} else if err != nil {
						t.Errorf("Close = %v, want nil", err)
					}
					sc.want(t, e)
					assertNoClientGoroutines(t)
					for _, r := range e.recv.Requests() {
						if r.Proto != tr.proto {
							t.Errorf("request over %s, want %s", r.Proto, tr.proto)
							break
						}
					}
				})
			})
		}
	}
}

// LIB-T1, the F1 regression test: C attempts in flight on one HTTP/2
// connection to a receiver that never answers. Close with a 1 s deadline
// returns at exactly 1 s, not after IdleConnTimeout, with the connection
// closed; the receiver sees the connection close.
func TestClose_InterruptedHTTP2ClosesConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const C = 4
		var closedConns atomic.Int32
		e := newEnvHTTPS(t, notifier.Config{MaxConcurrency: C}, behaving(hanging), func(s *http.Server) {
			s.ConnState = func(_ net.Conn, st http.ConnState) {
				if st == http.StateClosed {
					closedConns.Add(1)
				}
			}
		})
		// One attempt first, so the HTTP/2 connection exists before the others
		// start (simultaneous first attempts would each dial).
		mustNotify(t, e.client, []byte("m0"))
		synctest.Wait()
		for i := 1; i < C; i++ {
			mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
		}
		synctest.Wait()
		if n, held := e.net.Total(), len(e.recv.Requests()); n != 1 || held != C {
			t.Errorf("%d connections, %d requests held; want all %d attempts on one HTTP/2 connection", n, held, C)
		}
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err := e.client.Close(ctx)
		if elapsed := time.Since(start); elapsed != time.Second {
			t.Errorf("Close returned after %v, want exactly 1 s", elapsed)
		}
		wantInterrupted(t, err, context.DeadlineExceeded)
		assertClosedClean(t, e.client, e.net)
		synctest.Wait()
		if n := closedConns.Load(); n != 1 {
			t.Errorf("receiver saw %d connections close, want 1", n)
		}
		for _, r := range e.recv.Requests() {
			if r.Proto != "HTTP/2.0" {
				t.Errorf("request over %s, want HTTP/2.0", r.Proto)
				break
			}
		}
	})
}

// R6 (spec §5.11): the registry is empty and no socket is open the moment
// Close returns, for seeded random mixes of deliveries, hanging and failing
// receivers, gated dials (honouring or ignoring their context), timeouts and
// interrupts, on HTTP/1 and HTTP/2. (Every other Close-path test checks the
// same through assertClosedClean.)
func TestClose_RegistryEmptyBeforeReturn(t *testing.T) {
	for seed := uint64(1); seed <= 48; seed++ {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := rand.New(rand.NewPCG(seed, 0x0906))
				C := 1 + r.IntN(4)
				recv := &receiver{respond: func(w http.ResponseWriter, req *http.Request) {
					kind, _, _ := strings.Cut(bodyOf(req), "-")
					switch kind {
					case "hang":
						<-req.Context().Done()
						panic(http.ErrAbortHandler)
					case "fail":
						w.WriteHeader(http.StatusBadGateway)
					case "slow":
						time.Sleep(300 * time.Millisecond)
					}
				}}
				cfg := notifier.Config{MaxConcurrency: C, QueueCapacity: 16, RequestTimeout: time.Duration(500+r.IntN(2500)) * time.Millisecond}
				tr := []clientPath{pathHTTP1, pathTLSHTTP2}[r.IntN(2)]
				e := tr.build(t, cfg, recv)
				gateMode := r.IntN(3) // 0 none, 1 honours ctx, 2 ignores ctx
				gate := make(chan struct{})
				if gateMode > 0 {
					e.net.GateDials(gate, gateMode == 2)
					releaseAfter := time.Duration(r.IntN(4000)) * time.Millisecond
					go func() { time.Sleep(releaseAfter); close(gate) }()
				} else {
					close(gate)
				}
				kinds := []string{"ok", "hang", "fail", "slow"}
				admitted := 0
				for i := range 3 + r.IntN(20) {
					if e.client.Notify(fmt.Appendf(nil, "%s-%d", kinds[r.IntN(len(kinds))], i)) == nil {
						admitted++
					}
					if r.IntN(3) == 0 {
						time.Sleep(time.Duration(r.IntN(500)) * time.Millisecond)
					}
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(r.IntN(3000))*time.Millisecond)
				defer cancel()
				e.client.Close(ctx)
				assertClosedClean(t, e.client, e.net) // the moment Close returns
				if n := e.outcomes.Total(); n != admitted {
					t.Errorf("%d outcomes, want %d admitted", n, admitted)
				}
				time.Sleep(5 * time.Second) // let the gate releaser and receiver handlers finish
				assertNoClientGoroutines(t)
			})
		})
	}
}

// LIB-N4, OQ-8: with the registry's C-slot semaphore, open sockets plus dials
// in progress never exceed C, on HTTP/1 and on HTTP/2, also when the receiver
// retires a connection after every response (Connection: close: HTTP/1
// closes it, Go's HTTP/2 server sends GOAWAY) or when a low HTTP/2 stream
// limit refuses streams. 2C is never asserted: it was an observation without
// the semaphore, not a bound.
//
// The peak is measured at the base dialer (memnet): a dial in progress there
// is exactly a registry reservation, because the registry holds the slot
// across that call. RegistryStats is also checked at every quiescent point:
// tokens never exceed C and always equal tracked connections plus dials.
func TestConnectionBound(t *testing.T) {
	type variant struct {
		name  string
		build func(t *testing.T, cfg notifier.Config, b receiverBehaviour) *env
	}
	variants := []variant{{"HTTP1", func(t *testing.T, cfg notifier.Config, b receiverBehaviour) *env {
		return newEnv(t, cfg, behaving(b))
	}}}
	for _, limit := range []int{1, 2, 100} {
		variants = append(variants, variant{fmt.Sprintf("HTTP2/limit=%d", limit), func(t *testing.T, cfg notifier.Config, b receiverBehaviour) *env {
			return newEnvHTTPS(t, cfg, behaving(b), streamLimit(limit))
		}})
	}
	for _, v := range variants {
		for _, C := range []int{1, 2, 4, 16} {
			for _, b := range []receiverBehaviour{fast, slow, hanging, closePerResponse} {
				perWorker := []int{25, 100} // N and 4N
				if b == hanging {
					perWorker = []int{5, 20} // each round of hanging attempts takes T
				}
				for _, k := range perWorker {
					t.Run(fmt.Sprintf("%s/C=%d/%s/N=%d", v.name, C, b, k*C), func(t *testing.T) {
						synctest.Test(t, func(t *testing.T) {
							n := k * C
							e := v.build(t, notifier.Config{MaxConcurrency: C, RequestTimeout: attemptTimeout, QueueCapacity: n}, b)
							for i := range n {
								mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
							}
							for e.outcomes.Total() < n {
								synctest.Wait()
								if conns, dials, tokens := e.client.RegistryStats(); tokens > C || tokens != conns+dials {
									e.closeClient(t)
									t.Fatalf("registry (conns %d, dials %d, tokens %d): want tokens ≤ C = %d and tokens = conns + dials", conns, dials, tokens, C)
								}
								time.Sleep(100 * time.Millisecond)
							}
							e.closeClient(t)
							if open, combined := e.net.Peaks(); combined > C {
								t.Errorf("peak sockets = %d, peak sockets + dials = %d; want ≤ C = %d", open, combined, C)
							}
							if b == closePerResponse && e.net.Total() < 2 {
								t.Errorf("%d dials, want several: Connection: close should retire connections", e.net.Total())
							}
						})
					})
				}
			}
		}
	}
}
