package notifier_test

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// LIB-F4: every request uses POST; the tracer bullet end to end.
func TestDelivery_MethodPOST(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, notifier.Config{}, &receiver{})
		mustNotify(t, e.client, []byte("hello"))
		e.closeClient(t)

		r := onlyRequest(t, e)
		if r.Method != "POST" {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if string(r.Body) != "hello" {
			t.Errorf("body = %q, want %q", r.Body, "hello")
		}
		if got := e.outcomes.Count(notifier.OutcomeDelivered); got != 1 {
			t.Errorf("delivered outcomes = %d, want 1", got)
		}
		if fs := e.failed.All(); len(fs) != 0 {
			t.Errorf("handler called %d times for a delivered message", len(fs))
		}
	})
}

// LIB-F2: the request line carries the configured path and query, the Host
// header the configured host, and never the userinfo (SD12).
func TestDelivery_TargetsConfiguredURL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		cfg := notifier.Config{URL: "http://alice:s3cret@localhost/hooks/in?token=q1&x=%20y"}
		e := newEnv(t, cfg, &receiver{})
		mustNotify(t, e.client, []byte("m"))
		e.closeClient(t)

		r := onlyRequest(t, e)
		if r.RequestURI != "/hooks/in?token=q1&x=%20y" {
			t.Errorf("Request-URI = %q, want %q", r.RequestURI, "/hooks/in?token=q1&x=%20y")
		}
		if r.Host != "localhost" {
			t.Errorf("Host = %q, want localhost", r.Host)
		}
		if strings.Contains(r.RequestURI, "alice") || strings.Contains(r.RequestURI, "@") {
			t.Errorf("request line contains userinfo: %q", r.RequestURI)
		}
		if got := r.Header.Get("Authorization"); got != "Basic YWxpY2U6czNjcmV0" {
			t.Errorf("Authorization = %q, want the Basic value for alice:s3cret", got)
		}
		if addrs := e.net.Addrs(); len(addrs) != 1 || addrs[0] != "localhost:80" {
			t.Errorf("dialled %v, want [localhost:80]", addrs)
		}
	})
}

// LIB-F2: a 3xx is a category-1 failure with its exact code, whatever its
// Location; the client never requests or dials the Location.
func TestRedirect_NeverFollowed(t *testing.T) {
	locations := map[string]string{
		"absolute":  "http://elsewhere.example/target",
		"relative":  "/target",
		"malformed": "http://[::1",
		"badescape": "%zz",
		"absent":    "",
	}
	for _, code := range []int{301, 302, 303, 307, 308} {
		for name, loc := range locations {
			t.Run(fmt.Sprintf("%d/%s", code, name), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					rv := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
						if loc != "" {
							w.Header().Set("Location", loc)
						}
						w.WriteHeader(code)
						io.WriteString(w, "moved")
					}}
					e := newEnv(t, notifier.Config{}, rv)
					mustNotify(t, e.client, []byte("m"))
					e.closeClient(t)

					if r := onlyRequest(t, e); r.RequestURI != "/notify" {
						t.Fatalf("receiver saw a request to %q, want /notify", r.RequestURI)
					}
					if addrs := e.net.Addrs(); len(addrs) != 1 || addrs[0] != "localhost:80" {
						t.Errorf("dialled %v, want only localhost:80", addrs)
					}
					fs := e.failed.All()
					var se *notifier.HTTPStatusError
					if len(fs) != 1 || !errors.As(fs[0].Cause(), &se) || se.StatusCode != code {
						t.Fatalf("handler got %v, want one *HTTPStatusError{%d}", fs, code)
					}
				})
			})
		}
	}
}

// LIB-F5: the body is the raw message, byte for byte (D10).
func TestDelivery_RawBody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		msgs := [][]byte{
			{0xff, 0xfe, 0x80, 0xc3, 0x28}, // not UTF-8
			[]byte("line one\r\nline two\r\n"),
			{0x00, 'a', 0x00},
			{},
		}
		e := newEnv(t, notifier.Config{}, &receiver{})
		for _, m := range msgs {
			mustNotify(t, e.client, m)
		}
		e.closeClient(t)

		var got, want []string
		for _, r := range e.recv.Requests() {
			got = append(got, string(r.Body))
		}
		for _, m := range msgs {
			want = append(want, string(m))
		}
		slices.Sort(got) // no ordering contract (LIB-O1)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("bodies = %q, want %q", got, want)
		}
	})
}

