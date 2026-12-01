package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
)

// ADR-029 S4 (section 2.C): the hop between the tunnel and the Bridge is TLS with a self-signed certificate that
// is valid for loopback only and owned by the invoking user. The tunnel is pointed at it as an origin CA pool;
// verification is never switched off and the hop is never plaintext.
const (
	originCertValidity = 90 * 24 * time.Hour
	originCertRenewBy  = 14 * 24 * time.Hour
)

// ensureOriginCert returns the paths of a usable origin certificate and key in dir, creating or renewing them.
// A pair is reused only when it loads as a pair, is valid loopback-only for at least 14 more days, and its key is
// private; anything else is replaced (the old key protected nothing worth keeping). dir is created 0700.
func ensureOriginCert(dir string, now time.Time, random io.Reader) (certPath, keyPath string, err error) {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "", "", fmt.Errorf("origin certificate directory %s must be an absolute canonical path", dir)
	}
	if err := noSymlinkInExistingPrefix(dir); err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", fmt.Errorf("cannot create %s: %w", dir, unwrapErr(err))
	}
	if err := config.NoSymlinkComponent(dir); err != nil {
		return "", "", fmt.Errorf("%s has a symbolic link in its path", dir)
	}
	if st, err := os.Lstat(dir); err != nil || !st.IsDir() || st.Mode().Perm()&0o022 != 0 {
		return "", "", fmt.Errorf("%s must be a directory that is not group or world writable", dir)
	}
	certPath, keyPath = filepath.Join(dir, "origin.crt"), filepath.Join(dir, "origin.key")
	if originPairUsable(certPath, keyPath, now) {
		return certPath, keyPath, nil
	}
	certPEM, keyPEM, err := newOriginCert(now, random)
	if err != nil {
		return "", "", err
	}
	// The key first: a certificate without its key is never left behind, and a crash between the two leaves a
	// mismatched pair that the next run replaces.
	if err := putFile(keyPath, keyPEM, 0o600, random); err != nil {
		return "", "", err
	}
	if err := putFile(certPath, certPEM, 0o644, random); err != nil {
		return "", "", err
	}
	return certPath, keyPath, nil
}

// putFile creates path exclusively, or replaces an existing regular file atomically (the old bytes are not kept).
func putFile(path string, data []byte, mode os.FileMode, random io.Reader) error {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return createExclusive(path, data, mode)
	}
	return atomicReplace(path, data, mode, random)
}

func originPairUsable(certPath, keyPath string, now time.Time) bool {
	cst, err := os.Lstat(certPath)
	if err != nil || !cst.Mode().IsRegular() {
		return false
	}
	kst, err := os.Lstat(keyPath)
	if err != nil || !kst.Mode().IsRegular() || kst.Mode().Perm()&0o077 != 0 {
		return false
	}
	certPEM, err := readNoFollow(certPath)
	if err != nil {
		return false
	}
	keyPEM, err := readNoFollow(keyPath)
	if err != nil {
		return false
	}
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return false
	}
	block, _ := pem.Decode(certPEM)
	if block == nil {
		return false
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil || c.NotAfter.Sub(now) < originCertRenewBy || now.Before(c.NotBefore) {
		return false
	}
	return c.VerifyHostname("127.0.0.1") == nil && c.VerifyHostname("localhost") == nil
}

func newOriginCert(now time.Time, random io.Reader) (certPEM, keyPEM []byte, err error) {
	if random == nil {
		random = rand.Reader
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), random)
	if err != nil {
		return nil, nil, errors.New("cannot generate the origin key")
	}
	serial, err := rand.Int(random, new(big.Int).Lsh(big.NewInt(1), 120))
	if err != nil {
		return nil, nil, errors.New("no randomness for the certificate serial")
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "cirak connect origin (loopback only)"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(originCertValidity),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLenZero:        true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(random, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, errors.New("cannot create the origin certificate")
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, errors.New("cannot encode the origin key")
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), nil
}
