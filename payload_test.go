package notifier_test

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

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

// LIB-H2: an explicit no-op handler is a valid handler (D13).
func TestConfig_ExplicitNoopHandler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, notifier.Config{ErrorHandler: func(notifier.Failure) {}}, &receiver{})
		mustNotify(t, e.client, []byte("m"))
		e.closeClient(t)
		if n := len(e.recv.Requests()); n != 1 {
			t.Errorf("receiver saw %d requests, want 1", n)
		}
		if got := e.outcomes.Count(notifier.OutcomeDelivered); got != 1 {
			t.Errorf("delivered = %d, want 1", got)
		}
	})
}
