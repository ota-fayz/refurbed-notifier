package notifier_test

// In-memory receiver harness (spec §5.3). Every connection the client dials
// through the dialContext hook is one end of a net.Pipe; the other end is
// handed to an in-memory listener served by an http.Server or by a raw
// script. Everything runs inside a testing/synctest bubble.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

const testURL = "http://localhost/notify"

// memnet is an in-memory network and listener.
type memnet struct {
	mu                sync.Mutex
	open, peak, total int
	dialing           int // DialContext calls in progress
	peakCombined      int // max of open + dialing
	addrs             []string
	refuse            bool            // scripted: dials fail with ECONNREFUSED
	dialGate          <-chan struct{} // scripted: dials wait for it to close
	gateIgnoresCtx    bool            // the gated wait ignores the dial context
	dialled           []*memConn      // client ends, in dial order
	conns             chan net.Conn
	done              chan struct{}
	closeOnce         sync.Once
}

func newMemnet() *memnet {
	return &memnet{conns: make(chan net.Conn), done: make(chan struct{})}
}

// DialContext is installed as the client's dialContext hook.
func (m *memnet) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	m.mu.Lock()
	refuse, gate, ignoreCtx := m.refuse, m.dialGate, m.gateIgnoresCtx
	m.dialing++
	m.peakCombined = max(m.peakCombined, m.open+m.dialing)
	m.mu.Unlock()
	failed := func(err error) (net.Conn, error) {
		m.mu.Lock()
		m.dialing--
		m.mu.Unlock()
		return nil, err
	}
	if refuse {
		return failed(&net.OpError{Op: "dial", Net: network, Err: syscall.ECONNREFUSED})
	}
	if gate != nil {
		if ignoreCtx {
			<-gate
		} else {
			select {
			case <-gate:
			case <-ctx.Done():
				return failed(ctx.Err())
			}
		}
	}
	c, s := net.Pipe()
	ctxDone := ctx.Done()
	if gate != nil && ignoreCtx {
		ctxDone = nil // an uncancellable dialer: it completes whatever its context
	}
	select {
	case m.conns <- s:
	case <-m.done:
		c.Close()
		s.Close()
		return failed(errors.New("memnet: closed"))
	case <-ctxDone:
		c.Close()
		s.Close()
		return failed(ctx.Err())
	}
	m.mu.Lock()
	m.dialing-- // the dial becomes an open socket in one step
	m.open++
	m.total++
	m.peak = max(m.peak, m.open)
	m.peakCombined = max(m.peakCombined, m.open+m.dialing)
	m.addrs = append(m.addrs, addr)
	mc := &memConn{Conn: c, m: m}
	m.dialled = append(m.dialled, mc)
	m.mu.Unlock()
	return mc, nil
}

// FailNextWrite makes the next Write on the i-th dialled client connection
// (0-based) fail without writing a byte (spec §5.3: "a connection's next
// Write can be made to fail with 0 bytes written").
func (m *memnet) FailNextWrite(i int) { m.mu.Lock(); m.dialled[i].failNext = true; m.mu.Unlock() }

// GateDials makes every later dial wait until gate is closed, either
// honouring the dial context or ignoring it throughout (a dialer that cannot
// be cancelled: it then connects even if its context has ended).
func (m *memnet) GateDials(gate <-chan struct{}, ignoreCtx bool) {
	m.mu.Lock()
	m.dialGate, m.gateIgnoresCtx = gate, ignoreCtx
	m.mu.Unlock()
}

// Refuse scripts every later dial to fail as "connection refused".
func (m *memnet) Refuse(on bool) { m.mu.Lock(); m.refuse = on; m.mu.Unlock() }

func (m *memnet) Open() int { m.mu.Lock(); defer m.mu.Unlock(); return m.open }

