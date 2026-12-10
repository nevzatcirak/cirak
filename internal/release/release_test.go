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
	"encoding/pem"
	"math/big"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/release/releasetest"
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
		NotBefore:             now.Add(-30 * 24 * time.Hour),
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
	return ca.leafWith(t, identity, issuer, nil)
}

// leafWith is leaf with a change to the template before it is signed.
func (ca *testCA) leafWith(t *testing.T, identity, issuer string, change func(*x509.Certificate)) (*ecdsa.PrivateKey, []byte, *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(identity)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:    big.NewInt(2),
		Subject:         pkix.Name{CommonName: "cirak release"},
		NotBefore:       now.Add(-time.Hour),
		NotAfter:        now.Add(24 * time.Hour),
		URIs:            []*url.URL{u},
		KeyUsage:        x509.KeyUsageDigitalSignature,
		ExtKeyUsage:     []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
		ExtraExtensions: releasetest.IssuerExtensions(issuer),
	}
	if change != nil {
		change(tmpl)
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

// testLog is the test transparency log of this package's synthetic bundles.
var testLog = func() *releasetest.Log {
	l, err := releasetest.NewLog()
	if err != nil {
		panic(err)
	}
	return l
}()

// testRekorKeys trusts testLog.
func testRekorKeys() map[string]RekorKey {
	return map[string]RekorKey{string(testLog.ID()): {Key: testLog.PublicKey(), Start: time.Unix(1, 0)}}
}

// signBundle produces a v0.3 Sigstore bundle over message with the given leaf key and certificate (certs[0]); the
// remaining certs travel only in the legacy chain shape.
func signBundle(t *testing.T, message []byte, key *ecdsa.PrivateKey, certs [][]byte) []byte {
	t.Helper()
	return signBundleWith(t, message, key, certs, releasetest.Options{LegacyChain: len(certs) > 1})
}

func signBundleWith(t *testing.T, message []byte, key *ecdsa.PrivateKey, certs [][]byte, o releasetest.Options) []byte {
	t.Helper()
	out, err := testLog.Bundle(message, key, certs[0], certs[1:], o)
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
	v, err := Verify(bundle, msg, VerifyOptions{Roots: rootsFor(ca), RekorKeys: testRekorKeys()})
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
		if _, err := Verify(bundle, msg, VerifyOptions{Roots: rootsFor(ca), RekorKeys: testRekorKeys()}); err == nil {
			t.Errorf("identity %q was accepted", id)
		}
	}
}

func TestVerifyRefusesAWrongIssuer(t *testing.T) {
	ca := newTestCA(t)
	key, leafDER, _ := ca.leaf(t, goodIdentity, "https://token.attacker.example.com")
	bundle := signBundle(t, []byte("checksums\n"), key, [][]byte{leafDER})
	if _, err := Verify(bundle, []byte("checksums\n"), VerifyOptions{Roots: rootsFor(ca), RekorKeys: testRekorKeys()}); err == nil {
		t.Error("a wrong issuer was accepted")
	}
}

func TestVerifyRefusesAChainThatDoesNotReachTheRoot(t *testing.T) {
	ca := newTestCA(t)
	other := newTestCA(t)
	key, leafDER, _ := other.leaf(t, goodIdentity, goodIssuer) // signed by another CA
	bundle := signBundle(t, []byte("checksums\n"), key, [][]byte{leafDER})
	if _, err := Verify(bundle, []byte("checksums\n"), VerifyOptions{Roots: rootsFor(ca), RekorKeys: testRekorKeys()}); err == nil {
		t.Error("a chain that does not reach the trust root was accepted")
	}
}

func TestVerifyRefusesATamperedMessage(t *testing.T) {
	ca := newTestCA(t)
	key, leafDER, _ := ca.leaf(t, goodIdentity, goodIssuer)
	bundle := signBundle(t, []byte("checksums\n"), key, [][]byte{leafDER})
	if _, err := Verify(bundle, []byte("tampered\n"), VerifyOptions{Roots: rootsFor(ca), RekorKeys: testRekorKeys()}); err == nil {
		t.Error("a bundle over a different message was accepted")
	}
}

