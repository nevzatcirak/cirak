package release

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"time"
)

// VerifyOptions pins what Verify accepts. Identity and Issuer are the release workflow's
// pin; Roots overrides the embedded Fulcio trust root so a test can sign with its own CA
// (nil uses DefaultRoots).
type VerifyOptions struct {
	Identity *regexp.Regexp
	Issuer   string
	Roots    *x509.CertPool
	// Now is the verification time (nil: time.Now). Tests pin it so a fixture
	// certificate's validity window is stable.
	Now time.Time
}

// oidIssuer is the Fulcio OIDC issuer extension (1.3.6.1.4.1.57264.1.1), the one place a
// certificate carries its issuer. cosign reads it as a UTF8String.
var oidIssuer = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 1}

// Verify verifies a Sigstore bundle over message, in-process, with no network:
//
//  1. the message digest in the bundle equals sha256(message);
//  2. the leaf certificate's key verifies the bundle signature over that digest;
//  3. the leaf's identity matches Identity (the workflow path and refs/tags/v* pin) and its
//     issuer extension equals Issuer;
//  4. the certificate chain builds to Roots (the embedded Fulcio root by default).
//
// It returns the verified identity and issuer; an error names the first failing check.
func Verify(bundleBytes, message []byte, opt VerifyOptions) (*Verified, error) {
	if opt.Identity == nil {
		opt.Identity = IdentityRegexp
	}
	if opt.Issuer == "" {
		opt.Issuer = Issuer
	}
	pb, err := parseBundle(bundleBytes)
	if err != nil {
		return nil, err
	}
	if len(pb.certs) == 0 {
		return nil, errors.New("release: the bundle has no certificates")
	}
	leaf, err := x509.ParseCertificate(pb.certs[0])
	if err != nil {
		return nil, fmt.Errorf("release: the bundle's leaf certificate cannot be parsed: %w", err)
	}

	// 1. the digest binds the message.
	sum := sha256.Sum256(message)
	if len(pb.digest) > 0 {
		if pb.alg != "" && pb.alg != "SHA2_256" {
			return nil, fmt.Errorf("release: unsupported message digest algorithm %q", pb.alg)
		}
		if !bytes.Equal(pb.digest, sum[:]) {
			return nil, errors.New("release: the bundle digest does not match checksums.txt")
		}
	}

	// 2. the signature over the digest.
	if err := verifySignature(leaf, sum[:], pb.signature); err != nil {
		return nil, err
	}

	// 3. the identity and issuer pins.
	identity, err := matchIdentity(leaf, opt.Identity)
	if err != nil {
		return nil, err
	}
	if err := matchIssuer(leaf, opt.Issuer); err != nil {
		return nil, err
	}

	// 4. the chain to the embedded (or injected) trust root.
	if err := verifyChain(leaf, pb.certs[1:], opt); err != nil {
		return nil, err
	}

	return &Verified{Identity: identity, Issuer: opt.Issuer, Digest: "SHA2_256"}, nil
}

// verifySignature checks an ECDSA signature (r||s) over digest against the certificate's key.
func verifySignature(leaf *x509.Certificate, digest, sig []byte) error {
	pub, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		return fmt.Errorf("release: the leaf certificate key is not ECDSA")
	}
	n := (pub.Curve.Params().BitSize + 7) / 8
	if len(sig) != 2*n {
		return fmt.Errorf("release: the bundle signature has the wrong length for the certificate key")
	}
	r := new(big.Int).SetBytes(sig[:n])
	s := new(big.Int).SetBytes(sig[n:])
	if !ecdsa.Verify(pub, digest, r, s) {
		return errors.New("release: the bundle signature does not verify against the certificate")
	}
	return nil
}

// matchIdentity checks the leaf certificate's SANs against the pinned identity and returns
// the matched one. The GitHub OIDC identity is a URI SAN (the workflow path at the tag ref);
// an email SAN is accepted as a fallback so the check reads both.
func matchIdentity(leaf *x509.Certificate, re *regexp.Regexp) (string, error) {
	var candidates []string
	for _, u := range leaf.URIs {
		candidates = append(candidates, u.String())
		if re.MatchString(u.String()) {
			return u.String(), nil
		}
	}
	for _, e := range leaf.EmailAddresses {
		candidates = append(candidates, e)
		if re.MatchString(e) {
			return e, nil
		}
	}
	if len(candidates) == 0 {
		return "", errors.New("release: the leaf certificate carries no identity (no URI or email subject alternative name)")
	}
	return "", errors.New("release: the certificate identity does not match the release workflow pin")
}

// matchIssuer checks the leaf's Fulcio OIDC issuer extension against the pinned issuer.
func matchIssuer(leaf *x509.Certificate, want string) error {
	for _, ext := range leaf.Extensions {
		if ext.Id.Equal(oidIssuer) {
			var issuer string
			if _, err := asn1.Unmarshal(ext.Value, &issuer); err != nil {
				return errors.New("release: the certificate issuer extension cannot be read")
			}
			if issuer == want {
				return nil
			}
			return fmt.Errorf("release: the certificate issuer %q does not match %q", issuer, want)
		}
	}
	return errors.New("release: the leaf certificate has no OIDC issuer extension")
}

// verifyChain builds the certificate chain to the trust root, checking validity, basic
// constraints and the code-signing usage. The embedded Fulcio intermediate always joins the
// intermediate pool (a bundle may omit it); the roots are the embedded Fulcio root unless
// the caller injected one.
func verifyChain(leaf *x509.Certificate, bundleIntermediates [][]byte, opt VerifyOptions) error {
	roots := opt.Roots
	if roots == nil {
		var err error
		roots, err = DefaultRoots()
		if err != nil {
			return err
		}
	}
	intermediates := x509.NewCertPool()
	intermediates.AppendCertsFromPEM([]byte(fulcioIntermediateV1))
	for _, der := range bundleIntermediates {
		if c, err := x509.ParseCertificate(der); err == nil {
			intermediates.AddCert(c)
		}
	}
	now := opt.Now
	if now.IsZero() {
		now = time.Now()
	}
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:         roots,
		Intermediates: intermediates,
		CurrentTime:   now,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
	}); err != nil {
		return fmt.Errorf("release: the certificate chain does not reach the trust root: %w", err)
	}
	return nil
}
