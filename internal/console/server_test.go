//go:build unix

package console

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// stack is a real console: a fake dashboard on a unix socket, the gate behind a self-signed TLS listener.
type stack struct {
	addr      string
	client    *http.Client
	dashboard atomic.Int64
	lastOp    atomic.Value
	cfg       Config
	cancel    func()
}

func selfSigned(t *testing.T, dir string) (certPath, keyPath string, pool *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: testHost}, DNSNames: []string{testHost},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPath, keyPath = filepath.Join(dir, "console.crt"), filepath.Join(dir, "console.key")
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool = x509.NewCertPool()
	pool.AddCert(cert)
	return
}

func newStack(t *testing.T) *stack {
	t.Helper()
	dir := secretDir(t)
	s := &stack{}
	sock := filepath.Join(dir, "d.sock")
	dl, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	dash := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.dashboard.Add(1)
		s.lastOp.Store(r.Header.Get(HeaderOperator))
		w.Header().Set("Content-Security-Policy", "default-src 'none'")
		_, _ = io.WriteString(w, "dashboard:"+r.URL.Path)
	})}
	go dash.Serve(dl)
	t.Cleanup(func() { _ = dash.Close() })

	cert, key, pool := selfSigned(t, dir)
	secretPath := writeSecret(t, dir, 0o600, goodSecretText)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.addr = ln.Addr().String()
	s.cfg = Config{Listen: s.addr, TLSCert: cert, TLSKey: key, Socket: sock, Hosts: []string{testHost}, GateSecretFile: secretPath,
		Identities: []Identity{{User: testUser, Email: testEmail}}}
	srv, err := Open(s.cfg, uid())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("the server did not stop on cancel")
		}
	})
	s.client = &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: pool, ServerName: testHost, MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", s.addr)
		}}}
	return s
}

func (s *stack) get(t *testing.T, target string, mods ...func(*http.Request)) *http.Response {
	t.Helper()
	r, err := http.NewRequest("GET", "https://"+testHost+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set(HeaderGate, testSecret)
	r.Header.Set(HeaderUser, testUser)
	r.Header.Set(HeaderEmail, testEmail)
	for _, m := range mods {
		m(r)
	}
	resp, err := s.client.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestEndToEndThroughTLSAndTheUnixSocket(t *testing.T) {
	s := newStack(t)
	resp := s.get(t, "/health")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "dashboard:/health" {
		t.Fatalf("status %d body %q", resp.StatusCode, body)
	}
	if resp.ProtoMajor != 2 {
		t.Errorf("negotiated HTTP/%d.%d, want HTTP/2 over TLS", resp.ProtoMajor, resp.ProtoMinor)
	}
	if resp.TLS == nil || resp.TLS.Version < tls.VersionTLS12 {
		t.Errorf("TLS state = %+v", resp.TLS)
	}
	for h, want := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff", "Content-Security-Policy": "default-src 'none'"} {
		if got := resp.Header.Get(h); got != want {
			t.Errorf("%s = %q", h, got)
		}
	}
	if op, _ := s.lastOp.Load().(string); op != testUser {
		t.Errorf("the dashboard saw operator %q", op)
	}
	if n := s.dashboard.Load(); n != 1 {
		t.Errorf("dashboard calls = %d", n)
	}
}

func TestEndToEndRefusalsMakeNoDashboardCall(t *testing.T) {
	s := newStack(t)
	for name, m := range map[string]func(*http.Request){
		"no secret":      func(r *http.Request) { r.Header.Del(HeaderGate) },
		"wrong secret":   func(r *http.Request) { r.Header.Set(HeaderGate, "wrong") },
		"no identity":    func(r *http.Request) { r.Header.Del(HeaderUser) },
		"foreign Origin": func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") },
	} {
		resp := s.get(t, "/health", m)
		resp.Body.Close()
		if resp.StatusCode != 403 {
			t.Errorf("%s: status %d", name, resp.StatusCode)
		}
	}
	if n := s.dashboard.Load(); n != 0 {
		t.Fatalf("dashboard calls = %d", n)
	}
}

// TestHTTP2GetWithDataFramesIsRefused is the S1 case of ADR-031 section 2: a Go TLS server speaks HTTP/2 by default,
// and an h2 GET with DATA frames and no content-length reaches the handler with ContentLength -1 and no
// Transfer-Encoding header.
func TestHTTP2GetWithDataFramesIsRefused(t *testing.T) {
	s := newStack(t)
	resp := s.get(t, "/health", func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("smuggled")); r.ContentLength = -1 })
	resp.Body.Close()
	if resp.ProtoMajor != 2 {
		t.Fatalf("the request did not use HTTP/2 (HTTP/%d.%d): the test would not exercise the DATA-frame path", resp.ProtoMajor, resp.ProtoMinor)
	}
	if resp.StatusCode != 400 {
		t.Fatalf("h2 GET with DATA frames = %d, want 400", resp.StatusCode)
	}
	if n := s.dashboard.Load(); n != 0 {
		t.Fatalf("dashboard calls = %d", n)
	}
}

func TestHTTP1ChunkedGetIsRefused(t *testing.T) {
	s := newStack(t)
	s.client.Transport.(*http.Transport).ForceAttemptHTTP2 = false
	s.client.Transport.(*http.Transport).TLSClientConfig.NextProtos = []string{"http/1.1"}
	resp := s.get(t, "/health", func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("smuggled")); r.ContentLength = -1 })
	resp.Body.Close()
	if resp.ProtoMajor != 1 || resp.StatusCode != 400 {
		t.Fatalf("HTTP/%d status %d", resp.ProtoMajor, resp.StatusCode)
	}
	if n := s.dashboard.Load(); n != 0 {
		t.Fatalf("dashboard calls = %d", n)
	}
}

func TestPlainHTTPIsNotServed(t *testing.T) {
	s := newStack(t)
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://" + s.addr + "/health")
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Fatal("the listener served plain HTTP")
		}
	}
	if n := s.dashboard.Load(); n != 0 {
		t.Fatalf("dashboard calls = %d", n)
	}
}

func TestOpenRefusesBadConfigurationBeforeListening(t *testing.T) {
	s := newStack(t)
	for name, mut := range map[string]func(*Config){
		"no cert":        func(c *Config) { c.TLSCert = "" },
		"no key":         func(c *Config) { c.TLSKey = "" },
		"missing cert":   func(c *Config) { c.TLSCert = filepath.Join(filepath.Dir(c.TLSCert), "nope.crt") },
		"no hosts":       func(c *Config) { c.Hosts = nil },
		"no secret file": func(c *Config) { c.GateSecretFile = "" },
		"wide secret":    func(c *Config) { _ = os.Chmod(c.GateSecretFile, 0o644) },
		"no identities":  func(c *Config) { c.Identities = nil },
		"two identities": func(c *Config) { c.Identities = append(c.Identities, Identity{User: "b", Email: "b@example.test"}) },
		"no socket":      func(c *Config) { c.Socket = "" },
	} {
		cfg := s.cfg
		mut(&cfg)
		if srv, err := Open(cfg, uid()); err == nil {
			t.Errorf("%s: Open accepted the configuration (%v)", name, srv)
		}
	}
}