// Peaks returns the highest number of open connections, and the highest
// number of open connections plus dials in progress, seen so far.
func (m *memnet) Peaks() (open, combined int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.peak, m.peakCombined
}
func (m *memnet) Total() int { m.mu.Lock(); defer m.mu.Unlock(); return m.total }
func (m *memnet) Addrs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.addrs)
}

func (m *memnet) Accept() (net.Conn, error) {
	select {
	case c := <-m.conns:
		return c, nil
	case <-m.done:
		return nil, net.ErrClosed
	}
}
func (m *memnet) Close() error   { m.closeOnce.Do(func() { close(m.done) }); return nil }
func (m *memnet) Addr() net.Addr { return memAddr{} }

type memAddr struct{}

func (memAddr) Network() string { return "memnet" }
func (memAddr) String() string  { return "localhost:0" }

type memConn struct {
	net.Conn
	m          *memnet
	once       sync.Once
	failNext   bool // guarded by m.mu
	resetReads bool // guarded by m.mu
}

// ResetReads makes every later Read on the i-th dialled client connection
// fail with ECONNRESET, a non-EOF read error (net.Pipe has no TCP reset).
func (m *memnet) ResetReads(i int) { m.mu.Lock(); m.dialled[i].resetReads = true; m.mu.Unlock() }

func (c *memConn) Read(p []byte) (int, error) {
	c.m.mu.Lock()
	reset := c.resetReads
	c.m.mu.Unlock()
	if reset {
		return 0, &net.OpError{Op: "read", Net: "pipe", Err: syscall.ECONNRESET}
	}
	return c.Conn.Read(p)
}

func (c *memConn) Write(p []byte) (int, error) {
	c.m.mu.Lock()
	fail := c.failNext
	c.failNext = false
	c.m.mu.Unlock()
	if fail {
		return 0, errors.New("memnet: injected write failure (0 bytes written)")
	}
	return c.Conn.Write(p)
}

func (c *memConn) Close() error {
	c.once.Do(func() {
		c.m.mu.Lock()
		c.m.open--
		c.m.mu.Unlock()
	})
	return c.Conn.Close()
}

// recorded is one request as the receiver saw it.
type recorded struct {
	Method, RequestURI, Host string
	Proto                    string // "HTTP/1.1" or "HTTP/2.0"
	Header                   http.Header
	Body                     []byte
}

// receiver is an http.Server on a memnet that records every request and
// tracks how many are in flight at once.
type receiver struct {
	mu          sync.Mutex
	reqs        []recorded
	inFlight    int
	maxInFlight int
	respond     func(w http.ResponseWriter, r *http.Request) // nil: 200, empty body
}

func (rv *receiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)                // harness rule 2: consume the body first
	r.Body = io.NopCloser(bytes.NewReader(body)) // respond may read it again
	rv.mu.Lock()
	rv.reqs = append(rv.reqs, recorded{r.Method, r.RequestURI, r.Host, r.Proto, r.Header.Clone(), body})
	rv.inFlight++
	rv.maxInFlight = max(rv.maxInFlight, rv.inFlight)
	respond := rv.respond
	rv.mu.Unlock()
	defer func() {
		rv.mu.Lock()
		rv.inFlight--
		rv.mu.Unlock()
	}()
	if respond != nil {
		respond(w, r)
	}
}

func (rv *receiver) Requests() []recorded {
	rv.mu.Lock()
	defer rv.mu.Unlock()
	return slices.Clone(rv.reqs)
}

func (rv *receiver) MaxInFlight() int { rv.mu.Lock(); defer rv.mu.Unlock(); return rv.maxInFlight }

// serve runs h on m until the test ends.
func serve(t *testing.T, m *memnet, h http.Handler) {
	t.Helper()
	runServer(t, m, &http.Server{Handler: h}, false)
}

