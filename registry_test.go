package notifier

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// fakeConn is a net.Conn whose Close is counted and can be gated.
type fakeConn struct {
	net.Conn // nil: only Close is used by these tests
	closes   atomic.Int32
	closeErr error
	gate     chan struct{} // if non-nil, Close blocks until it is closed
}

func (f *fakeConn) Close() error {
	f.closes.Add(1)
	if f.gate != nil {
		<-f.gate
	}
	return f.closeErr
}

// fakeDialer hands out fakeConns and counts calls.
type fakeDialer struct {
	calls atomic.Int32
	mu    sync.Mutex
	next  func() *fakeConn
}

func (d *fakeDialer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	d.calls.Add(1)
	d.mu.Lock()
	next := d.next
	d.mu.Unlock()
	if next != nil {
		return next(), nil
	}
	return &fakeConn{}, nil
}

func mustDial(t *testing.T, dial dialFunc) net.Conn {
	t.Helper()
	c, err := dial(context.Background(), "tcp", "receiver:80")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	return c
}

func TestRegistry_RejectsDialsAfterClosing(t *testing.T) {
	t.Run("registry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newConnRegistry(2)
			d := &fakeDialer{}
			dial := r.dialContext(d.dial)
			r.shutdown(&http.Transport{})
			if _, err := dial(context.Background(), "tcp", "receiver:80"); !errors.Is(err, net.ErrClosed) {
				t.Errorf("dial after shutdown = %v, want net.ErrClosed", err)
			}
			if n := d.calls.Load(); n != 0 {
				t.Errorf("base dialer called %d times after shutdown", n)
			}
		})
	})
	t.Run("client", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			d := &fakeDialer{}
			c, err := newClient(Config{URL: "http://receiver/x", ErrorHandler: func(Failure) {}}, hooks{dialContext: d.dial})
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Close(context.Background()); err != nil {
				t.Fatal(err)
			}
			if err := c.Notify([]byte("m")); err != ErrClosed {
				t.Errorf("Notify after Close = %v, want ErrClosed", err)
			}
			synctest.Wait()
			if n := d.calls.Load(); n != 0 {
				t.Errorf("dial hook called %d times", n)
			}
		})
	})
}

func TestTrackedConn_CloseIdempotentConcurrent(t *testing.T) {
	errFixed := errors.New("fixed close error")
	r := newConnRegistry(1)
	base := &fakeConn{closeErr: errFixed}
	d := &fakeDialer{next: func() *fakeConn { return base }}
	tc := mustDial(t, r.dialContext(d.dial))

	const callers = 64
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Go(func() { errs[i] = tc.Close() })
	}
	wg.Go(func() { r.shutdown(&http.Transport{}) })
	wg.Wait()

	if n := base.closes.Load(); n != 1 {
		t.Errorf("underlying Close ran %d times, want 1", n)
	}
	for i, err := range errs {
		if !errors.Is(err, errFixed) {
			t.Fatalf("caller %d got %v, want the underlying error", i, err)
		}
	}
	if conns, dials, tokens := r.stats(); conns+dials+tokens != 0 {
		t.Errorf("registry = (%d, %d, %d), want (0, 0, 0)", conns, dials, tokens)
	}
	if err := tc.Close(); !errors.Is(err, errFixed) || base.closes.Load() != 1 {
		t.Errorf("later Close = %v (underlying closes %d), want the same error and no second close", err, base.closes.Load())
	}
}

// SD20: a slot wait observes the attempt context, although net/http's dial
// context is detached from it (context.WithoutCancel keeps values only).
func TestRegistry_SlotWaitHonoursAttemptDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const C = 2
		r := newConnRegistry(C)
		d := &fakeDialer{}
		dial := r.dialContext(d.dial)
		for range C {
			mustDial(t, dial)
		}
		attempt, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		dialCtx := context.WithoutCancel(context.WithValue(attempt, attemptCtxKey{}, attempt))

		start := time.Now()
		_, err := dial(dialCtx, "tcp", "receiver:80")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("dial = %v, want context.DeadlineExceeded", err)
		}
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("waited %v, want exactly 1s", waited)
		}
		if n := d.calls.Load(); n != C {
			t.Errorf("base dialer called %d times, want %d (never for the waiter)", n, C)
		}
		if conns, dials, tokens := r.stats(); conns != C || dials != 0 || tokens != C {
			t.Errorf("registry = (%d, %d, %d), want (%d, 0, %d)", conns, dials, tokens, C, C)
		}
	})
}

