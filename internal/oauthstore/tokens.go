package oauthstore

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"io"
	"strings"
)

// Token prefixes make a leaked value recognisable to a secret scanner and impossible to mistake for another kind.
const (
	prefixAccess  = "cat_"
	prefixRefresh = "crt_"
	prefixSecret  = "ccs_"
	prefixGrant   = "gnt_"
	prefixClient  = "cli_"
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// randomText is n random bytes from r in base32 (lower case): 32 bytes are 256 bits.
func randomText(r io.Reader, n int) (string, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return strings.ToLower(b32.EncodeToString(b)), nil
}

// hashOf is the only form of a token, a secret or a code that is ever stored: SHA-256, hex. The values hashed are 256-bit random (not guessable), so no salt is needed; the short pairing
// code is never stored at all (pairing.go keeps it in memory, with a per-process key).
func hashOf(v string) string {
	h := sha256.Sum256([]byte(v))
	return hex.EncodeToString(h[:])
}

func newID(r io.Reader, prefix string) (string, error) {
	t, err := randomText(r, 16) // 26 characters, as every other id of Cirak
	if err != nil {
		return "", err
	}
	return prefix + t[:26], nil
}

func newSecret(r io.Reader, prefix string) (string, error) {
	t, err := randomText(r, 32)
	if err != nil {
		return "", err
	}
	return prefix + t, nil
}

// IsAccessToken says whether v has the shape of an access token (the prefix every access token has): a credential of another kind is not looked up in the store.
func IsAccessToken(v string) bool { return strings.HasPrefix(v, prefixAccess) }
