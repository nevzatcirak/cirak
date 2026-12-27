package oidccheck

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
)

func e64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func ecKey(t *testing.T, kid string) (*ecdsa.PrivateKey, jwk) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k, jwk{Kty: "EC", Crv: "P-256", Kid: kid, Use: "sig", X: e64(k.X.FillBytes(make([]byte, 32))), Y: e64(k.Y.FillBytes(make([]byte, 32)))}
}

func signES(t *testing.T, k *ecdsa.PrivateKey, hdr map[string]string, claims map[string]any) string {
	t.Helper()
	hb, _ := json.Marshal(hdr)
	cb, _ := json.Marshal(claims)
	in := e64(hb) + "." + e64(cb)
	sum := sha256.Sum256([]byte(in))
	r, s, _ := ecdsa.Sign(rand.Reader, k, sum[:])
	return in + "." + e64(append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...))
}

func TestVerifyJWSAcceptsOnlyTheTwoAlgorithmsAndAKeyOfTheSet(t *testing.T) {
	k, pub := ecKey(t, "k1")
	_, other := ecKey(t, "k2")
	set := jwks{Keys: []jwk{pub}}
	claims := map[string]any{"sub": "u"}
	good := signES(t, k, map[string]string{"alg": "ES256", "kid": "k1"}, claims)
	if got, err := verifyJWS(good, set); err != nil || got["sub"] != "u" {
		t.Fatalf("a good token: %v %v", got, err)
	}
	parts := strings.Split(good, ".")
	tampered := parts[0] + "." + e64([]byte(`{"sub":"admin"}`)) + "." + parts[2]
	cases := []struct {
		name  string
		token string
		set   jwks
		want  error
	}{
		{"alg none", e64([]byte(`{"alg":"none","kid":"k1"}`)) + "." + parts[1] + ".", set, errAlg},
		{"alg HS256", e64([]byte(`{"alg":"HS256","kid":"k1"}`)) + "." + parts[1] + "." + parts[2], set, errAlg},
		{"alg RS512", e64([]byte(`{"alg":"RS512","kid":"k1"}`)) + "." + parts[1] + "." + parts[2], set, errAlg},
		{"alg in lower case", e64([]byte(`{"alg":"es256","kid":"k1"}`)) + "." + parts[1] + "." + parts[2], set, errAlg},
		{"a tampered payload", tampered, set, errSig},
		{"an unknown kid", signES(t, k, map[string]string{"alg": "ES256", "kid": "zzz"}, claims), set, errKey},
		{"a key of another pair", good, jwks{Keys: []jwk{other}}, errKey},
		{"the same kid, another key", good, jwks{Keys: []jwk{{Kty: "EC", Crv: "P-256", Kid: "k1", Use: "sig", X: other.X, Y: other.Y}}}, errSig},
		{"two keys and no kid", signES(t, k, map[string]string{"alg": "ES256"}, claims), jwks{Keys: []jwk{pub, other}}, errKey},
		{"an encryption key only", good, jwks{Keys: []jwk{{Kty: "EC", Crv: "P-256", Kid: "k1", Use: "enc", X: pub.X, Y: pub.Y}}}, errKey},
		{"a key that names another alg", good, jwks{Keys: []jwk{{Kty: "EC", Crv: "P-256", Kid: "k1", Alg: "RS256", X: pub.X, Y: pub.Y}}}, errKey},
		{"not three parts", "a.b", set, errMalformed},
		{"a token over the bound", strings.Repeat("a", 65<<10) + ".b.c", set, errMalformed},
	}
	for _, c := range cases {
		if _, err := verifyJWS(c.token, c.set); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}
	// a single signing key and no kid is matched
	if _, err := verifyJWS(signES(t, k, map[string]string{"alg": "ES256"}, claims), set); err != nil {
		t.Errorf("one key, no kid: %v", err)
	}
	// a signature of the wrong length
	short := parts[0] + "." + parts[1] + "." + e64(make([]byte, 63))
	if _, err := verifyJWS(short, set); !errors.Is(err, errSig) {
		t.Errorf("a short signature: %v", err)
	}
	// a point that is not on the curve
	off := jwk{Kty: "EC", Crv: "P-256", Kid: "k1", Use: "sig", X: e64([]byte{1}), Y: e64([]byte{1})}
	if _, err := verifyJWS(good, jwks{Keys: []jwk{off}}); !errors.Is(err, errSig) {
		t.Errorf("an off-curve key: %v", err)
	}
}

func TestVerifyJWSRSAKeysNeed2048BitsAndTheRightSignature(t *testing.T) {
	small, _ := rsa.GenerateKey(rand.Reader, 1024)
	big2, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(k *rsa.PrivateKey) (jwk, string) {
		pub := jwk{Kty: "RSA", Kid: "r1", Use: "sig", N: e64(k.N.Bytes()), E: e64(big.NewInt(int64(k.E)).Bytes())}
		in := e64([]byte(`{"alg":"RS256","kid":"r1"}`)) + "." + e64([]byte(`{"sub":"u"}`))
		sum := sha256.Sum256([]byte(in))
		sig, _ := rsa.SignPKCS1v15(rand.Reader, k, 5, sum[:]) // crypto.SHA256 == 5
		return pub, in + "." + e64(sig)
	}
	pub, tok := mk(big2)
	if _, err := verifyJWS(tok, jwks{Keys: []jwk{pub}}); err != nil {
		t.Fatalf("a 2048-bit key: %v", err)
	}
	spub, stok := mk(small)
	if _, err := verifyJWS(stok, jwks{Keys: []jwk{spub}}); !errors.Is(err, errSig) {
		t.Errorf("a 1024-bit key: %v", err)
	}
	if _, err := verifyJWS(tok, jwks{Keys: []jwk{spub}}); err == nil {
		t.Error("a token of one key verified with another")
	}
}
