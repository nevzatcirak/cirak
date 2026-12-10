package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The test fixture of ADR-032 S3: a self-made CA and a leaf certificate with the release workflow's identity
// and issuer, and a Sigstore bundle signed over a message. No network, no real Fulcio material.

type testCA struct {
	key      *ecdsa.PrivateKey
	cert     *x509.Certificate
	certDER  []byte
	identity string
	issuer   string
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test fulcio root"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(365 * 24 * time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return &testCA{key: key, cert: cert, certDER: der}
}

// leaf issues a leaf certificate with the given identity URI and issuer extension, signed by the CA.
func (ca *testCA) leaf(t *testing.T, identity, issuer string) (*ecdsa.PrivateKey, []byte, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(identity)
	if err != nil {
		t.Fatal(err)
	}
	issuerExt, err := asn1.Marshal(issuer)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "cirak release"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		URIs:         []*url.URL{u},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
		ExtraExtensions: []pkix.Extension{
			{Id: oidIssuer, Value: issuerExt},
		},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	return key, der, cert
}

// sign produces a Sigstore bundle JSON over message with the given leaf key/cert and (optional) extra chain certs.
func signBundle(t *testing.T, message []byte, key *ecdsa.PrivateKey, certs [][]byte) []byte {
	t.Helper()
	digest := sha256.Sum256(message)
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	n := (key.Curve.Params().BitSize + 7) / 8
	sig := make([]byte, 2*n)
	r.FillBytes(sig[:n])
	s.FillBytes(sig[n:])

	type cert struct {
		RawBytes string `json:"rawBytes"`
	}
	var chain []cert
	for _, der := range certs {
		chain = append(chain, cert{RawBytes: base64.StdEncoding.EncodeToString(der)})
	}
	b := map[string]any{
		"mediaType": "application/vnd.dev.sigstore.bundle+json;version=0.2",
		"verificationMaterial": map[string]any{
			"x509CertificateChain": map[string]any{"certificates": chain},
		},
		"messageSignature": map[string]any{
			"messageDigest": map[string]any{
				"algorithm": "SHA2_256",
				"digest":    base64.StdEncoding.EncodeToString(digest[:]),
			},
			"signature": base64.StdEncoding.EncodeToString(sig),
		},
	}
	out, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func rootsFor(ca *testCA) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.certDER}))
	return pool
}

const (
	goodIdentity = "https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/tags/v0.4.0"
	goodIssuer   = "https://token.actions.githubusercontent.com"
)

func TestVerifyAcceptsAGoodBundle(t *testing.T) {
	ca := newTestCA(t)
	key, leafDER, _ := ca.leaf(t, goodIdentity, goodIssuer)
	msg := []byte("checksums\n")
	bundle := signBundle(t, msg, key, [][]byte{leafDER})
	v, err := Verify(bundle, msg, VerifyOptions{Roots: rootsFor(ca)})
	if err != nil {
		t.Fatalf("a good bundle was refused: %v", err)
	}
	if v.Identity != goodIdentity || v.Issuer != goodIssuer {
		t.Fatalf("identity/issuer: %+v", v)
	}
}

func TestVerifyRefusesAWrongIdentity(t *testing.T) {
	ca := newTestCA(t)
	for _, id := range []string{
		"https://github.com/attacker/cirak/.github/workflows/release.yml@refs/tags/v0.4.0",   // wrong repository
		"https://github.com/nevzatcirak/cirak/.github/workflows/other.yml@refs/tags/v0.4.0",  // wrong workflow path
		"https://github.com/nevzatcirak/cirak/.github/workflows/release.yml@refs/heads/main", // wrong ref (not refs/tags/v)
	} {
		key, leafDER, _ := ca.leaf(t, id, goodIssuer)
		msg := []byte("checksums\n")
		bundle := signBundle(t, msg, key, [][]byte{leafDER})
		if _, err := Verify(bundle, msg, VerifyOptions{Roots: rootsFor(ca)}); err == nil {
			t.Errorf("identity %q was accepted", id)
		}
	}
}

