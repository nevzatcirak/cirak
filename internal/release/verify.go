package release

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"time"
)

// VerifyOptions pins what Verify accepts. Identity and Issuer are the release workflow's pin; Roots and RekorKeys override
// the embedded Fulcio trust root and Rekor key so a test can sign with its own CA and log (nil uses the embedded material).
type VerifyOptions struct {
	Identity  *regexp.Regexp
	Issuer    string
	Roots     *x509.CertPool
	RekorKeys map[string]RekorKey // by key ID (sha256 of the DER public key)
	// Now bounds the tlog time from above (nil: time.Now): an entry integrated later than Now plus a small skew is refused.
	// The certificate chain is checked at the tlog time, never at Now (a Fulcio leaf is valid for ten minutes).
	Now time.Time
}

// maxClockSkew is how far a tlog entry's time may lie ahead of the local clock.
const maxClockSkew = 10 * time.Minute

// The Fulcio OIDC issuer extensions: 1.3.6.1.4.1.57264.1.8 (issuer V2, a DER UTF8String) and the deprecated
// 1.3.6.1.4.1.57264.1.1, whose value is the issuer's raw bytes (not ASN.1). A current Fulcio leaf carries both; V2 decides
// when present.
var (
	oidIssuerV2 = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 8}
	oidIssuer   = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 1}
)

// Verify verifies a Sigstore bundle over message, in-process, with no network:
//
//  1. the message digest in the bundle, when present, equals sha256(message);
//  2. the leaf certificate's key verifies the bundle signature (ASN.1 DER ECDSA) over sha256(message);
//  3. the leaf's identity matches Identity (the workflow path and refs/tags/v* pin) and its issuer extension equals Issuer;
//  4. a tlog entry of a trusted Rekor key carries a signed entry timestamp that verifies, and its hashedrekord body names
//     sha256(message), this signature and this leaf: the entry's integrated time is when the leaf signed;
//  5. the certificate chain builds to Roots (the embedded Fulcio root by default) at that time, with the code-signing usage.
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

	// 4. the tlog entry: when the leaf signed.
	signedAt, err := verifyTlog(pb, leaf, sum[:], opt)
	if err != nil {
		return nil, err
	}

	// 5. the chain to the embedded (or injected) trust root, at the tlog time.
	if err := verifyChain(leaf, pb.certs[1:], opt.Roots, signedAt); err != nil {
		return nil, err
	}

	return &Verified{Identity: identity, Issuer: opt.Issuer, Digest: "SHA2_256", SignedAt: signedAt}, nil
}

// verifySignature checks an ASN.1 DER ECDSA signature over digest against the certificate's key (what cosign and every
// sigstore signer write).
func verifySignature(leaf *x509.Certificate, digest, sig []byte) error {
	pub, ok := leaf.PublicKey.(*ecdsa.PublicKey)
	if !ok {
		return fmt.Errorf("release: the leaf certificate key is not ECDSA")
	}
	if !ecdsa.VerifyASN1(pub, digest, sig) {
		return errors.New("release: the bundle signature does not verify against the certificate")
	}
	return nil
}

// setPayload is the Rekor signed entry timestamp's payload: the canonical JSON (RFC 8785; here the fields in key order,
// no whitespace) of the entry body as base64, the integrated time, the log ID as hex and the log index.
type setPayload struct {
	Body           string `json:"body"`
	IntegratedTime int64  `json:"integratedTime"`
	LogID          string `json:"logID"`
	LogIndex       int64  `json:"logIndex"`
}

// hashedRekord is the part of a hashedrekord v0.0.1 entry body Verify binds.
type hashedRekord struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Spec       struct {
		Data struct {
			Hash struct {
				Algorithm string `json:"algorithm"`
				Value     string `json:"value"`
			} `json:"hash"`
		} `json:"data"`
		Signature struct {
			Content   string `json:"content"`
			PublicKey struct {
				Content string `json:"content"`
			} `json:"publicKey"`
		} `json:"signature"`
	} `json:"spec"`
}

