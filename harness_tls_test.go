package notifier_test

// In-memory HTTPS / HTTP/2 (spec §5.3): the receiver serves TLS on the
// memnet with a test certificate for "localhost"; the client trusts it
// through the cloned tlsClientConfig hook.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/http"
	"testing"
	"time"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

const testURLTLS = "https://localhost/notify"

// testCert makes a self-signed CA certificate for localhost. Harness rule 1:
// call it inside the synctest bubble, so its validity is relative to the
// bubble's fake clock (which starts in 2000).
func testCert(t *testing.T) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "localhost"},
		DNSNames:              []string{"localhost", "receiver.test"}, // receiver.test: the proxied receiver (TestClose_ProxyPaths)
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leaf}, roots
}

// serveTLS runs h over TLS on m until the test ends. The server offers h2
// and http/1.1 by default; srvConfig may adjust the server first (for
// example its HTTP/2 stream limit).
func serveTLS(t *testing.T, m *memnet, h http.Handler, cert tls.Certificate, srvConfig func(*http.Server)) {
	t.Helper()
	srv := &http.Server{Handler: h, TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}}}
	if srvConfig != nil {
		srvConfig(srv)
	}
	runServer(t, m, srv, true) // the TLS config is complete before Serve
}

// newEnvTLS builds a client for an HTTPS receiver on a memnet. serveFn
// starts the receiver with the certificate; the client trusts its root
// through the tlsClientConfig hook. cfg.URL defaults to testURLTLS.
func newEnvTLS(t *testing.T, cfg notifier.Config, serveFn func(m *memnet, cert tls.Certificate)) *env {
	t.Helper()
	cert, roots := testCert(t)
	if cfg.URL == "" {
		cfg.URL = testURLTLS
	}
	return buildEnv(t, cfg, notifier.Hooks{TLSClientConfig: &tls.Config{RootCAs: roots}},
		func(m *memnet) { serveFn(m, cert) })
}

// newEnvHTTPS is newEnvTLS with recv behind an http.Server (HTTP/2 over TLS).
func newEnvHTTPS(t *testing.T, cfg notifier.Config, recv *receiver, srvConfig func(*http.Server)) *env {
	t.Helper()
	e := newEnvTLS(t, cfg, func(m *memnet, cert tls.Certificate) { serveTLS(t, m, recv, cert, srvConfig) })
	e.recv = recv
	return e
}

// streamLimit sets the HTTP/2 server's concurrent-stream limit.
func streamLimit(n int) func(*http.Server) {
	return func(s *http.Server) { s.HTTP2 = &http.HTTP2Config{MaxConcurrentStreams: n} }
}

// http1OnlyTLS makes the TLS server offer only http/1.1 in ALPN.
func http1OnlyTLS(s *http.Server) {
	s.Protocols = new(http.Protocols)
	s.Protocols.SetHTTP1(true)
}