// LIB-P1: overwriting the caller's slice after Notify returns changes neither
// the body sent nor the payload the handler gets.
func TestSnapshot_CallerMutation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rv := &receiver{respond: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError) // so the handler sees the payload
		}}
		e := newEnv(t, notifier.Config{}, rv)
		buf := []byte("original")
		mustNotify(t, e.client, buf)
		copy(buf, "XXXXXXXX") // before any worker could have run
		e.closeClient(t)

		if r := onlyRequest(t, e); string(r.Body) != "original" {
			t.Fatalf("receiver body %q, want %q", r.Body, "original")
		}
		fs := e.failed.All()
		if len(fs) != 1 || !bytes.Equal(fs[0].Message(), []byte("original")) {
			t.Fatalf("handler payloads %v, want one %q", fs, "original")
		}
	})
}

// LIB-P2: default Content-Type, a configured one sent verbatim, and an
// invalid one rejected by New.
func TestContentType(t *testing.T) {
	for _, tc := range []struct{ configured, want string }{
		{"", "application/octet-stream"},
		{"text/plain; charset=utf-8", "text/plain; charset=utf-8"},
		{"application/vnd.example+json", "application/vnd.example+json"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newEnv(t, notifier.Config{ContentType: tc.configured}, &receiver{})
				mustNotify(t, e.client, []byte("m"))
				e.closeClient(t)
				if got := onlyRequest(t, e).Header.Values("Content-Type"); len(got) != 1 || got[0] != tc.want {
					t.Errorf("Content-Type = %q, want [%q]", got, tc.want)
				}
			})
		})
	}
	t.Run("invalid", func(t *testing.T) {
		for _, bad := range []string{"text/", "not a media type", ";charset=utf-8"} {
			c, err := notifier.New(notifier.Config{URL: testURL, ErrorHandler: func(notifier.Failure) {}, ContentType: bad})
			if c != nil || !errors.Is(err, notifier.ErrInvalidConfig) {
				t.Errorf("ContentType %q: got client=%v err=%v, want ErrInvalidConfig", bad, c, err)
			}
		}
	})
}

// rawRequest is one request as read by http.ReadRequest on the raw wire.
type rawRequest struct {
	method           string
	contentLength    int64
	transferEncoding []string
	body             []byte
	bodyErr          error
}

// serveRawHTTP1 answers every request on m with 200 and records it.
func serveRawHTTP1(t *testing.T, m *memnet) func() []rawRequest {
	var mu sync.Mutex
	var reqs []rawRequest
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			c, err := m.Accept()
			if err != nil {
				return
			}
			wg.Go(func() {
				defer c.Close()
				br := bufio.NewReader(c)
				for {
					req, err := http.ReadRequest(br)
					if err != nil {
						return
					}
					body, berr := io.ReadAll(req.Body)
					mu.Lock()
					reqs = append(reqs, rawRequest{req.Method, req.ContentLength, req.TransferEncoding, body, berr})
					mu.Unlock()
					if _, err := io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"); err != nil {
						return
					}
				}
			})
		}
	})
	t.Cleanup(func() { m.Close(); wg.Wait() })
	return func() []rawRequest { mu.Lock(); defer mu.Unlock(); return slices.Clone(reqs) }
}

// LIB-NIL2: nil and empty messages both arrive as a POST with zero payload
// bytes. Content-Length: 0 and an empty chunked body are both accepted.
func TestNil_EmptyBody(t *testing.T) {
	t.Run("HTTP1", func(t *testing.T) {
		for name, msg := range map[string][]byte{"nil": nil, "empty": {}} {
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					var requests func() []rawRequest
					e := newEnvWith(t, notifier.Config{}, func(m *memnet) { requests = serveRawHTTP1(t, m) })
					mustNotify(t, e.client, msg)
					e.closeClient(t)
					reqs := requests()
					if len(reqs) != 1 {
						t.Fatalf("receiver saw %d requests, want 1", len(reqs))
					}
					r := reqs[0]
					if r.method != "POST" || r.bodyErr != nil || len(r.body) != 0 {
						t.Errorf("got method=%s body=%q err=%v, want POST with zero bytes", r.method, r.body, r.bodyErr)
					}
					lengthZero := r.contentLength == 0 && len(r.transferEncoding) == 0
					emptyChunked := r.contentLength == -1 && slices.Equal(r.transferEncoding, []string{"chunked"})
					if !lengthZero && !emptyChunked {
						t.Errorf("framing: Content-Length=%d Transfer-Encoding=%v; want Content-Length: 0 or an empty chunked body",
							r.contentLength, r.transferEncoding)
					}
					t.Logf("framing for %s message: Content-Length=%d Transfer-Encoding=%v", name, r.contentLength, r.transferEncoding)
					if e.outcomes.Count(notifier.OutcomeDelivered) != 1 || len(e.failed.All()) != 0 {
						t.Errorf("want one delivered outcome and no handler call")
					}
				})
			})
		}
	})
	t.Run("HTTP2", func(t *testing.T) {
		for name, msg := range map[string][]byte{"nil": nil, "empty": {}} {
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					e := newEnvHTTPS(t, notifier.Config{}, &receiver{}, nil)
					mustNotify(t, e.client, msg)
					e.closeClient(t)
					r := onlyRequest(t, e)
					if r.Proto != "HTTP/2.0" || r.Method != "POST" || len(r.Body) != 0 {
						t.Errorf("got %s %s with %d body bytes, want an HTTP/2.0 POST with zero bytes", r.Proto, r.Method, len(r.Body))
					}
					if d, fs := e.outcomes.Count(notifier.OutcomeDelivered), e.failed.All(); d != 1 || len(fs) != 0 {
						t.Errorf("delivered = %d, failures = %v; want one delivered outcome and no handler call", d, fs)
					}
				})
			})
		}
	})
}

