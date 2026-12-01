package main

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ADR-029 S4 (section 2.C): the origin hop between the tunnel and the Bridge is TLS with a self-signed
// certificate for loopback only, owned by the user. The tunnel is pointed at it as a CA pool; verification is
// never switched off.

func TestEnsureOriginCertCreatesAPrivateLoopbackCertificate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "origin")
	now := time.Now()
	certPath, keyPath, err := ensureOriginCert(dir, now, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if certPath != filepath.Join(dir, "origin.crt") || keyPath != filepath.Join(dir, "origin.key") {
		t.Fatalf("paths: %s %s", certPath, keyPath)
	}
	if st, err := os.Stat(keyPath); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("the key must be 0600: %v %v", st, err)
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("the directory must be 0700: %v %v", st, err)
	}
	certPEM, err := os.ReadFile(certPath)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(certPEM)
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if len(cert.DNSNames) != 1 || cert.DNSNames[0] != "localhost" {
		t.Errorf("DNS names %v: only localhost", cert.DNSNames)
	}
	var ips []string
	for _, ip := range cert.IPAddresses {
		ips = append(ips, ip.String())
	}
	if len(ips) != 2 || ips[0] != "127.0.0.1" || ips[1] != "::1" {
		t.Errorf("IP addresses %v: only loopback", ips)
	}
	if left := cert.NotAfter.Sub(now); left < 80*24*time.Hour || left > 91*24*time.Hour {
		t.Errorf("validity %v", left)
	}
	if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
		t.Fatalf("the pair does not load: %v", err)
	}
	// the certificate verifies for the origin address through a pool that holds only itself
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	for _, name := range []string{"localhost", "127.0.0.1"} {
		if _, err := cert.Verify(x509.VerifyOptions{DNSName: name, Roots: pool, CurrentTime: now}); err != nil {
			if net.ParseIP(name) == nil {
				t.Errorf("verify %s: %v", name, err)
			}
		}
	}
	if err := cert.VerifyHostname("127.0.0.1"); err != nil {
		t.Errorf("127.0.0.1: %v", err)
	}
	if err := cert.VerifyHostname("example.com"); err == nil {
		t.Error("the origin certificate verifies for a public name")
	}
}

func TestEnsureOriginCertReusesAValidPairAndReplacesAnExpiringOne(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "origin")
	now := time.Now()
	c1, k1, err := ensureOriginCert(dir, now, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(c1)
	c2, k2, err := ensureOriginCert(dir, now.Add(24*time.Hour), rand.Reader)
	if err != nil || c1 != c2 || k1 != k2 {
		t.Fatal(c2, k2, err)
	}
	if again, _ := os.ReadFile(c2); string(again) != string(first) {
		t.Error("a valid pair was regenerated")
	}
	// 80 days later fewer than 14 days remain: replaced, and the new pair is a pair
	if _, _, err := ensureOriginCert(dir, now.Add(80*24*time.Hour), rand.Reader); err != nil {
		t.Fatal(err)
	}
	if renewed, _ := os.ReadFile(c1); string(renewed) == string(first) {
		t.Error("an expiring certificate was reused")
	}
	if _, err := tls.LoadX509KeyPair(c1, k1); err != nil {
		t.Fatalf("the renewed pair does not load: %v", err)
	}
}

func TestEnsureOriginCertReplacesAMismatchedKey(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "origin")
	now := time.Now()
	c, k, err := ensureOriginCert(dir, now, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(t.TempDir(), "origin")
	_, ok, err := ensureOriginCert(other, now, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	foreign, _ := os.ReadFile(ok)
	if err := os.WriteFile(k, foreign, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ensureOriginCert(dir, now, rand.Reader); err != nil {
		t.Fatal(err)
	}
	if _, err := tls.LoadX509KeyPair(c, k); err != nil {
		t.Fatalf("a mismatched pair was kept: %v", err)
	}
}

func TestEnsureOriginCertRefusesASymlinkedDirectoryAndALooseKey(t *testing.T) {
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.Mkdir(real, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ensureOriginCert(link, time.Now(), rand.Reader); err == nil {
		t.Fatal("a symlinked directory was used")
	}
	dir := filepath.Join(base, "origin")
	_, k, err := ensureOriginCert(dir, time.Now(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(k, 0o644); err != nil {
		t.Fatal(err)
	}
	// a key that is not private is not trusted: the pair is replaced and the key is private again
	if _, _, err := ensureOriginCert(dir, time.Now(), rand.Reader); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(k); st.Mode().Perm() != 0o600 {
		t.Fatalf("the key is %v", st.Mode().Perm())
	}
}
