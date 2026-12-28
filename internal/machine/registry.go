package machine

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// MaxMachines bounds the file.
const MaxMachines = 16

// maxRegistryFile bounds what is read.
const maxRegistryFile = 64 << 10

// Registry says which key a machine id has. M1.1's registry is a file the owner writes (no pairing yet); M1.2 replaces the source, not the question.
type Registry interface {
	Key(machine string) (ed25519.PublicKey, bool)
}

// Entry is one provisioned machine. PublicKey is 64 hex characters (the Ed25519 public key).
type Entry struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	PublicKey string `json:"public_key"`
	Owner     string `json:"owner,omitempty"`
}

type fileDoc struct {
	Machines []Entry `json:"machines"`
}

// StaticRegistry is a Registry of fixed entries.
type StaticRegistry map[string]ed25519.PublicKey

// Key implements Registry.
func (r StaticRegistry) Key(m string) (ed25519.PublicKey, bool) {
	k, ok := r[m]
	return k, ok
}

// ErrRegistry is the closed refusal of a registry file.
var ErrRegistry = errors.New("machines_registry")

// ParseRegistry reads a registry strictly: one object, unknown keys refused, 1 to MaxMachines distinct machines with a valid id and a 32-byte key, no second owner.
func ParseRegistry(b []byte) (StaticRegistry, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var d fileDoc
	if err := dec.Decode(&d); err != nil {
		return nil, ErrRegistry
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, ErrRegistry
	}
	if len(d.Machines) == 0 || len(d.Machines) > MaxMachines {
		return nil, ErrRegistry
	}
	out := StaticRegistry{}
	for _, e := range d.Machines {
		if !machineIDRE.MatchString(e.ID) || len(e.Name) > 64 {
			return nil, ErrRegistry
		}
		if owner.Check(e.Owner) != nil {
			return nil, ErrRegistry
		}
		k, err := hex.DecodeString(e.PublicKey)
		if err != nil || len(k) != ed25519.PublicKeySize {
			return nil, ErrRegistry
		}
		if !ValidPublicKey(ed25519.PublicKey(k)) { // small-order and non-canonical points are not keys (review #2248 P2-1)
			return nil, ErrRegistry
		}
		if _, dup := out[e.ID]; dup {
			return nil, ErrRegistry
		}
		out[e.ID] = ed25519.PublicKey(k)
	}
	return out, nil
}

// LoadRegistry reads the registry file. It is held to the rule of a private file (regular, the service user's, no group or other bits, one link, every directory above it private):
// a person who can write it can add a machine.
func LoadRegistry(path string) (StaticRegistry, error) {
	if err := projects.CheckCredentialFile(path, "machines.registry_file"); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, ErrRegistry
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxRegistryFile+1))
	if err != nil || len(b) > maxRegistryFile {
		return nil, ErrRegistry
	}
	return ParseRegistry(b)
}
