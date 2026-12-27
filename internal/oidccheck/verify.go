package oidccheck

import (
	"bytes"
	"encoding/json"
	"errors"
)

// VerifyIDToken is the signature check of the checker, for the gate's own login (LOGIN-L1): token is a compact JWS and keySet the provider's JWKS document. Only RS256 and ES256 are
// accepted (`none`, the HMAC family and everything else are refused whatever the key set holds). It returns the token's claims; checking them (issuer, audience, nonce, times) is the caller's
// . The gate and the checker therefore judge a provider by the same code.
func VerifyIDToken(token string, keySet []byte) (map[string]any, error) {
	var set jwks
	dec := json.NewDecoder(bytes.NewReader(keySet))
	if err := dec.Decode(&set); err != nil || len(set.Keys) == 0 || len(set.Keys) > 64 {
		return nil, errors.New("the provider's key set is not a JWKS")
	}
	return verifyJWS(token, set)
}

// KeyIDOf is the `kid` of a compact JWS header ("" when there is none or the token is not a JWS); the gate uses it to refetch the key set once for an unknown key.
func KeyIDOf(token string) string {
	parts := splitJWS(token)
	if parts == nil {
		return ""
	}
	hb, err := b64(parts[0])
	if err != nil {
		return ""
	}
	var h jwsHeader
	if json.Unmarshal(hb, &h) != nil {
		return ""
	}
	return h.Kid
}

// HasKey says whether the key set (JWKS) holds a key with this `kid`.
func HasKey(keySet []byte, kid string) bool {
	var set jwks
	if json.Unmarshal(keySet, &set) != nil {
		return false
	}
	for _, k := range set.Keys {
		if k.Kid == kid {
			return true
		}
	}
	return false
}