// newEnvHTTP is newEnv with options for the in-memory HTTP/1 server.
func newEnvHTTP(t *testing.T, cfg notifier.Config, recv *receiver, srvConfig func(*http.Server)) *env {
	t.Helper()
	e := newEnvWith(t, cfg, func(m *memnet) {
		srv := &http.Server{Handler: recv}
		if srvConfig != nil {
			srvConfig(srv)
		}
		runServer(t, m, srv, false)
	})
	e.recv = recv
	return e
}

// runServer serves srv on m (over TLS when tlsOn; srv.TLSConfig must then be
// complete) until the test ends.
func runServer(t *testing.T, m *memnet, srv *http.Server, tlsOn bool) {
	t.Helper()
	errc := make(chan error, 1)
	go func() {
		if tlsOn {
			errc <- srv.ServeTLS(m, "", "")
			return
		}
		errc <- srv.Serve(m)
	}()
	t.Cleanup(func() {
		srv.Close()
		m.Close()
		if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("Serve returned %v", err)
		}
	})
}

// outcomes counts terminal outcomes through the onOutcome hook.
type outcomes struct {
	mu sync.Mutex
	n  map[notifier.Outcome]int
}

func (o *outcomes) record(k notifier.Outcome) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.n == nil {
		o.n = map[notifier.Outcome]int{}
	}
	o.n[k]++
}

func (o *outcomes) Count(k notifier.Outcome) int { o.mu.Lock(); defer o.mu.Unlock(); return o.n[k] }

// Total is the number of terminal outcomes of every kind.
func (o *outcomes) Total() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	total := 0
	for _, n := range o.n {
		total += n
	}
	return total
}

// failures collects handler calls.
type failures struct {
	mu sync.Mutex
	fs []notifier.Failure
	at []time.Time // fake time of each handler call
}

func (f *failures) handle(x notifier.Failure) {
	f.mu.Lock()
	f.fs = append(f.fs, x)
	f.at = append(f.at, time.Now())
	f.mu.Unlock()
}

// Times returns when each handler call happened, in call order.
func (f *failures) Times() []time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.at)
}
func (f *failures) All() []notifier.Failure {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.fs)
}

// env is a client wired to an in-memory receiver.
type env struct {
	net      *memnet
	recv     *receiver // nil when a raw receiver serves net
	client   *notifier.Client
	outcomes *outcomes
	failed   *failures // handler calls
}

// newEnv builds a client on a memnet served by recv through an http.Server.
// cfg.URL and cfg.ErrorHandler default to testURL and a recording handler.
func newEnv(t *testing.T, cfg notifier.Config, recv *receiver) *env {
	t.Helper()
	e := newEnvWith(t, cfg, func(m *memnet) { serve(t, m, recv) })
	e.recv = recv
	return e
}

// newEnvWith is newEnv with any receiver: serveFn starts it on the memnet.
func newEnvWith(t *testing.T, cfg notifier.Config, serveFn func(*memnet)) *env {
	t.Helper()
	if cfg.URL == "" {
		cfg.URL = testURL
	}
	return buildEnv(t, cfg, notifier.Hooks{}, serveFn)
}

// buildEnv wires a client to a new memnet served by serveFn. hooks may set
// TLSClientConfig; DialContext and OnOutcome are always the env's own.
func buildEnv(t *testing.T, cfg notifier.Config, hooks notifier.Hooks, serveFn func(*memnet)) *env {
	t.Helper()
	e := &env{net: newMemnet(), outcomes: &outcomes{}, failed: &failures{}}
	serveFn(e.net)
	if cfg.ErrorHandler == nil {
		cfg.ErrorHandler = e.failed.handle
	}
	hooks.DialContext, hooks.OnOutcome = e.net.DialContext, e.outcomes.record
	c, err := notifier.NewWithHooks(cfg, hooks)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	e.client = c
	return e
}

// closeClient closes the client with a non-expiring context, expects nil,
// and asserts that nothing survives.
func (e *env) closeClient(t *testing.T) {
	t.Helper()
	if err := e.client.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	assertClosedClean(t, e.client, e.net)
}