func TestVerifyRefusesAWrongIssuer(t *testing.T) {
	ca := newTestCA(t)
	key, leafDER, _ := ca.leaf(t, goodIdentity, "https://token.attacker.example.com")
	bundle := signBundle(t, []byte("checksums\n"), key, [][]byte{leafDER})
	if _, err := Verify(bundle, []byte("checksums\n"), VerifyOptions{Roots: rootsFor(ca)}); err == nil {
		t.Error("a wrong issuer was accepted")
	}
}

func TestVerifyRefusesAChainThatDoesNotReachTheRoot(t *testing.T) {
	ca := newTestCA(t)
	other := newTestCA(t)
	key, leafDER, _ := other.leaf(t, goodIdentity, goodIssuer) // signed by another CA
	bundle := signBundle(t, []byte("checksums\n"), key, [][]byte{leafDER})
	if _, err := Verify(bundle, []byte("checksums\n"), VerifyOptions{Roots: rootsFor(ca)}); err == nil {
		t.Error("a chain that does not reach the trust root was accepted")
	}
}

func TestVerifyRefusesATamperedMessage(t *testing.T) {
	ca := newTestCA(t)
	key, leafDER, _ := ca.leaf(t, goodIdentity, goodIssuer)
	bundle := signBundle(t, []byte("checksums\n"), key, [][]byte{leafDER})
	if _, err := Verify(bundle, []byte("tampered\n"), VerifyOptions{Roots: rootsFor(ca)}); err == nil {
		t.Error("a bundle over a different message was accepted")
	}
}

func TestVerifyRefusesAnUnsignedBundle(t *testing.T) {
	ca := newTestCA(t)
	_, leafDER, _ := ca.leaf(t, goodIdentity, goodIssuer)
	// a bundle whose signature does not verify (wrong key)
	otherKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	bundle := signBundle(t, []byte("checksums\n"), otherKey, [][]byte{leafDER})
	if _, err := Verify(bundle, []byte("checksums\n"), VerifyOptions{Roots: rootsFor(ca)}); err == nil {
		t.Error("an unsigned bundle was accepted")
	}
}

func TestExtractReturnsTheSingleCirakMember(t *testing.T) {
	archive := tarArchive(t, []tarEntry{{name: "cirak", mode: 0o755, body: "#!/bin/sh\n"}, {name: "LICENSE", mode: 0o644, body: "license\n"}})
	out, err := Extract(archive)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != "#!/bin/sh\n" {
		t.Fatalf("extracted %q", out)
	}
}

func TestExtractRefusesUnsafeMembers(t *testing.T) {
	for name, e := range map[string]tarEntry{
		"absolute path": {name: "/etc/passwd", mode: 0o644, body: "x"},
		"dotdot":        {name: "../cirak", mode: 0o644, body: "x"},
		"symlink":       {name: "cirak", mode: 0o777, typeflag: tar.TypeSymlink, link: "/tmp/secret"},
		"hardlink":      {name: "cirak", mode: 0o644, typeflag: tar.TypeLink, link: "other"},
	} {
		archive := tarArchive(t, []tarEntry{e})
		if _, err := Extract(archive); err == nil {
			t.Errorf("%s was not refused", name)
		}
	}
}

func TestExtractRefusesAnArchiveWithoutTheMember(t *testing.T) {
	archive := tarArchive(t, []tarEntry{{name: "LICENSE", mode: 0o644, body: "license\n"}})
	if _, err := Extract(archive); err == nil {
		t.Error("an archive without cirak was accepted")
	}
}

func TestExtractRefusesAMemberOverTheByteBound(t *testing.T) {
	old := MaxBinaryBytes
	MaxBinaryBytes = 16
	defer func() { MaxBinaryBytes = old }()
	archive := tarArchive(t, []tarEntry{{name: "cirak", mode: 0o755, body: strings.Repeat("x", 40)}})
	if _, err := Extract(archive); err == nil {
		t.Error("a cirak member over the byte bound was accepted")
	}
}

type tarEntry struct {
	name     string
	mode     int64
	body     string
	typeflag byte
	link     string
}

func tarArchive(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: e.mode, Size: int64(len(e.body)), Typeflag: tf, Linkname: e.link}); err != nil {
			t.Fatal(err)
		}
		if tf == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
