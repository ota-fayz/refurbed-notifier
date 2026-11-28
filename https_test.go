package notifier_test

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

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
