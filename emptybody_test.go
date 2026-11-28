package notifier_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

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
