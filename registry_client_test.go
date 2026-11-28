package notifier_test

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// Client-level connection-registry tests (spec §4.6, §5.11): the in-package
// registry unit tests are in registry_test.go and registry_shutdown_test.go.

// R2, R6, client-level variant of TestRegistry_DialReturnsAfterClosing: a
// dial that ignores its context is still in progress when Close's deadline
// interrupts the attempt. Close returns only once that dial has settled, with
// the late connection closed and the registry empty.
func TestRegistry_DialReturnsAfterClosingClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, notifier.Config{MaxConcurrency: 1}, &receiver{})
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		t.Cleanup(release)
		e.net.GateDials(gate, true)
		mustNotify(t, e.client, []byte("m"))
		synctest.Wait() // the attempt's dial is held at the gate
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		wait, returned := closeAsync(ctx, e.client)
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if returned() {
			t.Error("Close returned while the late dial was still in progress")
		}
		release() // the dial now completes with a working connection
		at, err := wait()
		if at.Sub(start) != 5*time.Second {
			t.Errorf("Close returned after %v, want when the dial settled (5 s)", at.Sub(start))
		}
		wantInterrupted(t, err, context.DeadlineExceeded)
		assertClosedClean(t, e.client, e.net)
		if n := e.net.Total(); n != 1 {
			t.Errorf("%d dials completed, want the one late dial", n)
		}
		if n := len(e.recv.Requests()); n != 0 {
			t.Errorf("receiver saw %d requests, want none: the late connection is never used", n)
		}
		if interrupted, _ := failuresBy(t, e.failed.All()); len(interrupted) != 1 {
			t.Errorf("interrupted %v, want the one message", interrupted)
		}
	})
}

// LIB-T1, the F7 trade-off (spec §4.6, OQ-8): an HTTP/2 connection retired by
// GOAWAY (while idle, or with a stream still active) may keep its slot (on Go
// 1.26 until IdleConnTimeout). Requests issued meanwhile never wait past their
// attempt deadline and fail, if at all, as category 2; sockets never exceed C;
// tokens always equal connections plus dials; and the retired connection
// never delays Close: shutdown closes it directly. The slot-hold time and the
// number of failures are logged, not asserted (they differ by Go version).
func TestRetiredConnection_SlotLifetime(t *testing.T) {
	for _, C := range []int{1, 2, 4} {
		for _, active := range []bool{false, true} {
			for _, interrupted := range []bool{false, true} {
				name := fmt.Sprintf("C=%d/activeStream=%v/interrupted=%v", C, active, interrupted)
				t.Run(name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						var mode atomic.Int32 // the h2Reply for every complete request
						h := &h2Receiver{reply: func(int) h2Reply { return h2Reply(mode.Load()) }}
						const T = h2Timeout
						e := newEnvH2Raw(t, notifier.Config{MaxConcurrency: C, RequestTimeout: T, QueueCapacity: 4 * C}, h)
						// A slot is never released before its socket is closed: open
						// sockets never exceed the tokens held.
						checkTokens := func(when string) {
							conns, dials, tokens := e.client.RegistryStats()
							if tokens != conns+dials || tokens > C {
								t.Errorf("%s: registry (%d, %d, %d), want tokens = conns + dials ≤ C", when, conns, dials, tokens)
							}
							if open := e.net.Open(); open > tokens {
								t.Errorf("%s: %d sockets open but only %d tokens held: a slot was released before its socket closed", when, open, tokens)
							}
						}
						// The first connection, then its retirement.
						if active {
							mode.Store(int32(h2Hold))
						}
						mustNotify(t, e.client, []byte("first"))
						synctest.Wait()
						h.GoAway(0, 1) // stream 1 may finish; no new stream on this connection
						synctest.Wait()
						checkTokens("after GOAWAY")

						// C requests while the retired connection may hold its slot.
						mode.Store(int32(h2OK))
						issued := time.Now()
						for i := range C {
							mustNotify(t, e.client, fmt.Appendf(nil, "next-%d", i))
						}
						dialsBefore, newDialAfter := e.net.Total(), time.Duration(-1)
						for step := time.Duration(0); step < T; step += 100 * time.Millisecond {
							synctest.Wait()
							checkTokens("during the round")
							if newDialAfter < 0 && e.net.Total() > dialsBefore {
								newDialAfter = time.Since(issued) // a slot was available for a new connection
							}
							time.Sleep(100 * time.Millisecond)
						}
						synctest.Wait()
						checkTokens("after the round")
						if got, want := e.outcomes.Total(), 1+C; got != want {
							t.Errorf("%d outcomes by T after issuing, want %d: a delivery attempt waited past its deadline", got, want)
						}
						for i, at := range e.failed.Times() {
							if f := e.failed.All()[i]; string(f.Message()) != "first" && at.Sub(issued) > T {
								t.Errorf("%s failed %v after it was issued, past T = %v", f.Message(), at.Sub(issued), T)
							}
						}
						for _, f := range e.failed.All() {
							if !isCategory2(f.Cause()) {
								t.Errorf("%s: cause %v, want category 2", f.Message(), f.Cause())
							}
						}

						// Shutdown never waits for the retired connection's slot.
						var err error
						closeStart := time.Now()
						want := time.Duration(0)
						if interrupted {
							mode.Store(int32(h2Hold))
							mustNotify(t, e.client, []byte("held"))
							synctest.Wait()
							ctx, cancel := context.WithTimeout(context.Background(), time.Second)
							defer cancel()
							closeStart, want = time.Now(), time.Second
							err = e.client.Close(ctx)
						} else {
							err = e.client.Close(context.Background())
						}
						if elapsed := time.Since(closeStart); elapsed > want {
							t.Errorf("Close took %v, want at most %v: the retired connection delayed shutdown", elapsed, want)
						}
						if !interrupted && err != nil {
							t.Errorf("Close = %v, want nil", err)
						}
						assertClosedClean(t, e.client, e.net)
						if open, _ := e.net.Peaks(); open > C {
							t.Errorf("peak sockets = %d, want ≤ C = %d", open, C)
						}
						hold := "no new connection within T"
						if newDialAfter >= 0 {
							hold = fmt.Sprintf("first new connection after %v", newDialAfter)
						}
						t.Logf("%s; dials %d, failures %d of %d", hold, e.net.Total(), len(e.failed.All()), e.outcomes.Total())
					})
				})
			}
		}
	}
}

