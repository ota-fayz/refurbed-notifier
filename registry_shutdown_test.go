package notifier

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// pipeConn is one end of a net.Pipe whose Close is counted; its peer reads
// until EOF and records that it saw it.
type pipeConn struct {
	net.Conn
	closes  atomic.Int32
	peerEOF chan struct{}
}

func newPipeConn() *pipeConn {
	c, s := net.Pipe()
	pc := &pipeConn{Conn: c, peerEOF: make(chan struct{})}
	go func() {
		io.Copy(io.Discard, s)
		s.Close()
		close(pc.peerEOF)
	}()
	return pc
}

func (p *pipeConn) Close() error { p.closes.Add(1); return p.Conn.Close() }

// dialAsync runs dial in a goroutine and returns a channel for its result.
func dialAsync(dial dialFunc) <-chan error {
	ch := make(chan error, 1)
	go func() {
		c, err := dial(context.Background(), "tcp", "receiver:80")
		if c != nil {
			c.Close()
		}
		ch <- err
	}()
	return ch
}

func wantStats(t *testing.T, r *connRegistry, conns, dials, tokens int) {
	t.Helper()
	if c, d, k := r.stats(); c != conns || d != dials || k != tokens {
		t.Errorf("registry = (%d, %d, %d), want (%d, %d, %d)", c, d, k, conns, dials, tokens)
	}
}

// R2, R3: shutdown cancels a dial in progress whose base dialer honours its
// context; the dial fails with net.ErrClosed and the registry ends empty.
func TestRegistry_ShutdownRacesDialInProgress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newConnRegistry(2)
		var sawCancel atomic.Bool
		base := func(ctx context.Context, network, addr string) (net.Conn, error) {
			<-ctx.Done()
			sawCancel.Store(true)
			return nil, ctx.Err()
		}
		result := dialAsync(r.dialContext(base))
		synctest.Wait() // the base dialer is blocked
		wantStats(t, r, 0, 1, 1)
		r.shutdown(&http.Transport{}) // returns only once the dial has settled
		if !sawCancel.Load() {
			t.Error("the base dialer's context was not cancelled by shutdown")
		}
		if err := <-result; !errors.Is(err, net.ErrClosed) {
			t.Errorf("dial = %v, want an error matching net.ErrClosed", err)
		}
		wantStats(t, r, 0, 0, 0)
	})
}

// R2, R6: a base dialer that ignores its context returns a working
// connection after shutdown began. shutdown waits for it; the late connection
// is closed exactly once and never handed out; the dial fails with
// net.ErrClosed. (The client-level variant, through Close, is
// TestRegistry_DialReturnsAfterClosingClient in the external package.)
func TestRegistry_DialReturnsAfterClosing(t *testing.T) {
	t.Run("registry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newConnRegistry(2)
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			t.Cleanup(release) // a failed assertion must not leave the dial blocked
			late := newPipeConn()
			base := func(ctx context.Context, network, addr string) (net.Conn, error) {
				<-gate // ignores ctx
				return late, nil
			}
			var handedOut net.Conn
			result := make(chan error, 1)
			go func() {
				c, err := r.dialContext(base)(context.Background(), "tcp", "receiver:80")
				handedOut = c
				result <- err
			}()
			synctest.Wait()
			shutdownDone := make(chan struct{})
			go func() { r.shutdown(&http.Transport{}); close(shutdownDone) }()
			synctest.Wait()
			select {
			case <-shutdownDone:
				t.Error("shutdown returned while a dial was still in progress")
			default:
			}
			wantStats(t, r, 0, 1, 1)

			release()
			synctest.Wait()
			if err := <-result; !errors.Is(err, net.ErrClosed) {
				t.Errorf("dial = %v, want an error matching net.ErrClosed", err)
			}
			if handedOut != nil {
				t.Errorf("the late connection was handed out: %v", handedOut)
			}
			if n := late.closes.Load(); n != 1 {
				t.Errorf("late connection closed %d times, want exactly 1", n)
			}
			select {
			case <-late.peerEOF:
			default:
				t.Error("the late connection's peer did not see EOF")
			}
			select {
			case <-shutdownDone:
			default:
				t.Fatal("shutdown did not return after the dial settled")
			}
			wantStats(t, r, 0, 0, 0)
		})
	})
}

