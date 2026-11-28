package notifier

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/url"
)

// newTransport builds the library-owned transport (spec §4.6). It starts no
// goroutine. No http.Client is used anywhere: Transport.RoundTrip never
// follows redirects.
func newTransport(rc resolvedConfig, h hooks, conns *connRegistry) *http.Transport {
	base := h.dialContext
	if base == nil {
		base = (&net.Dialer{}).DialContext
	}
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true) // negotiated over TLS only (SD2)
	t := &http.Transport{
		Proxy:                  http.ProxyFromEnvironment,
		DialContext:            conns.dialContext(base),
		MaxConnsPerHost:        rc.concurrency,
		MaxIdleConnsPerHost:    rc.concurrency,
		MaxIdleConns:           rc.concurrency,
		IdleConnTimeout:        idleConnTimeout,
		Protocols:              protocols,
		DisableCompression:     true, // SD3: L bounds bytes as received
		MaxResponseHeaderBytes: maxResponseHeaderBytes,
	}
	if h.tlsClientConfig != nil {
		t.TLSClientConfig = h.tlsClientConfig.Clone()
	}
	return t
}

// splitCredentials precomputes, once in New, the request URL without
// userinfo and the explicit Basic Authorization value (SD12). The value is
// set whenever the URL has userinfo, with an empty password if absent, which
// mirrors http.Client's rule that RoundTrip alone does not apply.
func splitCredentials(u *url.URL) (targetURL, authorization string) {
	stripped := *u
	if u.User != nil {
		password, _ := u.User.Password()
		authorization = "Basic " + base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+password))
		stripped.User = nil
	}
	return stripped.String(), authorization
}

// attempt makes the single delivery attempt for msg and returns its
// classified cause: nil (delivered), *HTTPStatusError or *TransportError.
func (c *Client) attempt(msg, scratch []byte) error {
	ctx, cancel := context.WithTimeout(c.lifetime, c.cfg.timeout)
	defer cancel()
	// SD20: the dial context net/http derives drops cancellation but keeps
	// values, so the registry's slot wait finds this attempt's context here.
	reqCtx := context.WithValue(ctx, attemptCtxKey{}, ctx)

	req, err := newAttemptRequest(reqCtx, c.cfg.targetURL, msg)
	if err != nil {
		return newTransportError(ctx, err)
	}
	req.Header.Set("Content-Type", c.cfg.contentType)
	if c.cfg.authorization != "" {
		req.Header.Set("Authorization", c.cfg.authorization)
	}

	resp, err := c.transport.RoundTrip(req)
	if err != nil {
		if resp != nil {
			resp.Body.Close()
		}
		return newTransportError(ctx, err)
	}
	if resp == nil {
		return newTransportError(ctx, errNoResponse)
	}
	_, readErr := drain(resp.Body, scratch, responseDrainLimit)
	resp.Body.Close()
	clear(scratch) // the whole buffer, never a prefix (SD4)
	return classify(ctx, resp.StatusCode, readErr)
}

// newAttemptRequest builds the POST with a one-shot body (F2, SD19). The body
// is never http.NoBody and GetBody is nil, also for an empty message, so the
// transport can never send the request again once a body byte was read.
func newAttemptRequest(ctx context.Context, targetURL string, msg []byte) (*http.Request, error) {
	body := io.NopCloser(bytes.NewReader(msg))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = int64(len(msg))
	req.GetBody = nil
	return req, nil
}

// drain reads r into scratch until EOF, limit bytes, or a read error, and
// returns the bytes read. Reaching limit completes the drain even if the same
// Read also returned an error; a non-EOF error before limit is returned.
// Preconditions: limit > 0 and len(scratch) > 0.
func drain(r io.Reader, scratch []byte, limit int64) (int64, error) {
	var total int64
	for {
		remaining := limit - total
		want := int(min(int64(len(scratch)), remaining))
		n, err := r.Read(scratch[:want])
		total += int64(n)
		if total == limit {
			return total, nil
		}
		if err == io.EOF {
			return total, nil
		}
		if err != nil {
			return total, err
		}
	}
}

// classify maps a received response to its outcome (spec §4.6). A read error
// takes precedence over the status code.
func classify(ctx context.Context, statusCode int, readErr error) error {
	switch {
	case readErr != nil:
		return newTransportError(ctx, readErr)
	case 200 <= statusCode && statusCode <= 299:
		return nil
	default:
		return &HTTPStatusError{StatusCode: statusCode}
	}
}