// R7, SD16: a slot is freed only after the underlying Close has returned.
func TestRegistry_SlotReleasedAfterUnderlyingClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newConnRegistry(1)
		gate := make(chan struct{})
		first := &fakeConn{gate: gate}
		d := &fakeDialer{next: func() *fakeConn { return first }}
		dial := r.dialContext(d.dial)
		tc := mustDial(t, dial)
		d.mu.Lock()
		d.next = func() *fakeConn { return &fakeConn{} }
		d.mu.Unlock()

		closed := make(chan error, 1)
		go func() { closed <- tc.Close() }() // blocks inside the underlying Close
		got := make(chan error, 1)
		go func() { _, err := dial(context.Background(), "tcp", "receiver:80"); got <- err }()
		synctest.Wait()
		select {
		case err := <-got:
			t.Fatalf("waiter got a slot (%v) while the underlying Close was still running", err)
		default:
		}
		if conns, dials, tokens := r.stats(); tokens != conns+dials || tokens != 1 {
			t.Errorf("while closing: (%d, %d, %d), want one token for the closing conn", conns, dials, tokens)
		}

		close(gate)
		synctest.Wait()
		if err := <-got; err != nil {
			t.Fatalf("waiter after release: %v", err)
		}
		if err := <-closed; err != nil {
			t.Fatalf("Close: %v", err)
		}
		if err := tc.Close(); err != nil || first.closes.Load() != 1 {
			t.Errorf("second Close = %v with %d underlying closes, want nil and 1", err, first.closes.Load())
		}
		if conns, dials, tokens := r.stats(); tokens != conns+dials || tokens != 1 {
			t.Errorf("after handoff: (%d, %d, %d), want tokens == conns + dials == 1", conns, dials, tokens)
		}
	})
}

// BenchmarkRegistry_DialClose reports the registry's own cost per entry:
// one dial and one Close through the wrapper (spec §5.11; ADR-0006 estimate
// ≤ 256 B per entry).
func BenchmarkRegistry_DialClose(b *testing.B) {
	r := newConnRegistry(1)
	conn := &fakeConn{}
	dial := r.dialContext(func(context.Context, string, string) (net.Conn, error) { return conn, nil })
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		c, err := dial(ctx, "tcp", "receiver:80")
		if err != nil {
			b.Fatal(err)
		}
		c.Close()
	}
}

// pauseAt makes every accepted invocation that reaches stage s block until
// release is closed. Set it before the invocations it should affect start.
func pauseAt(r *connRegistry, s dialStage) (release func()) {
	gate := make(chan struct{})
	r.onDialStage = func(got dialStage) {
		if got == s {
			<-gate
		}
	}
	var once sync.Once
	return func() { once.Do(func() { close(gate) }) } // idempotent: also deferred
}

func activeDialCalls(r *connRegistry) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.activeDialCalls
}

// assertDrained checks the registry holds nothing at all after shutdown and
// that a new DialContext call is refused without reaching the base dialer.
func assertDrained(t *testing.T, r *connRegistry, dial dialFunc, d *fakeDialer) {
	t.Helper()
	if conns, dials, tokens := r.stats(); conns+dials+tokens != 0 {
		t.Errorf("after shutdown: conns=%d dials=%d tokens=%d, want all zero", conns, dials, tokens)
	}
	if n := activeDialCalls(r); n != 0 {
		t.Errorf("after shutdown: activeDialCalls=%d, want 0", n)
	}
	before := d.calls.Load()
	if _, err := dial(context.Background(), "tcp", "receiver:80"); !errors.Is(err, net.ErrClosed) {
		t.Errorf("dial after shutdown = %v, want net.ErrClosed", err)
	}
	if d.calls.Load() != before || activeDialCalls(r) != 0 {
		t.Errorf("a refused dial reached the base dialer or was counted")
	}
}