// AD1, R5: the registry adds no goroutine. No goroutine created by registry
// code exists at any sampled point during dials, deliveries and shutdown, and
// registry.go contains no go statement and does not use package time.
func TestRegistry_NoGoroutineAdded(t *testing.T) {
	t.Run("goroutine profile", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEnvHTTPS(t, notifier.Config{MaxConcurrency: 4, RequestTimeout: time.Second}, slowReceiver(50*time.Millisecond), streamLimit(1))
			var mu sync.Mutex
			var offending []string
			samples := 0
			stop := make(chan struct{})
			var wg sync.WaitGroup
			wg.Go(func() {
				for {
					for _, g := range bubbleGoroutines() {
						_, createdBy, _ := strings.Cut(g, "created by ")
						if strings.Contains(createdBy, "connRegistry") || strings.Contains(createdBy, "trackedConn") ||
							strings.Contains(createdBy, "/registry.go:") {
							mu.Lock()
							offending = append(offending, g)
							mu.Unlock()
						}
					}
					samples++
					select {
					case <-stop:
						return
					case <-time.After(10 * time.Millisecond):
					}
				}
			})
			for i := range 40 {
				mustNotify(t, e.client, fmt.Appendf(nil, "m%d", i))
			}
			time.Sleep(200 * time.Millisecond)
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			e.client.Close(ctx)
			close(stop)
			wg.Wait()
			assertClosedClean(t, e.client, e.net)
			if len(offending) > 0 {
				t.Errorf("%d goroutines created by registry code, e.g.\n%s", len(offending), offending[0])
			}
			if samples < 10 || e.net.Total() < 2 {
				t.Errorf("%d samples over %d dials; want the profile sampled throughout several dials", samples, e.net.Total())
			}
			assertNoClientGoroutines(t)
			settleReceiver() // interrupted slow handlers finish their sleep
			// Only the test's own goroutines and the in-memory receiver remain.
			for _, g := range bubbleGoroutines() {
				if !slicesContainsAny(g, testOrReceiverFrames) {
					t.Errorf("a goroutine other than the test's and the receiver's remains after Close:\n%s", g)
				}
			}
		})
	})
	t.Run("static", func(t *testing.T) {
		f, err := parser.ParseFile(token.NewFileSet(), "registry.go", nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if imp.Path.Value == `"time"` {
				t.Errorf("registry.go imports time")
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if g, ok := n.(*ast.GoStmt); ok {
				t.Errorf("registry.go has a go statement at offset %d", g.Pos())
			}
			return true
		})
	})
}

// testOrReceiverFrames mark the goroutines a bubble keeps after Close: the
// test itself and the in-memory receiver, which runs until test cleanup.
var testOrReceiverFrames = []string{
	"testing.tRunner", "testing/synctest.", "testing.(*T).Run",
	"net/http.(*Server).Serve", "net/http.(*conn).serve", "net/http.(*http2serverConn)",
	"notifier_test.runServer", "notifier_test.serveRaw", "notifier_test.(*memnet)",
}

// slicesContainsAny reports whether s contains any of subs.
func slicesContainsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
