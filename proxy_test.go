package notifier_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// proxyCase is one proxy path of TestClose_ProxyPaths.
type proxyCase struct {
	name      string
	env       map[string]string // proxy variables for the child process
	url       string            // the client URL; its host is the proxied receiver
	proxyAddr string            // the only address the dial hook may see
	socks     bool              // a SOCKS5 proxy; otherwise HTTP (forward and CONNECT)
	h2        bool              // the TLS target offers h2; otherwise http/1.1 only
	wantProto string
}

var proxyCases = []proxyCase{
	{"http-forward", map[string]string{"HTTP_PROXY": "http://proxy.test:3128"},
		"http://receiver.test/notify", "proxy.test:3128", false, false, "HTTP/1.1"},
	{"connect-h2", map[string]string{"HTTPS_PROXY": "http://proxy.test:3128"},
		"https://receiver.test/notify", "proxy.test:3128", false, true, "HTTP/2.0"},
	{"connect-http1.1", map[string]string{"HTTPS_PROXY": "http://proxy.test:3128"},
		"https://receiver.test/notify", "proxy.test:3128", false, false, "HTTP/1.1"},
	{"socks5-http", map[string]string{"HTTP_PROXY": "socks5://proxy.test:1080"},
		"http://receiver.test/notify", "proxy.test:1080", true, false, "HTTP/1.1"},
	{"socks5-https", map[string]string{"HTTPS_PROXY": "socks5://proxy.test:1080"},
		"https://receiver.test/notify", "proxy.test:1080", true, true, "HTTP/2.0"},
}

const proxyChildEnv = "NOTIFIER_PROXY_CHILD"

// LIB-T1, AD5 H3: through an HTTP forward proxy, HTTP CONNECT (to h2 and to
// http/1.1 targets) and SOCKS5 (to http and https targets), a message is
// delivered, the dial hook sees only the proxy's address, an attempt is
// interrupted, and after Close no connection or registry entry remains.
// ProxyFromEnvironment reads the environment once per process (SD17), so
// each case runs in a re-executed child with its own proxy variables.
func TestClose_ProxyPaths(t *testing.T) {
	if name := os.Getenv(proxyChildEnv); name != "" {
		for _, pc := range proxyCases {
			if pc.name == name {
				proxyChild(t, pc)
				return
			}
		}
		t.Fatalf("unknown proxy case %q", name)
	}
	for _, pc := range proxyCases {
		t.Run(pc.name, func(t *testing.T) {
			env := []string{proxyChildEnv + "=" + pc.name, "NO_PROXY="}
			for k, v := range pc.env {
				env = append(env, k+"="+v)
			}
			cmd := reexecTest(context.Background(), "TestClose_ProxyPaths", env...)
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "--- PASS: TestClose_ProxyPaths") {
				t.Errorf("child %s: %v\n%s", pc.name, err, out)
			}
		})
	}
}

// reexecTest builds a command that re-executes this test binary to run only
// the named test, with the inherited environment minus every proxy variable,
// plus env (each "KEY=value").
func reexecTest(ctx context.Context, name string, env ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+name+"$", "-test.count=1", "-test.v")
	cmd.Env = append(withoutProxyVars(os.Environ()), env...)
	return cmd
}

// withoutProxyVars drops every inherited proxy variable, in either case, and
// REQUEST_METHOD (under CGI, ProxyFromEnvironment ignores HTTP_PROXY).
func withoutProxyVars(env []string) []string {
	var out []string
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "REQUEST_METHOD", proxyChildEnv:
			continue
		}
		out = append(out, kv)
	}
	return out
}

