package machine

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-042 M1.2 (D163): the server's own key, whose fingerprint is in the join command. The machine checks the fingerprint, and the server's signature over a transcript, BEFORE it sends anything
// derived from the code. The key is a private file of the service user; it is made once and never changes under a running join line (a new key is a new fingerprint and every old join line is dead).

const (
	labelJoin   = "cirak-machine-join-v1"         // the server's signature at the first step of a join
	labelServer = "cirak-machine-server-v1"       // the server's signature in the answer to a connect challenge (the pinned key)
	labelProof  = "cirak-machine-join-proof-v1"   // the HMAC under the code
	labelOwn    = "cirak-machine-join-own-v1"     // the machine's proof that it holds the private key it names
	labelCodeID = "cirak-machine-join-code-id-v1" // the public part derived from the code
	labelCodeK  = "cirak-machine-join-code-key-v1"
)

// maxServerKeyFile bounds what is read.
const maxServerKeyFile = 256

var fingerprintRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// ErrServerKey is the closed refusal of the server key file.
var ErrServerKey = errors.New("machines_server_key")

// Fingerprint is the fingerprint of a server key as the join command carries it: "sha256:" and the 64 hex characters of the SHA-256 of the 32-byte public key.
func Fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ValidFingerprint is the shape of a fingerprint.
func ValidFingerprint(s string) bool { return fingerprintRE.MatchString(s) }

// FingerprintEqual compares two fingerprints in constant time.
func FingerprintEqual(a, b string) bool {
	return ValidFingerprint(a) && ValidFingerprint(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// ServerKey is the server's Ed25519 key.
type ServerKey struct{ priv ed25519.PrivateKey }

// NewServerKey makes a key from the system's random source.
func NewServerKey() (*ServerKey, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return &ServerKey{priv: priv}, nil
}

// Public is the public key.
func (k *ServerKey) Public() ed25519.PublicKey { return k.priv.Public().(ed25519.PublicKey) }

// Fingerprint is the fingerprint of the public key.
func (k *ServerKey) Fingerprint() string { return Fingerprint(k.Public()) }

func (k *ServerKey) sign(msg []byte) string { return sign(k.priv, msg) }

// LoadServerKey reads the server key file: a private file (regular, the service user's, no group or other bit, one link, private directories above it) of 64 hex characters (the seed). When the file does not
// exist and create is true it is made, 0600, and never overwritten.
func LoadServerKey(path string, create bool) (*ServerKey, error) {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) && create {
		if err := projects.CheckCredentialDir(path, "machines.server_key_file"); err != nil {
			return nil, err // the directory is private first: a key is never made where it would be refused and left behind (review #2289 P3-5)
		}
		k, err := NewServerKey()
		if err != nil {
			return nil, ErrServerKey
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, ErrServerKey
		}
		if _, err := f.WriteString(hex.EncodeToString(k.priv.Seed()) + "\n"); err != nil || f.Sync() != nil || f.Close() != nil {
			_ = os.Remove(path)
			return nil, ErrServerKey
		}
	}
	if err := projects.CheckCredentialFile(path, "machines.server_key_file"); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, ErrServerKey
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxServerKeyFile+1))
	if err != nil || len(b) > maxServerKeyFile {
		return nil, ErrServerKey
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, ErrServerKey
	}
	return &ServerKey{priv: ed25519.NewKeyFromSeed(seed)}, nil
}

// joinTranscript is what the server signs at the first step of a join: a fixed label, the machine's nonce, the server's own nonce and the host name the machine dialed (the server refuses a name that
// is not its own). A relay that forwards the machine's hello to the real server gets a signature over the relay's own host name, which the machine, holding the name it typed, refuses.
func joinTranscript(mnonce, snonce, host string) []byte {
	return []byte(labelJoin + "\x00" + mnonce + "\x00" + snonce + "\x00" + host)
}

// serverTranscript is what the server signs in the answer to a connect challenge, so that a machine that pinned the key knows it is the same server before it signs (the pinned key).
func serverTranscript(machine, mnonce, challenge, host string) []byte {
	return []byte(labelServer + "\x00" + machine + "\x00" + mnonce + "\x00" + challenge + "\x00" + host)
}