func TestVerifyRefusesAnUnsignedBundle(t *testing.T) {
	ca := newTestCA(t)
	_, leafDER, _ := ca.leaf(t, goodIdentity, goodIssuer)
	// a bundle whose signature does not verify (wrong key)
	otherKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	bundle := signBundle(t, []byte("checksums\n"), otherKey, [][]byte{leafDER})
	if _, err := Verify(bundle, []byte("checksums\n"), VerifyOptions{Roots: rootsFor(ca), RekorKeys: testRekorKeys()}); err == nil {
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

// #1056 P3-11: a `..` member is refused even when the archive also has a valid cirak member (the name check alone decides,
// not the later "no cirak member").
func TestExtractRefusesADotDotMemberBesideAValidOne(t *testing.T) {
	for _, bad := range []string{"../cirak", "a/../../cirak", "x/.."} {
		archive := tarArchive(t, []tarEntry{{name: bad, mode: 0o644, body: "x"}, {name: "cirak", mode: 0o755, body: "binary"}})
		if _, err := Extract(archive); err == nil || !strings.Contains(err.Error(), "unsafe member") {
			t.Errorf("%q beside a valid cirak: %v", bad, err)
		}
	}
}

// #1057 P3-5: the cirak member must be a regular file (a directory named cirak is no binary), and there is exactly one.
func TestExtractRefusesACirakThatIsNotOneRegularFile(t *testing.T) {
	for name, entries := range map[string][]tarEntry{
		"directory": {{name: "cirak", mode: 0o755, typeflag: tar.TypeDir}},
		"empty":     {{name: "cirak", mode: 0o755, body: ""}},
		"twice":     {{name: "cirak", mode: 0o755, body: "one"}, {name: "cirak", mode: 0o755, body: "two"}},
	} {
		if _, err := Extract(tarArchive(t, entries)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// #1057 P3-5: every member is bounded, not only cirak (a skipped member over the bound is refused, so a signed archive cannot
// make the client decompress without limit while it skips).
func TestExtractBoundsEveryMember(t *testing.T) {
	old := MaxBinaryBytes
	MaxBinaryBytes = 16
	defer func() { MaxBinaryBytes = old }()
	archive := tarArchive(t, []tarEntry{{name: "README.md", mode: 0o644, body: strings.Repeat("r", 17)}, {name: "cirak", mode: 0o755, body: "bin"}})
	if _, err := Extract(archive); err == nil || !strings.Contains(err.Error(), "bound") {
		t.Fatalf("an oversized skipped member: %v", err)
	}
}

// #1057 P3-7: the leaf must carry the code-signing usage.
func TestVerifyRefusesALeafWithoutCodeSigning(t *testing.T) {
	ca := newTestCA(t)
	key, leafDER, _ := ca.leafWith(t, goodIdentity, goodIssuer, func(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth} })
	msg := []byte("checksums\n")
	if _, err := Verify(signBundle(t, msg, key, [][]byte{leafDER}), msg, VerifyOptions{Roots: rootsFor(ca), RekorKeys: testRekorKeys()}); err == nil {
		t.Fatal("a leaf without the code-signing usage verified")
	}
}

// #1056 P1-2: a ten-minute leaf (as Fulcio issues) verifies days later through its tlog time, and is refused when the tlog
// time lies outside its window; the legacy v0.2 chain shape is still read.
func TestVerifyChecksTheChainAtTheTlogTime(t *testing.T) {
	ca := newTestCA(t)
	signed := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
	key, leafDER, _ := ca.leafWith(t, goodIdentity, goodIssuer, func(c *x509.Certificate) {
		c.NotBefore, c.NotAfter = signed.Add(-time.Minute), signed.Add(9*time.Minute)
	})
	msg := []byte("checksums\n")
	opt := VerifyOptions{Roots: rootsFor(ca), RekorKeys: testRekorKeys()}
	for _, legacy := range []bool{false, true} {
		v, err := Verify(signBundleWith(t, msg, key, [][]byte{leafDER}, releasetest.Options{IntegratedTime: signed, LegacyChain: legacy}), msg, opt)
		if err != nil || !v.SignedAt.Equal(signed) {
			t.Fatalf("legacy=%v: a ten-minute leaf signed 48 h ago: %v %+v", legacy, err, v)
		}
	}
	for _, at := range []time.Time{signed.Add(time.Hour), signed.Add(-time.Hour), time.Now().Add(time.Hour)} {
		if _, err := Verify(signBundleWith(t, msg, key, [][]byte{leafDER}, releasetest.Options{IntegratedTime: at}), msg, opt); err == nil {
			t.Errorf("a tlog time %v outside the leaf window (or in the future) verified", at)
		}
	}
	if _, err := Verify(signBundleWith(t, msg, key, [][]byte{leafDER}, releasetest.Options{NoTlog: true}), msg, opt); err == nil {
		t.Error("a bundle without a tlog entry verified")
	}
	other, _ := releasetest.NewLog()
	foreign, err := other.Bundle(msg, key, leafDER, nil, releasetest.Options{IntegratedTime: signed})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(foreign, msg, opt); err == nil {
		t.Error("an entry of an untrusted log verified")
	}
}

// Each tlog check alone (mutants of #1067): a validly signed entry whose body names another digest, another signature or
// another certificate, or whose kind is not hashedrekord, is refused; so is an entry later than the local clock, and one
// integrated before its log key was trusted.
func TestVerifyBindsEachPartOfTheTlogEntry(t *testing.T) {
	ca := newTestCA(t)
	key, leafDER, _ := ca.leaf(t, goodIdentity, goodIssuer)
	_, otherLeaf, _ := ca.leaf(t, goodIdentity, goodIssuer)
	msg := []byte("checksums\n")
	opt := VerifyOptions{Roots: rootsFor(ca), RekorKeys: testRekorKeys()}
	other := sha256.Sum256([]byte("other\n"))
	otherSig, err := ecdsa.SignASN1(rand.Reader, key, other[:])
	if err != nil {
		t.Fatal(err)
	}
	for name, o := range map[string]releasetest.Options{
		"another digest":      {BodyDigest: other[:]},
		"another signature":   {BodySignature: otherSig},
		"another certificate": {BodyCertDER: otherLeaf},
		"another kind":        {EntryKind: "dsse"},
	} {
		if _, err := Verify(signBundleWith(t, msg, key, [][]byte{leafDER}, o), msg, opt); err == nil {
			t.Errorf("%s: verified", name)
		}
	}
	// the leaf is valid for the next two hours: an entry one hour ahead is inside it, but later than the clock.
	futureKey, futureLeaf, _ := ca.leafWith(t, goodIdentity, goodIssuer, func(c *x509.Certificate) { c.NotAfter = time.Now().Add(2 * time.Hour) })
	if _, err := Verify(signBundleWith(t, msg, futureKey, [][]byte{futureLeaf}, releasetest.Options{IntegratedTime: time.Now().Add(time.Hour)}), msg, opt); err == nil || !strings.Contains(err.Error(), "future") {
		t.Errorf("an entry an hour ahead of the clock: %v", err)
	}
	late := map[string]RekorKey{string(testLog.ID()): {Key: testLog.PublicKey(), Start: time.Now().Add(time.Minute)}}
	if _, err := Verify(signBundle(t, msg, key, [][]byte{leafDER}), msg, VerifyOptions{Roots: rootsFor(ca), RekorKeys: late}); err == nil || !strings.Contains(err.Error(), "predates") {
		t.Errorf("an entry before its key's start: %v", err)
	}
}

// #1075 N4: the members' declared sizes together are bounded, not only each member.
func TestExtractBoundsTheTotalOfAllMembers(t *testing.T) {
	old := MaxTotalBytes
	MaxTotalBytes = 20
	defer func() { MaxTotalBytes = old }()
	big := []tarEntry{{name: "README.md", mode: 0o644, body: strings.Repeat("r", 12)}, {name: "LICENSE", mode: 0o644, body: strings.Repeat("l", 12)}, {name: "cirak", mode: 0o755, body: "bin"}}
	if _, err := Extract(tarArchive(t, big)); err == nil || !strings.Contains(err.Error(), "total") {
		t.Fatalf("members over the total bound were read: %v", err)
	}
	if _, err := Extract(tarArchive(t, []tarEntry{{name: "README.md", mode: 0o644, body: strings.Repeat("r", 12)}, {name: "cirak", mode: 0o755, body: "bin"}})); err != nil {
		t.Fatalf("an archive inside the total bound: %v", err)
	}
}