// verifyTlog finds the bundle's entry from a trusted Rekor key and returns its integrated time once the signed entry timestamp
// verifies, the key was valid then, the time is not in the future and inside the leaf's validity, and the body binds this
// message digest, signature and leaf. A bundle with no such entry is refused: nothing else proves when a short-lived leaf signed.
func verifyTlog(pb *parsedBundle, leaf *x509.Certificate, digest []byte, opt VerifyOptions) (time.Time, error) {
	keys := opt.RekorKeys
	if keys == nil {
		var err error
		if keys, err = DefaultRekorKeys(); err != nil {
			return time.Time{}, err
		}
	}
	if len(pb.tlogs) == 0 {
		return time.Time{}, errors.New("release: the bundle has no tlog entry, so the certificate's signing time cannot be proven")
	}
	var e *parsedTlog
	var key RekorKey
	for i := range pb.tlogs {
		if k, ok := keys[string(pb.tlogs[i].logID)]; ok {
			e, key = &pb.tlogs[i], k
			break
		}
	}
	if e == nil {
		return time.Time{}, errors.New("release: the bundle's tlog entry is not from a trusted transparency log")
	}
	if len(e.set) == 0 {
		return time.Time{}, errors.New("release: the bundle's tlog entry has no signed entry timestamp")
	}
	payload, err := json.Marshal(setPayload{Body: e.bodyB64, IntegratedTime: e.integratedTime, LogID: hex.EncodeToString(e.logID), LogIndex: e.logIndex})
	if err != nil {
		return time.Time{}, err
	}
	ps := sha256.Sum256(payload)
	if !ecdsa.VerifyASN1(key.Key, ps[:], e.set) {
		return time.Time{}, errors.New("release: the tlog entry's signed entry timestamp does not verify")
	}
	at := time.Unix(e.integratedTime, 0).UTC()
	now := opt.Now
	if now.IsZero() {
		now = time.Now()
	}
	switch {
	case at.Before(key.Start):
		return time.Time{}, errors.New("release: the tlog entry predates its log key")
	case at.After(now.Add(maxClockSkew)):
		return time.Time{}, errors.New("release: the tlog entry's time is in the future")
	case at.Before(leaf.NotBefore) || at.After(leaf.NotAfter):
		return time.Time{}, errors.New("release: the tlog entry's time is outside the certificate's validity")
	}
	if e.kind != "hashedrekord" || e.version != "0.0.1" {
		return time.Time{}, fmt.Errorf("release: the tlog entry kind %s %s is not read", e.kind, e.version)
	}
	var hr hashedRekord
	if err := json.Unmarshal(e.body, &hr); err != nil || hr.Kind != "hashedrekord" || hr.APIVersion != "0.0.1" {
		return time.Time{}, errors.New("release: the tlog entry body is not a hashedrekord")
	}
	if hr.Spec.Data.Hash.Algorithm != "sha256" || hr.Spec.Data.Hash.Value != hex.EncodeToString(digest) {
		return time.Time{}, errors.New("release: the tlog entry names another checksums.txt")
	}
	if sig, err := base64.StdEncoding.DecodeString(hr.Spec.Signature.Content); err != nil || !bytes.Equal(sig, pb.signature) {
		return time.Time{}, errors.New("release: the tlog entry names another signature")
	}
	pemBytes, err := base64.StdEncoding.DecodeString(hr.Spec.Signature.PublicKey.Content)
	blk, _ := pem.Decode(pemBytes)
	if err != nil || blk == nil || blk.Type != "CERTIFICATE" || !bytes.Equal(blk.Bytes, leaf.Raw) {
		return time.Time{}, errors.New("release: the tlog entry names another certificate")
	}
	return at, nil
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

// matchIssuer checks the leaf's Fulcio OIDC issuer extension against the pinned issuer: the V2 extension (DER UTF8String)
// when present, otherwise the deprecated one (raw bytes).
func matchIssuer(leaf *x509.Certificate, want string) error {
	issuer, found := "", false
	for _, ext := range leaf.Extensions {
		if ext.Id.Equal(oidIssuerV2) {
			if _, err := asn1.UnmarshalWithParams(ext.Value, &issuer, "utf8"); err != nil {
				return errors.New("release: the certificate issuer extension cannot be read")
			}
			found = true
			break
		}
	}
	if !found {
		for _, ext := range leaf.Extensions {
			if ext.Id.Equal(oidIssuer) {
				issuer, found = string(ext.Value), true
				break
			}
		}
	}
	if !found {
		return errors.New("release: the leaf certificate has no OIDC issuer extension")
	}
	if issuer != want {
		return fmt.Errorf("release: the certificate issuer %q does not match %q", issuer, want)
	}
	return nil
}

// verifyChain builds the certificate chain to the trust root at the signing time, checking validity, basic constraints and
// the code-signing usage. The embedded Fulcio intermediate always joins the intermediate pool (a bundle may omit it); the
// roots are the embedded Fulcio root unless the caller injected one.
func verifyChain(leaf *x509.Certificate, bundleIntermediates [][]byte, roots *x509.CertPool, at time.Time) error {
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
	if _, err := leaf.Verify(x509.VerifyOptions{
		Roots:         roots,
		Intermediates: intermediates,
		CurrentTime:   at,
		KeyUsages:     []x509.ExtKeyUsage{x509.ExtKeyUsageCodeSigning},
	}); err != nil {
		return fmt.Errorf("release: the certificate chain does not reach the trust root: %w", err)
	}
	return nil
}