// Shutdown must not return while a DialContext invocation accepted while the
// registry was open has not returned, wherever that invocation is paused.
func TestRegistry_ShutdownWaitsForAcceptedDialCalls(t *testing.T) {
	t.Run("paused before acquiring a slot", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newConnRegistry(1)
			d := &fakeDialer{}
			dial := r.dialContext(d.dial)
			release := pauseAt(r, stageAccepted)
			defer release() // a failing assertion must not leave the call paused

			dialed := make(chan error, 1)
			go func() { _, err := dial(context.Background(), "tcp", "receiver:80"); dialed <- err }()
			synctest.Wait() // accepted (closing was false), paused before acquire
			if n := activeDialCalls(r); n != 1 {
				t.Fatalf("activeDialCalls = %d, want 1", n)
			}

			shutdownDone := make(chan struct{})
			go func() { r.shutdown(&http.Transport{}); close(shutdownDone) }()
			synctest.Wait()
			select {
			case <-shutdownDone:
				t.Fatal("shutdown returned while an accepted DialContext call was still running")
			default:
			}

			release() // resumes: acquires a slot, sees closing, gives it back
			synctest.Wait()
			<-shutdownDone
			if err := <-dialed; !errors.Is(err, net.ErrClosed) {
				t.Errorf("paused dial = %v, want net.ErrClosed", err)
			}
			if n := d.calls.Load(); n != 0 {
				t.Errorf("base dialer called %d times, want 0", n)
			}
			assertDrained(t, r, dial, d)
		})
	})

	t.Run("blocked waiting for a slot", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newConnRegistry(1)
			holder := &fakeConn{}
			d := &fakeDialer{next: func() *fakeConn { return holder }}
			dial := r.dialContext(d.dial)
			mustDial(t, dial) // holds the only slot

			release := pauseAt(r, stageReturning)
			defer release()
			dialed := make(chan error, 1)
			go func() { _, err := dial(context.Background(), "tcp", "receiver:80"); dialed <- err }()
			synctest.Wait() // blocked in acquire: no free slot
			if n := activeDialCalls(r); n != 1 {
				t.Fatalf("activeDialCalls = %d, want 1", n)
			}

			shutdownDone := make(chan struct{})
			go func() { r.shutdown(&http.Transport{}); close(shutdownDone) }()
			synctest.Wait() // waiter woken by closingCh, now paused just before returning
			select {
			case <-shutdownDone:
				t.Fatal("shutdown returned while the woken slot waiter had not returned")
			default:
			}
			if holder.closes.Load() != 1 {
				t.Errorf("shutdown did not close the tracked connection")
			}

			release()
			synctest.Wait()
			<-shutdownDone
			if err := <-dialed; !errors.Is(err, net.ErrClosed) {
				t.Errorf("slot waiter = %v, want net.ErrClosed", err)
			}
			if n := d.calls.Load(); n != 1 {
				t.Errorf("base dialer called %d times, want 1 (only the holder)", n)
			}
			assertDrained(t, r, dial, d)
		})
	})
}

// A base dialer that returns neither a connection nor an error must not get a
// nil connection tracked (its later Close would panic, D14): the wrapper
// reports an error and releases the slot, as net/http itself would.
func TestRegistry_NilConnFromDialerIsAnError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newConnRegistry(1)
		dial := r.dialContext(func(context.Context, string, string) (net.Conn, error) { return nil, nil })
		c, err := dial(context.Background(), "tcp", "receiver:80")
		if c != nil || err == nil {
			t.Fatalf("dial = (%v, %v), want (nil, error)", c, err)
		}
		if conns, dials, tokens := r.stats(); conns+dials+tokens != 0 {
			t.Errorf("registry = (%d, %d, %d), want (0, 0, 0): the slot must be released", conns, dials, tokens)
		}
		r.shutdown(&http.Transport{}) // returns: nothing is tracked or held
	})
}