// assertClosedClean is called right after Close returns (spec §5.11): the
// registry holds nothing and no in-memory connection is open.
func assertClosedClean(t *testing.T, c *notifier.Client, m *memnet) {
	t.Helper()
	if conns, dials, tokens := c.RegistryStats(); conns+dials+tokens != 0 {
		t.Errorf("registry after Close = (%d, %d, %d), want (0, 0, 0)", conns, dials, tokens)
	}
	if open := m.Open(); open != 0 {
		t.Errorf("open connections after Close = %d, want 0", open)
	}
}

// onlyRequest returns the single request the receiver saw.
func onlyRequest(t *testing.T, e *env) recorded {
	t.Helper()
	reqs := e.recv.Requests()
	if len(reqs) != 1 {
		t.Fatalf("receiver saw %d requests, want 1", len(reqs))
	}
	return reqs[0]
}

func mustNotify(t *testing.T, c *notifier.Client, msg []byte) {
	t.Helper()
	if err := c.Notify(msg); err != nil {
		t.Fatalf("Notify: %v", err)
	}
}

// serveRaw runs script on every connection the client opens to m, each in
// its own goroutine, until the test ends. script owns and must close c.
func serveRaw(t *testing.T, m *memnet, script func(c net.Conn)) {
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			c, err := m.Accept()
			if err != nil {
				return
			}
			wg.Go(func() { script(c) })
		}
	})
	t.Cleanup(func() { m.Close(); wg.Wait() })
}

// writeThenClose writes response on a raw connection and closes it. It keeps
// reading c in a separate goroutine meanwhile (harness rule 4: net.Pipe is
// unbuffered, so a raw receiver must never stop reading while it writes).
func writeThenClose(c net.Conn, response string) {
	drained := make(chan struct{})
	go func() { io.Copy(io.Discard, c); close(drained) }()
	io.WriteString(c, response)
	c.Close()
	<-drained
}

// bodyOf returns the request body inside a receiver's respond function
// (ServeHTTP re-attaches the body it already read).
func bodyOf(r *http.Request) string { b, _ := io.ReadAll(r.Body); return string(b) }

// always500 answers every request with 500.
func always500() *receiver {
	return &receiver{respond: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) }}
}

// failureMessages returns the handler payloads, sorted (no ordering contract).
func failureMessages(fs []notifier.Failure) []string {
	var out []string
	for _, f := range fs {
		out = append(out, string(f.Message()))
	}
	slices.Sort(out)
	return out
}

// requestBodies returns the bodies the receiver saw, sorted.
func requestBodies(reqs []recorded) []string {
	var out []string
	for _, r := range reqs {
		out = append(out, string(r.Body))
	}
	slices.Sort(out)
	return out
}

// isCategory2 reports whether a cause is a *TransportError (category 2) and
// not a *HTTPStatusError (category 1), per the §4.2 matching contract.
func isCategory2(cause error) bool {
	var te *notifier.TransportError
	var se *notifier.HTTPStatusError
	return errors.As(cause, &te) && !errors.As(cause, &se)
}

// serveScripted reads one complete request per connection, then runs script
// to write the response while a goroutine keeps reading (harness rule 4).
// clientGone is closed once the client closes its end; the connection is
// closed when script returns. Writes may fail once the client stops reading.
func serveScripted(t *testing.T, m *memnet, script func(w io.Writer, clientGone <-chan struct{})) {
	serveRaw(t, m, func(c net.Conn) {
		defer c.Close()
		br := bufio.NewReader(c)
		req, err := http.ReadRequest(br)
		if err != nil {
			return
		}
		io.Copy(io.Discard, req.Body)
		clientGone := make(chan struct{})
		go func() { io.Copy(io.Discard, br); close(clientGone) }()
		script(c, clientGone)
		c.Close()
		<-clientGone // like writeThenClose: the reader never outlives the script
	})
}