// proxyChild runs one case inside the child process.
func proxyChild(t *testing.T, pc proxyCase) {
	synctest.Test(t, func(t *testing.T) {
		recv := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(bodyOf(r), "hang") {
				<-r.Context().Done()
				panic(http.ErrAbortHandler)
			}
		}}
		receiverNet := newMemnet() // the proxies connect here
		cert, roots := testCert(t)
		if strings.HasPrefix(pc.url, "https:") {
			var cfg func(*http.Server)
			if !pc.h2 {
				cfg = http1OnlyTLS
			}
			serveTLS(t, receiverNet, recv, cert, cfg)
		} else {
			serve(t, receiverNet, recv)
		}
		e := buildEnv(t, notifier.Config{URL: pc.url, MaxConcurrency: 2, RequestTimeout: time.Minute},
			notifier.Hooks{TLSClientConfig: &tls.Config{RootCAs: roots}},
			func(proxy *memnet) {
				if pc.socks {
					serveSOCKS5(t, proxy, receiverNet)
				} else {
					serveHTTPProxy(t, proxy, receiverNet)
				}
			})
		e.recv = recv

		mustNotify(t, e.client, []byte("delivered"))
		synctest.Wait()
		if d := e.outcomes.Count(notifier.OutcomeDelivered); d != 1 {
			t.Errorf("delivered %d, want 1 (failures %v)", d, e.failed.All())
		}
		mustNotify(t, e.client, []byte("hang"))
		synctest.Wait()
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		err := e.client.Close(ctx)
		assertClosedClean(t, e.client, e.net)
		wantInterrupted(t, err, context.DeadlineExceeded)
		interrupted, _ := failuresBy(t, e.failed.All())
		if len(interrupted) != 1 {
			t.Errorf("interrupted %v, want the held message", interrupted)
		}
		reqs := recv.Requests()
		if len(reqs) != 2 || string(reqs[0].Body) != "delivered" {
			t.Errorf("receiver saw %d requests, want the delivered and the held message", len(reqs))
		}
		for _, r := range reqs {
			if r.Proto != pc.wantProto {
				t.Errorf("request over %s, want %s", r.Proto, pc.wantProto)
			}
		}
		for _, a := range e.net.Addrs() {
			if a != pc.proxyAddr {
				t.Errorf("the dial hook saw %q, want only the proxy %q", a, pc.proxyAddr)
			}
		}
		if len(e.net.Addrs()) == 0 {
			t.Error("no dial reached the proxy")
		}
		time.Sleep(time.Second) // let the proxy's relays finish
		assertNoClientGoroutines(t)
	})
}

// splice relays bytes both ways until either side ends, then closes both.
func splice(a, b net.Conn) {
	var once sync.Once
	closeBoth := func() { once.Do(func() { a.Close(); b.Close() }) }
	var wg sync.WaitGroup
	wg.Go(func() { io.Copy(a, b); closeBoth() })
	wg.Go(func() { io.Copy(b, a); closeBoth() })
	wg.Wait()
}

// serveHTTPProxy runs an HTTP proxy on proxy: CONNECT tunnels and
// absolute-URI forwarding, both to the receiver on receiverNet.
func serveHTTPProxy(t *testing.T, proxy, receiverNet *memnet) {
	upstream := &http.Transport{DialContext: receiverNet.DialContext, DisableKeepAlives: true}
	t.Cleanup(upstream.CloseIdleConnections)
	serve(t, proxy, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodConnect {
			up, err := receiverNet.DialContext(r.Context(), "tcp", r.Host)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			w.WriteHeader(http.StatusOK)
			down, buf, err := http.NewResponseController(w).Hijack()
			if err != nil {
				up.Close()
				return
			}
			if n := buf.Reader.Buffered(); n > 0 { // bytes the client sent after CONNECT
				b, _ := buf.Reader.Peek(n)
				up.Write(b)
			}
			splice(down, up)
			return
		}
		out := r.Clone(r.Context())
		out.RequestURI = ""
		resp, err := upstream.RoundTrip(out)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	}))
}

// serveSOCKS5 runs a SOCKS5 proxy (RFC 1928, no authentication, CONNECT
// only) on proxy, connecting to the receiver on receiverNet.
func serveSOCKS5(t *testing.T, proxy, receiverNet *memnet) {
	serveRaw(t, proxy, func(c net.Conn) {
		defer c.Close()
		r := bufio.NewReader(c)
		addr, err := socks5Handshake(r, c)
		if err != nil {
			return
		}
		up, err := receiverNet.DialContext(context.Background(), "tcp", addr)
		if err != nil {
			c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0}) // connection refused
			return
		}
		if _, err := c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
			up.Close()
			return
		}
		if n := r.Buffered(); n > 0 {
			b, _ := r.Peek(n)
			up.Write(b)
		}
		splice(c, up)
	})
}

// socks5Handshake reads the greeting and a CONNECT request, answers the
// greeting, and returns the requested host:port.
func socks5Handshake(r *bufio.Reader, w io.Writer) (string, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil || hdr[0] != 5 {
		return "", errors.New("socks5: bad greeting")
	}
	if _, err := io.ReadFull(r, make([]byte, hdr[1])); err != nil {
		return "", err
	}
	if _, err := w.Write([]byte{5, 0}); err != nil { // no authentication
		return "", err
	}
	var req [4]byte
	if _, err := io.ReadFull(r, req[:]); err != nil || req[0] != 5 || req[1] != 1 {
		return "", errors.New("socks5: not a CONNECT request")
	}
	var host string
	switch req[3] {
	case 3: // domain name
		n, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		name := make([]byte, n)
		if _, err := io.ReadFull(r, name); err != nil {
			return "", err
		}
		host = string(name)
	case 1: // IPv4
		ip := make([]byte, 4)
		if _, err := io.ReadFull(r, ip); err != nil {
			return "", err
		}
		host = net.IP(ip).String()
	default:
		return "", fmt.Errorf("socks5: address type %d", req[3])
	}
	var port [2]byte
	if _, err := io.ReadFull(r, port[:]); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, fmt.Sprint(binary.BigEndian.Uint16(port[:]))), nil
}
