package oidccheck

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
)

// A compact JWS (an ID token) is verified here with the standard library only, and only for the two algorithms an identity provider is accepted with: RS256 and ES256. Every other
// `alg` (`none`, the HMAC family, anything else) is refused whatever the key set holds; that is the whole of the algorithm-confusion defence, and it is the checker's row `id_token_signature`.

var (
	errMalformed = errors.New("the token is not a compact JWS")
	errAlg       = errors.New("the token's alg is not RS256 or ES256")
	errKey       = errors.New("no key of the provider's key set matches the token")
	errSig       = errors.New("the signature does not verify")
)

type jwsHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

// jwk is one key of a JWKS (RFC 7517), as much of it as the two algorithms need.
type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

type jwks struct {
	Keys []jwk `json:"keys"`
}

func splitJWS(token string) []string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(token) > 64<<10 {
		return nil
	}
	return parts
}

func b64(s string) ([]byte, error) { return base64.RawURLEncoding.DecodeString(s) }

// verifyJWS checks the signature of token against the key set and returns its claims as a generic object. A token with a missing or unknown `kid` is matched only when the key set has exactly
// one signing key of the token's type.
func verifyJWS(token string, set jwks) (map[string]any, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || len(token) > 64<<10 {
		return nil, errMalformed
	}
	hb, err := b64(parts[0])
	if err != nil {
		return nil, errMalformed
	}
	var h jwsHeader
	if json.Unmarshal(hb, &h) != nil {
		return nil, errMalformed
	}
	if h.Alg != "RS256" && h.Alg != "ES256" {
		return nil, errAlg
	}
	sig, err := b64(parts[2])
	if err != nil {
		return nil, errMalformed
	}
	var cands []jwk
	for _, k := range set.Keys {
		if k.Use == "enc" {
			continue
		}
		if h.Alg == "RS256" && k.Kty != "RSA" || h.Alg == "ES256" && k.Kty != "EC" {
			continue
		}
		if k.Alg != "" && k.Alg != h.Alg {
			continue
		}
		if h.Kid != "" && k.Kid != h.Kid {
			continue
		}
		cands = append(cands, k)
	}
	if len(cands) == 0 || h.Kid == "" && len(cands) != 1 {
		return nil, errKey
	}
	signed := []byte(parts[0] + "." + parts[1])
	sum := sha256.Sum256(signed)
	ok := false
	for _, k := range cands {
		if verifyOne(h.Alg, k, sum[:], sig) {
			ok = true
			break
		}
	}
	if !ok {
		return nil, errSig
	}
	pb, err := b64(parts[1])
	if err != nil {
		return nil, errMalformed
	}
	var claims map[string]any
	if json.Unmarshal(pb, &claims) != nil {
		return nil, errMalformed
	}
	return claims, nil
}

func verifyOne(alg string, k jwk, sum, sig []byte) bool {
	switch alg {
	case "RS256":
		nb, err1 := b64(k.N)
		eb, err2 := b64(k.E)
		if err1 != nil || err2 != nil || len(nb) < 256 || len(eb) == 0 || len(eb) > 4 { // at least 2048 bits
			return false
		}
		e := 0
		for _, c := range eb {
			e = e<<8 | int(c)
		}
		pub := &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: e}
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum, sig) == nil
	case "ES256":
		if k.Crv != "P-256" || len(sig) != 64 {
			return false
		}
		xb, err1 := b64(k.X)
		yb, err2 := b64(k.Y)
		if err1 != nil || err2 != nil {
			return false
		}
		pub := &ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(xb), Y: new(big.Int).SetBytes(yb)}
		if !pub.Curve.IsOnCurve(pub.X, pub.Y) {
			return false
		}
		return ecdsa.Verify(pub, sum, new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
	}
	return false
}