// errorChainTexts returns Error() of err and of everything it wraps.
func errorChainTexts(err error) []string {
	var out []string
	var walk func(error)
	walk = func(e error) {
		if e == nil {
			return
		}
		out = append(out, e.Error())
		switch u := e.(type) {
		case interface{ Unwrap() []error }:
			for _, x := range u.Unwrap() {
				walk(x)
			}
		case interface{ Unwrap() error }:
			walk(u.Unwrap())
		}
	}
	walk(err)
	return out
}

// receiverBehaviour is how a test receiver handles a request.
type receiverBehaviour string

const (
	fast             receiverBehaviour = "fast"               // answers at once
	slow             receiverBehaviour = "slow"               // answers after 50 ms
	hanging          receiverBehaviour = "hanging"            // never answers; the attempt ends at T
	closePerResponse receiverBehaviour = "close-per-response" // answers, then retires the connection (HTTP/1 closes it; HTTP/2 sends GOAWAY)
)

// behaving returns a receiver with that behaviour. The receiver records
// every request it processes (bodies, in arrival order).
func behaving(b receiverBehaviour) *receiver {
	if b == slow {
		return slowReceiver(50 * time.Millisecond)
	}
	return &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
		switch b {
		case hanging:
			<-r.Context().Done()
			panic(http.ErrAbortHandler) // harness rule 5
		case closePerResponse:
			w.Header().Set("Connection", "close")
		}
	}}
}

// goroutineStacks returns every goroutine's stack from the goroutine profile.
func goroutineStacks() []string {
	var b bytes.Buffer
	pprof.Lookup("goroutine").WriteTo(&b, 2)
	return strings.Split(b.String(), "\n\n")
}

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

func slowReceiver(d time.Duration) *receiver {
	return &receiver{respond: func(w http.ResponseWriter, r *http.Request) { time.Sleep(d) }}
}

// blockingHandler is an ErrorHandler that blocks until releaseAll and
// tracks how many invocations run at once. Its handle method gives the
// goroutine-profile check an exact frame name to look for.
type blockingHandler struct {
	mu                  sync.Mutex
	active, peak, calls int
	release             chan struct{}
	once                sync.Once
}

func newBlockingHandler() *blockingHandler { return &blockingHandler{release: make(chan struct{})} }

func (h *blockingHandler) handle(notifier.Failure) {
	h.mu.Lock()
	h.active++
	h.calls++
	h.peak = max(h.peak, h.active)
	h.mu.Unlock()
	<-h.release
	h.mu.Lock()
	h.active--
	h.mu.Unlock()
}

func (h *blockingHandler) releaseAll() { h.once.Do(func() { close(h.release) }) }

func (h *blockingHandler) stats() (active, peak, calls int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.active, h.peak, h.calls
}

// bubbleGoroutines returns the stacks of this synctest bubble's goroutines.
func bubbleGoroutines() []string {
	var out []string
	for _, g := range goroutineStacks() {
		if header, _, _ := strings.Cut(g, "\n"); strings.Contains(header, "synctest bubble") {
			out = append(out, g)
		}
	}
	return out
}

// clientFrames are frames that only a live client connection or the library
// itself runs.
var clientFrames = []string{
	"net/http.(*persistConn)",
	"net/http.(*http2ClientConn)",
	"net/http.(*http2clientConnReadLoop)",
	"net/http.(*Transport).dialConn",
	"github.com/ota-fayz/refurbed-notifier.(",
}

// assertNoClientGoroutines checks, after synctest.Wait, that no goroutine of
// the bubble still runs client-connection or library code.
func assertNoClientGoroutines(t *testing.T) {
	t.Helper()
	synctest.Wait()
	for _, g := range bubbleGoroutines() {
		for _, f := range clientFrames {
			if strings.Contains(g, f) {
				t.Errorf("a goroutine still runs %s after Close:\n%s", f, g)
				break
			}
		}
	}
}
