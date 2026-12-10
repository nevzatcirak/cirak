package release

import (
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"time"
)

// ADR-032 S3 step 2: the trust root is embedded in the binary (the Fulcio root and its
// intermediate), so an upgrade never fetches a root over the network; the root material
// is refreshed only by a new signed release. The certificates are the public Sigstore
// Fulcio CA (v1) and its intermediate, the same material cosign distributes; they are
// public trust anchors, not secrets.

// fulcioRootV1 is the Sigstore Fulcio root CA certificate (v1), PEM.
const fulcioRootV1 = `-----BEGIN CERTIFICATE-----
MIIB9zCCAXygAwIBAgIUALZNAPFdxHPwjeDloDwyYChAO/4wCgYIKoZIzj0EAwMw
KjEVMBMGA1UEChMMc2lnc3RvcmUuZGV2MREwDwYDVQQDEwhzaWdzdG9yZTAeFw0y
MTEwMDcxMzU2NTlaFw0zMTEwMDUxMzU2NThaMCoxFTATBgNVBAoTDHNpZ3N0b3Jl
LmRldjERMA8GA1UEAxMIc2lnc3RvcmUwdjAQBgcqhkjOPQIBBgUrgQQAIgNiAAT7
XeFT4rb3PQGwS4IajtLk3/OlnpgangaBclYpsYBr5i+4ynB07ceb3LP0OIOZdxex
X69c5iVuyJRQ+Hz05yi+UF3uBWAlHpiS5sh0+H2GHE7SXrk1EC5m1Tr19L9gg92j
YzBhMA4GA1UdDwEB/wQEAwIBBjAPBgNVHRMBAf8EBTADAQH/MB0GA1UdDgQWBBRY
wB5fkUWlZql6zJChkyLQKsXF+jAfBgNVHSMEGDAWgBRYwB5fkUWlZql6zJChkyLQ
KsXF+jAKBggqhkjOPQQDAwNpADBmAjEAj1nHeXZp+13NWBNa+EDsDP8G1WWg1tCM
WP/WHPqpaVo0jhsweNFZgSs0eE7wYI4qAjEA2WB9ot98sIkoF3vZYdd3/VtWB5b9
TNMea7Ix/stJ5TfcLLeABLE4BNJOsQ4vnBHJ
-----END CERTIFICATE-----`

// fulcioIntermediateV1 is the Sigstore Fulcio intermediate CA certificate (v1), PEM.
const fulcioIntermediateV1 = `-----BEGIN CERTIFICATE-----
MIICGjCCAaGgAwIBAgIUALnViVfnU0brJasmRkHrn/UnfaQwCgYIKoZIzj0EAwMw
KjEVMBMGA1UEChMMc2lnc3RvcmUuZGV2MREwDwYDVQQDEwhzaWdzdG9yZTAeFw0y
MjA0MTMyMDA2MTVaFw0zMTEwMDUxMzU2NThaMDcxFTATBgNVBAoTDHNpZ3N0b3Jl
LmRldjEeMBwGA1UEAxMVc2lnc3RvcmUtaW50ZXJtZWRpYXRlMHYwEAYHKoZIzj0C
AQYFK4EEACIDYgAE8RVS/ysH+NOvuDZyPIZtilgUF9NlarYpAd9HP1vBBH1U5CV7
7LSS7s0ZiH4nE7Hv7ptS6LvvR/STk798LVgMzLlJ4HeIfF3tHSaexLcYpSASr1kS
0N/RgBJz/9jWCiXno3sweTAOBgNVHQ8BAf8EBAMCAQYwEwYDVR0lBAwwCgYIKwYB
BQUHAwMwEgYDVR0TAQH/BAgwBgEB/wIBADAdBgNVHQ4EFgQU39Ppz1YkEZb5qNjp
KFWixi4YZD8wHwYDVR0jBBgwFoAUWMAeX5FFpWapesyQoZMi0CrFxfowCgYIKoZI
zj0EAwMDZwAwZAIwPCsQK4DYiZYDPIaDi5HFKnfxXx6ASSVmERfsynYBiX2X6SJR
nZU84/9DZdnFvvxmAjBOt6QpBlc4J/0DxvkTCqpclvziL6BCCPnjdlIB3Pu3BxsP
mygUY7Ii2zbdCdliiow=
-----END CERTIFICATE-----`

// DefaultRoots returns the embedded trust root pool (the Fulcio root CA).
func DefaultRoots() (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(fulcioRootV1)) {
		return nil, fmt.Errorf("release: the embedded Fulcio root certificate cannot be parsed")
	}
	return pool, nil
}

// DefaultIntermediates returns the embedded intermediate pool (the Fulcio intermediate CA).
func DefaultIntermediates() (*x509.CertPool, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM([]byte(fulcioIntermediateV1)) {
		return nil, fmt.Errorf("release: the embedded Fulcio intermediate certificate cannot be parsed")
	}
	return pool, nil
}

// rekorV1Key is the public key of the Sigstore Rekor log (https://rekor.sigstore.dev, ECDSA P-256), DER SubjectPublicKeyInfo
// in base64, from the public Sigstore trusted root (tlogs[0], valid from 2021-01-12T11:53:27Z). Its key ID (sha256 of the DER)
// is wNI9atQGlz+VWfO6LRygH4QUfY/8W4RFwiT5i5WRgB0=. Verify checks a tlog entry's signed entry timestamp with it; like the Fulcio
// certificates it is a public trust anchor refreshed only by a new signed release.
const rekorV1Key = "MFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE2G2Y+2tabdTV5BcGiBIx0a9fAFwrkBbmLSGtks4L3qX6yYY0zufBnhC8Ur/iy55GhWP/9A/bY2LhC30M9+RYtw=="

// rekorV1Start is the start of the Rekor key's validity in the trusted root; an entry integrated before it is refused.
var rekorV1Start = time.Date(2021, 1, 12, 11, 53, 27, 0, time.UTC)

// RekorKey is one trusted transparency log key: an entry signed by it is accepted when integrated at or after Start.
type RekorKey struct {
	Key   *ecdsa.PublicKey
	Start time.Time
}

// RekorKeyID is the key ID of a log key as a bundle names it: the sha256 of its DER SubjectPublicKeyInfo.
func RekorKeyID(pub *ecdsa.PublicKey) ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(der)
	return sum[:], nil
}

// DefaultRekorKeys returns the embedded Rekor key, by key ID.
func DefaultRekorKeys() (map[string]RekorKey, error) {
	der, err := base64.StdEncoding.DecodeString(rekorV1Key)
	if err != nil {
		return nil, fmt.Errorf("release: the embedded Rekor key cannot be decoded")
	}
	k, err := x509.ParsePKIXPublicKey(der)
	pub, ok := k.(*ecdsa.PublicKey)
	if err != nil || !ok {
		return nil, fmt.Errorf("release: the embedded Rekor key is not an ECDSA key")
	}
	id := sha256.Sum256(der)
	return map[string]RekorKey{string(id[:]): {Key: pub, Start: rekorV1Start}}, nil
}
