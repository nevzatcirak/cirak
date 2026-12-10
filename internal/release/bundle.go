package release

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
)

// The Sigstore bundle protobuf, as cosign's `--bundle` writes it (protojson, camelCase). cosign v3 (the release workflow's
// signer) writes bundle v0.3: the leaf in `certificate` (one DER certificate; the chain is the trust root's), the signature
// as ASN.1 DER, and the Rekor tlog entry whose signed entry timestamp proves when the short-lived leaf signed. The v0.1 and
// v0.2 shape (`x509CertificateChain`, leaf first) is read as well.

// bundleMediaTypes is the closed set of media types read; any other is "not a sigstore bundle".
var bundleMediaTypes = map[string]bool{
	"application/vnd.dev.sigstore.bundle+json;version=0.1": true,
	"application/vnd.dev.sigstore.bundle+json;version=0.2": true,
	"application/vnd.dev.sigstore.bundle.v0.3+json":        true,
}

type bundle struct {
	MediaType            string               `json:"mediaType"`
	VerificationMaterial verificationMaterial `json:"verificationMaterial"`
	MessageSignature     messageSignature     `json:"messageSignature"`
}

type verificationMaterial struct {
	Certificate          *certificate          `json:"certificate"`
	X509CertificateChain *x509CertificateChain `json:"x509CertificateChain"`
	TlogEntries          []tlogEntry           `json:"tlogEntries"`
}

type x509CertificateChain struct {
	Certificates []certificate `json:"certificates"`
}

type certificate struct {
	RawBytes string `json:"rawBytes"`
}

type tlogEntry struct {
	LogIndex          string   `json:"logIndex"`
	LogID             logID    `json:"logId"`
	KindVersion       kindV    `json:"kindVersion"`
	IntegratedTime    string   `json:"integratedTime"`
	InclusionPromise  *promise `json:"inclusionPromise"`
	CanonicalizedBody string   `json:"canonicalizedBody"`
}

type logID struct {
	KeyID string `json:"keyId"`
}

type kindV struct {
	Kind    string `json:"kind"`
	Version string `json:"version"`
}

type promise struct {
	SignedEntryTimestamp string `json:"signedEntryTimestamp"`
}

type messageSignature struct {
	MessageDigest messageDigest `json:"messageDigest"`
	Signature     string        `json:"signature"`
}

type messageDigest struct {
	Algorithm string `json:"algorithm"`
	Digest    string `json:"digest"`
}

// parsedTlog is one tlog entry with its numbers and base64 material resolved.
type parsedTlog struct {
	logIndex       int64
	logID          []byte // the Rekor key ID: sha256 of the log's DER public key
	kind, version  string
	integratedTime int64
	set            []byte // the signed entry timestamp (ASN.1 ECDSA), nil when the bundle has none
	bodyB64        string // the canonicalized body as the bundle carries it (what the SET signs)
	body           []byte
}

// parsedBundle is the decoded bundle with all base64 material resolved to bytes.
type parsedBundle struct {
	certs     [][]byte // DER, leaf first
	digest    []byte   // the message digest the signature covers
	alg       string   // the digest algorithm name (SHA2_256)
	signature []byte   // the ECDSA signature (ASN.1 DER)
	tlogs     []parsedTlog
}

// parseBundle decodes a Sigstore bundle JSON. It requires a known media type, a message signature and a leaf
// certificate; the tlog entries are decoded here and checked by Verify.
func parseBundle(data []byte) (*parsedBundle, error) {
	var b bundle
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("release: the sigstore bundle is not valid JSON: %w", err)
	}
	if !bundleMediaTypes[b.MediaType] {
		return nil, fmt.Errorf("release: the file is not a sigstore bundle")
	}
	out := &parsedBundle{}
	var certs []certificate
	switch vm := b.VerificationMaterial; {
	case vm.Certificate != nil:
		certs = []certificate{*vm.Certificate}
	case vm.X509CertificateChain != nil:
		certs = vm.X509CertificateChain.Certificates
	}
	if len(certs) == 0 {
		return nil, fmt.Errorf("release: the sigstore bundle has no certificate")
	}
	for _, c := range certs {
		der, err := base64.StdEncoding.DecodeString(c.RawBytes)
		if err != nil || len(der) == 0 {
			return nil, fmt.Errorf("release: a bundle certificate is missing or not base64")
		}
		out.certs = append(out.certs, der)
	}
	sig, err := base64.StdEncoding.DecodeString(b.MessageSignature.Signature)
	if err != nil || len(sig) == 0 {
		return nil, fmt.Errorf("release: the bundle signature is missing or not base64")
	}
	out.signature = sig
	if b.MessageSignature.MessageDigest.Algorithm != "" {
		dig, err := base64.StdEncoding.DecodeString(b.MessageSignature.MessageDigest.Digest)
		if err != nil {
			return nil, fmt.Errorf("release: the bundle message digest is not base64: %w", err)
		}
		out.digest = dig
		out.alg = b.MessageSignature.MessageDigest.Algorithm
	}
	for _, e := range b.VerificationMaterial.TlogEntries {
		pt, err := parseTlog(e)
		if err != nil {
			return nil, err
		}
		out.tlogs = append(out.tlogs, pt)
	}
	return out, nil
}

func parseTlog(e tlogEntry) (parsedTlog, error) {
	bad := func(what string) (parsedTlog, error) {
		return parsedTlog{}, fmt.Errorf("release: the bundle's tlog entry has an invalid %s", what)
	}
	var pt parsedTlog
	var err error
	if pt.logIndex, err = strconv.ParseInt(e.LogIndex, 10, 64); err != nil || pt.logIndex < 0 {
		return bad("log index")
	}
	if pt.integratedTime, err = strconv.ParseInt(e.IntegratedTime, 10, 64); err != nil || pt.integratedTime <= 0 {
		return bad("integrated time")
	}
	if pt.logID, err = base64.StdEncoding.DecodeString(e.LogID.KeyID); err != nil || len(pt.logID) == 0 {
		return bad("log ID")
	}
	if pt.body, err = base64.StdEncoding.DecodeString(e.CanonicalizedBody); err != nil || len(pt.body) == 0 {
		return bad("body")
	}
	pt.bodyB64 = e.CanonicalizedBody
	pt.kind, pt.version = e.KindVersion.Kind, e.KindVersion.Version
	if e.InclusionPromise != nil {
		if pt.set, err = base64.StdEncoding.DecodeString(e.InclusionPromise.SignedEntryTimestamp); err != nil {
			return bad("signed entry timestamp")
		}
	}
	return pt, nil
}
