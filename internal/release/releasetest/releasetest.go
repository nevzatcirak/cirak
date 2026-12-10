// Package releasetest builds Sigstore bundles in the shape the release workflow's cosign v3 writes (bundle v0.3: one leaf
// `certificate`, an ASN.1 DER signature, a hashedrekord tlog entry with a signed entry timestamp) for the tests of
// internal/release and cmd/cirak, signed by a test CA and a test transparency log. It never touches the network or real
// Sigstore keys; the real v0.1.0-rc.6 release in internal/release/testdata pins the shape against the real thing.
package releasetest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"strconv"
	"time"
)

// Log is a test transparency log: its key signs the entries' signed entry timestamps.
type Log struct {
	key *ecdsa.PrivateKey
	id  []byte
}

// NewLog makes a test log with a fresh P-256 key.
func NewLog() (*Log, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	id := sha256.Sum256(der)
	return &Log{key: key, id: id[:]}, nil
}

// PublicKey is the log's public key; ID its key ID (sha256 of the DER public key), the key of VerifyOptions.RekorKeys.
// (This package does not import internal/release, so the internal tests of that package can use it.)
func (l *Log) PublicKey() *ecdsa.PublicKey { return &l.key.PublicKey }

// ID is the log's key ID.
func (l *Log) ID() []byte { return l.id }

// IssuerExtensions are the Fulcio issuer extensions of a current leaf: the V2 one (DER UTF8String) and the deprecated one
// (the raw bytes).
func IssuerExtensions(issuer string) []pkix.Extension {
	v2, _ := asn1.MarshalWithParams(issuer, "utf8")
	return []pkix.Extension{
		{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 8}, Value: v2},
		{Id: asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 57264, 1, 1}, Value: []byte(issuer)},
	}
}

// Options vary one bundle: the tlog time (zero: now), no tlog entry, the legacy v0.2 chain shape, and (to test each binding
// alone) an entry whose kindVersion, or whose body digest, signature or certificate, differs from the bundle's.
type Options struct {
	IntegratedTime time.Time
	NoTlog         bool
	LegacyChain    bool
	EntryKind      string // kindVersion.kind ("" = hashedrekord)
	BodyDigest     []byte // the body's hash value (nil = sha256 of the message)
	BodySignature  []byte // the body's signature (nil = the bundle's)
	BodyCertDER    []byte // the body's certificate (nil = the leaf)
}

// Bundle signs message with key and returns the bundle JSON: the leaf (and, in the legacy shape, the extra chain) and, unless
// NoTlog, one hashedrekord entry of this log naming sha256(message), the signature and the leaf.
func (l *Log) Bundle(message []byte, key *ecdsa.PrivateKey, leafDER []byte, chain [][]byte, o Options) ([]byte, error) {
	digest := sha256.Sum256(message)
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		return nil, err
	}
	vm := map[string]any{}
	if o.LegacyChain {
		certs := []map[string]string{{"rawBytes": base64.StdEncoding.EncodeToString(leafDER)}}
		for _, c := range chain {
			certs = append(certs, map[string]string{"rawBytes": base64.StdEncoding.EncodeToString(c)})
		}
		vm["x509CertificateChain"] = map[string]any{"certificates": certs}
	} else {
		vm["certificate"] = map[string]string{"rawBytes": base64.StdEncoding.EncodeToString(leafDER)}
	}
	if !o.NoTlog {
		at := o.IntegratedTime
		if at.IsZero() {
			at = time.Now()
		}
		bd, bs, bc := digest[:], sig, leafDER
		if o.BodyDigest != nil {
			bd = o.BodyDigest
		}
		if o.BodySignature != nil {
			bs = o.BodySignature
		}
		if o.BodyCertDER != nil {
			bc = o.BodyCertDER
		}
		kind := o.EntryKind
		if kind == "" {
			kind = "hashedrekord"
		}
		entry, err := l.entry(bd, bs, bc, kind, at.Unix())
		if err != nil {
			return nil, err
		}
		vm["tlogEntries"] = []any{entry}
	}
	media := "application/vnd.dev.sigstore.bundle.v0.3+json"
	if o.LegacyChain {
		media = "application/vnd.dev.sigstore.bundle+json;version=0.2"
	}
	return json.Marshal(map[string]any{
		"mediaType":            media,
		"verificationMaterial": vm,
		"messageSignature": map[string]any{
			"messageDigest": map[string]any{"algorithm": "SHA2_256", "digest": base64.StdEncoding.EncodeToString(digest[:])},
			"signature":     base64.StdEncoding.EncodeToString(sig),
		},
	})
}

func (l *Log) entry(digest, sig, leafDER []byte, kind string, at int64) (map[string]any, error) {
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})
	body, err := json.Marshal(map[string]any{
		"apiVersion": "0.0.1", "kind": "hashedrekord",
		"spec": map[string]any{
			"data":      map[string]any{"hash": map[string]string{"algorithm": "sha256", "value": hex.EncodeToString(digest)}},
			"signature": map[string]any{"content": base64.StdEncoding.EncodeToString(sig), "publicKey": map[string]string{"content": base64.StdEncoding.EncodeToString(certPEM)}},
		},
	})
	if err != nil {
		return nil, err
	}
	bodyB64 := base64.StdEncoding.EncodeToString(body)
	const index = 42
	payload, err := json.Marshal(struct {
		Body           string `json:"body"`
		IntegratedTime int64  `json:"integratedTime"`
		LogID          string `json:"logID"`
		LogIndex       int64  `json:"logIndex"`
	}{bodyB64, at, hex.EncodeToString(l.id), index})
	if err != nil {
		return nil, err
	}
	ps := sha256.Sum256(payload)
	set, err := ecdsa.SignASN1(rand.Reader, l.key, ps[:])
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"logIndex": strconv.Itoa(index), "logId": map[string]string{"keyId": base64.StdEncoding.EncodeToString(l.id)},
		"kindVersion":    map[string]string{"kind": kind, "version": "0.0.1"},
		"integratedTime": strconv.FormatInt(at, 10), "inclusionPromise": map[string]string{"signedEntryTimestamp": base64.StdEncoding.EncodeToString(set)},
		"canonicalizedBody": bodyB64,
	}, nil
}

// Roots is a pool holding one CA certificate (DER).
func Roots(caDER []byte) *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}))
	return pool
}