// SD21: shutdown wakes every dial waiting for a slot; each fails with
// net.ErrClosed without dialling, and the slots freed by closing tracked
// connections, or by CloseIdleConnections closing pooled ones, start no new
// dial, because closing came first. A waiter is
// refused the moment shutdown begins, even while its slot stays held (by a
// dial in progress that ignores its context).
func TestRegistry_ShutdownWakesSlotWaiters(t *testing.T) {
	t.Run("slots held by tracked connections", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const C, waiters = 2, 5
			r := newConnRegistry(C)
			d := &fakeDialer{}
			dial := r.dialContext(d.dial)
			var held []net.Conn
			for range C {
				held = append(held, mustDial(t, dial))
			}
			results := make([]<-chan error, waiters)
			for i := range waiters {
				results[i] = dialAsync(dial)
			}
			synctest.Wait() // all five are waiting for a slot
			wantStats(t, r, C, 0, C)
			r.shutdown(&http.Transport{})
			for i, ch := range results {
				if err := <-ch; !errors.Is(err, net.ErrClosed) {
					t.Errorf("waiter %d = %v, want an error matching net.ErrClosed", i, err)
				}
			}
			if n := d.calls.Load(); n != C {
				t.Errorf("base dialer called %d times, want only the %d before shutdown", n, C)
			}
			wantStats(t, r, 0, 0, 0)
			for i, c := range held {
				if n := c.(*trackedConn).Conn.(*fakeConn).closes.Load(); n != 1 {
					t.Errorf("held connection %d closed %d times, want 1", i, n)
				}
			}
			if _, err := dial(context.Background(), "tcp", "receiver:80"); !errors.Is(err, net.ErrClosed) || d.calls.Load() != C {
				t.Errorf("dial after shutdown = %v (base calls %d), want net.ErrClosed without dialling", err, d.calls.Load())
			}
		})
	})
	t.Run("slots freed by CloseIdleConnections", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			const C, waiters = 2, 5
			r := newConnRegistry(C)
			srv := newPipeHTTPServer(t, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				time.Sleep(10 * time.Millisecond) // overlap, so the transport opens C connections
			}))
			dial := r.dialContext(srv.dial)
			tr := &http.Transport{DialContext: dial, MaxIdleConnsPerHost: C}
			var wg sync.WaitGroup
			for range C {
				wg.Go(func() {
					resp, err := tr.RoundTrip(must(http.NewRequest(http.MethodGet, "http://receiver/", nil)))
					if err != nil {
						t.Errorf("request: %v", err)
						return
					}
					io.Copy(io.Discard, resp.Body)
					resp.Body.Close()
				})
			}
			wg.Wait()
			synctest.Wait()
			wantStats(t, r, C, 0, C) // C idle pooled connections hold every slot
			results := make([]<-chan error, waiters)
			for i := range waiters {
				results[i] = dialAsync(dial)
			}
			synctest.Wait()
			// CloseIdleConnections frees the slots one by one (each close takes
			// 1 ms); closing came first, so no woken waiter may dial.
			r.shutdown(tr)
			for i, ch := range results {
				if err := <-ch; !errors.Is(err, net.ErrClosed) {
					t.Errorf("waiter %d = %v, want net.ErrClosed", i, err)
				}
			}
			if n := srv.dials.Load(); n != C {
				t.Errorf("base dialer called %d times, want %d: a freed slot started a new dial", n, C)
			}
			wantStats(t, r, 0, 0, 0)
		})
	})
	t.Run("woken while the slot stays held", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			r := newConnRegistry(1)
			gate := make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			t.Cleanup(release)
			var calls atomic.Int32
			base := func(ctx context.Context, network, addr string) (net.Conn, error) {
				if calls.Add(1) == 1 {
					<-gate // the first dial ignores its context and keeps the only slot
				}
				return newPipeConn(), nil
			}
			dial := r.dialContext(base)
			holder := dialAsync(dial)
			synctest.Wait()
			waiter := dialAsync(dial)
			synctest.Wait() // waiting for the only slot
			wantStats(t, r, 0, 1, 1)
			shutdownDone := make(chan struct{})
			go func() { r.shutdown(&http.Transport{}); close(shutdownDone) }()
			synctest.Wait()
			select {
			case err := <-waiter:
				if !errors.Is(err, net.ErrClosed) {
					t.Errorf("waiter = %v, want net.ErrClosed", err)
				}
			default:
				t.Error("the slot waiter was not refused when shutdown began; it waits for the held slot")
			}
			release()
			if err := <-holder; !errors.Is(err, net.ErrClosed) {
				t.Errorf("late dial = %v, want net.ErrClosed", err)
			}
			<-shutdownDone
			if n := calls.Load(); n != 1 {
				t.Errorf("base dialer called %d times, want 1 (the waiter never dials)", n)
			}
			wantStats(t, r, 0, 0, 0)
		})
	})
}

// pipeHTTPServer serves HTTP over in-memory pipes; dial is a base dialer
// connecting to it, and counts its calls.
type pipeHTTPServer struct {
	conns chan net.Conn
	done  chan struct{}
	dials atomic.Int32
}

func newPipeHTTPServer(t *testing.T, h http.Handler) *pipeHTTPServer {
	s := &pipeHTTPServer{conns: make(chan net.Conn), done: make(chan struct{})}
	srv := &http.Server{Handler: h}
	served := make(chan struct{})
	go func() { srv.Serve(s); close(served) }()
	t.Cleanup(func() { srv.Close(); <-served })
	return s
}

func (s *pipeHTTPServer) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	s.dials.Add(1)
	c, srvEnd := net.Pipe()
	select {
	case s.conns <- srvEnd:
		return slowCloseConn{c}, nil
	case <-s.done:
		return nil, net.ErrClosed
	}
}

// slowCloseConn takes 1 ms of fake time to close, so while one pooled
// connection is closing, a dial woken by an earlier freed slot gets to run.
type slowCloseConn struct{ net.Conn }

func (c slowCloseConn) Close() error {
	time.Sleep(time.Millisecond)
	return c.Conn.Close()
}

// Accept, Close and Addr make pipeHTTPServer a net.Listener.
func (s *pipeHTTPServer) Accept() (net.Conn, error) {
	select {
	case c := <-s.conns:
		return c, nil
	case <-s.done:
		return nil, net.ErrClosed
	}
}

func (s *pipeHTTPServer) Close() error {
	select {
	case <-s.done:
	default:
		close(s.done)
	}
	return nil
}

func (s *pipeHTTPServer) Addr() net.Addr { return &net.TCPAddr{} }

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
