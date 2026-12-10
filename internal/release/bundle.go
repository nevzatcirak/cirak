package release

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// The Sigstore bundle protobuf, as cosign's `--bundle` writes it (protojson, camelCase).
// The certificates arrive as base64 DER in rawBytes, the signature as raw r||s bytes.

type bundle struct {
	MediaType            string               `json:"mediaType"`
	VerificationMaterial verificationMaterial `json:"verificationMaterial"`
	MessageSignature     messageSignature     `json:"messageSignature"`
}

type verificationMaterial struct {
	X509CertificateChain x509CertificateChain `json:"x509CertificateChain"`
}

type x509CertificateChain struct {
	Certificates []certificate `json:"certificates"`
}

type certificate struct {
	RawBytes string `json:"rawBytes"`
}

type messageSignature struct {
	MessageDigest messageDigest `json:"messageDigest"`
	Signature     string        `json:"signature"`
}

type messageDigest struct {
	Algorithm string `json:"algorithm"`
	Digest    string `json:"digest"`
}

// parsedBundle is the decoded bundle with all base64 material resolved to bytes.
type parsedBundle struct {
	certs     [][]byte // DER, leaf first
	digest    []byte   // the message digest the signature covers
	alg       string   // the digest algorithm name (SHA2_256)
	signature []byte   // the raw ECDSA signature (r||s)
}

// parseBundle decodes a Sigstore bundle JSON. It requires a message signature and an
// X.509 certificate chain; a bundle with neither is refused.
func parseBundle(data []byte) (*parsedBundle, error) {
	var b bundle
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("release: the sigstore bundle is not valid JSON: %w", err)
	}
	if !strings.HasPrefix(b.MediaType, "application/vnd.dev.sigstore.bundle+json") {
		return nil, fmt.Errorf("release: the file is not a sigstore bundle")
	}
	if len(b.VerificationMaterial.X509CertificateChain.Certificates) == 0 {
		return nil, fmt.Errorf("release: the sigstore bundle has no certificate chain")
	}
	out := &parsedBundle{}
	for _, c := range b.VerificationMaterial.X509CertificateChain.Certificates {
		der, err := base64.StdEncoding.DecodeString(c.RawBytes)
		if err != nil {
			return nil, fmt.Errorf("release: a bundle certificate is not base64: %w", err)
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
	return out, nil
}