// The one-shot body (F2, SD19): never NoBody, never replayable.
func TestNewAttemptRequest_OneShotBody(t *testing.T) {
	for name, msg := range map[string][]byte{
		"nil": nil, "empty": {}, "one byte": []byte("x"),
		"max size": []byte(strings.Repeat("s", notifier.DefaultMaxMessageSize)),
	} {
		t.Run(name, func(t *testing.T) {
			req, err := notifier.NewAttemptRequestForTest(context.Background(), testURL, msg)
			if err != nil {
				t.Fatal(err)
			}
			if req.Method != http.MethodPost {
				t.Errorf("method = %s", req.Method)
			}
			if req.Body == nil || req.Body == http.NoBody {
				t.Fatalf("body = %v, want a non-nil, non-NoBody reader", req.Body)
			}
			if req.GetBody != nil {
				t.Error("GetBody is set: the body would be replayable")
			}
			if req.ContentLength != int64(len(msg)) {
				t.Errorf("ContentLength = %d, want %d", req.ContentLength, len(msg))
			}
			got, err := io.ReadAll(req.Body)
			if err != nil || string(got) != string(msg) {
				t.Errorf("body read %q, %v; want %q", got, err, msg)
			}
			if n, err := req.Body.Read(make([]byte, 1)); n != 0 || err != io.EOF {
				t.Errorf("read after consumption = %d, %v; want 0, EOF", n, err)
			}
			for _, h := range []string{"Idempotency-Key", "X-Idempotency-Key"} {
				if req.Header.Get(h) != "" {
					t.Errorf("%s header is set", h)
				}
			}
		})
	}
}

// EXE-C2, library half (OQ-2 part 1): over HTTPS, URL userinfo becomes an
// explicit Basic Authorization header, and neither the request line nor any
// failure text carries the credentials or the query.
func TestBasicAuthFromUserinfo_HTTPS(t *testing.T) {
	const url = "https://alice:s3cret@localhost/notify?token=q1"
	t.Run("header reaches the receiver", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newEnvHTTPS(t, notifier.Config{URL: url}, &receiver{}, nil)
			mustNotify(t, e.client, []byte("m"))
			e.closeClient(t)
			r := onlyRequest(t, e)
			if got := r.Header.Get("Authorization"); got != "Basic YWxpY2U6czNjcmV0" {
				t.Errorf("Authorization = %q, want the Basic value for alice:s3cret", got)
			}
			if r.RequestURI != "/notify?token=q1" {
				t.Errorf("Request-URI = %q, want %q", r.RequestURI, "/notify?token=q1")
			}
			if r.Host != "localhost" {
				t.Errorf("Host = %q, want localhost", r.Host)
			}
			if r.Proto != "HTTP/2.0" {
				t.Errorf("protocol = %q, want HTTP/2.0 (h2 negotiated over TLS)", r.Proto)
			}
		})
	})
	t.Run("no credentials in failure text", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			// The receiver reads the request and then resets the connection.
			h := &h2Receiver{reply: func(int) h2Reply { return h2CloseConn }}
			e := newEnvH2Raw(t, notifier.Config{URL: url}, h)
			mustNotify(t, e.client, []byte("m"))
			e.closeClient(t)
			fs := e.failed.All()
			if len(fs) != 1 || !isCategory2(fs[0].Cause()) {
				t.Fatalf("handler got %v, want one category-2 failure", fs)
			}
			for _, text := range append(errorChainTexts(fs[0].Cause()), fmt.Sprintf("%+v", fs[0].Cause()), fmt.Sprintf("%+v", fs[0])) {
				for _, secret := range []string{"alice", "s3cret", "token=q1"} {
					if strings.Contains(text, secret) {
						t.Errorf("%q appears in failure text %q", secret, text)
					}
				}
			}
		})
	})
}
