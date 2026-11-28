package notifier_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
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
