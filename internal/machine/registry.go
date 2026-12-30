package machine

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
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
	// RemoveAfterDays (NODE-N2, ADR-042 A2 section 3): how long the machine may be away before it is removed: 0 is the default (AbsenceDefaultDays), 7, 30, 90, or AbsenceNever (-1).
	RemoveAfterDays int `json:"remove_after_days,omitempty"`
	// AwayS is the seconds the machine has been away while this Bridge was running (the away clock): it stops and starts again at 0 when the machine links, and never counts the Bridge's own downtime.
	AwayS int64 `json:"away_s,omitempty"`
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
	_, m, err := parseEntries(b, false)
	return m, err
}

func parseEntries(b []byte, allowEmpty bool) ([]Entry, StaticRegistry, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var d fileDoc
	if err := dec.Decode(&d); err != nil {
		return nil, nil, ErrRegistry
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, nil, ErrRegistry
	}
	if len(d.Machines) > MaxMachines || len(d.Machines) == 0 && !allowEmpty {
		return nil, nil, ErrRegistry
	}
	out := StaticRegistry{}
	for _, e := range d.Machines {
		if !machineIDRE.MatchString(e.ID) || len(e.Name) > 64 {
			return nil, nil, ErrRegistry
		}
		if owner.Check(e.Owner) != nil || !absenceFieldsOK(e) {
			return nil, nil, ErrRegistry
		}
		k, err := hex.DecodeString(e.PublicKey)
		if err != nil || len(k) != ed25519.PublicKeySize {
			return nil, nil, ErrRegistry
		}
		if !ValidPublicKey(ed25519.PublicKey(k)) { // small-order and non-canonical points are not keys (review #2248 P2-1)
			return nil, nil, ErrRegistry
		}
		if _, dup := out[e.ID]; dup {
			return nil, nil, ErrRegistry
		}
		out[e.ID] = ed25519.PublicKey(k)
	}
	return d.Machines, out, nil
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

// FileRegistry is a Registry that pairing writes (ADR-042 M1.2): the same private file as LoadRegistry reads, rewritten whole and atomically (a private temporary file in the same private directory,
// synced, renamed) at every change, under one lock. A machine is in it only after the owner's last approval by name. It is read at open; a change made by hand while the Bridge runs is not seen.
type FileRegistry struct {
	path    string
	mu      sync.RWMutex
	entries []Entry
	keys    StaticRegistry
}

// ErrRegistryFull is the closed refusal of a seventeenth machine.
var ErrRegistryFull = errors.New("machines_registry_full")

// ErrMachineKnown is the closed refusal of an id that is already a machine.
var ErrMachineKnown = errors.New("machines_name_taken")

// OpenFileRegistry opens the registry file. When it does not exist and create is true, an empty one is made (0600, never overwritten); an empty registry is valid here, because pairing fills it.
func OpenFileRegistry(path string, create bool) (*FileRegistry, error) {
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) && create {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, ErrRegistry
		}
		if _, err := f.WriteString("{\"machines\":[]}\n"); err != nil || f.Sync() != nil || f.Close() != nil {
			_ = os.Remove(path)
			return nil, ErrRegistry
		}
	}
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
	entries, keys, err := parseEntries(b, true)
	if err != nil {
		return nil, err
	}
	return &FileRegistry{path: path, entries: entries, keys: keys}, nil
}

// Key implements Registry.
func (r *FileRegistry) Key(m string) (ed25519.PublicKey, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	k, ok := r.keys[m]
	return k, ok
}

// Len is the number of machines.
func (r *FileRegistry) Len() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.entries)
}

// Add adds a machine and writes the file. The id must be new, the key a real one, the owner the fixed one, and there must be room.
func (r *FileRegistry) Add(e Entry) error {
	k, err := hex.DecodeString(e.PublicKey)
	if err != nil || len(k) != ed25519.PublicKeySize || !ValidPublicKey(ed25519.PublicKey(k)) || !machineIDRE.MatchString(e.ID) || len(e.Name) > 64 || owner.Check(e.Owner) != nil || !absenceFieldsOK(e) {
		return ErrRegistry
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, dup := r.keys[e.ID]; dup {
		return ErrMachineKnown
	}
	if len(r.entries) >= MaxMachines {
		return ErrRegistryFull
	}
	next := append(append([]Entry(nil), r.entries...), e)
	if err := r.write(next); err != nil {
		return err
	}
	r.entries = next
	r.keys[e.ID] = ed25519.PublicKey(k)
	return nil
}

// Remove removes a machine and writes the file; false when there was none.
func (r *FileRegistry) Remove(id string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.keys[id]; !ok {
		return false, nil
	}
	var next []Entry
	for _, e := range r.entries {
		if e.ID != id {
			next = append(next, e)
		}
	}
	if err := r.write(next); err != nil {
		return false, err
	}
	r.entries = next
	delete(r.keys, id)
	return true, nil
}

// write replaces the file: a private temporary file beside it, synced, renamed over it, the directory synced. The caller holds the lock.
func (r *FileRegistry) write(entries []Entry) error {
	b, err := json.Marshal(fileDoc{Machines: append([]Entry{}, entries...)})
	if err != nil || len(b) > maxRegistryFile {
		return ErrRegistry
	}
	dir := filepath.Dir(r.path)
	tmp := filepath.Join(dir, "."+filepath.Base(r.path)+".tmp")
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return ErrRegistry
	}
	if _, err := f.Write(append(b, '\n')); err != nil || f.Sync() != nil || f.Close() != nil {
		_ = os.Remove(tmp)
		return ErrRegistry
	}
	if err := os.Rename(tmp, r.path); err != nil {
		_ = os.Remove(tmp)
		return ErrRegistry
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// Entries is a copy of the machines in the registry.
func (r *FileRegistry) Entries() []Entry {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Entry(nil), r.entries...)
}

// SetAbsence writes the time a machine may be away; false when there is no such machine.
func (r *FileRegistry) SetAbsence(id string, days int) (bool, error) {
	if !validChoice(days) {
		return false, ErrAbsenceChoice
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	next := append([]Entry(nil), r.entries...)
	for i := range next {
		if next[i].ID == id {
			if effectiveDays(next[i]) != effectiveDays(Entry{RemoveAfterDays: days}) {
				next[i].AwayS = 0 // a new choice counts from now (FIX-2593 P2-1)
			}
			next[i].RemoveAfterDays = days
			if err := r.write(next); err != nil {
				return false, err
			}
			r.entries = next
			return true, nil
		}
	}
	return false, nil
}

// setAway writes the away clocks (seconds) of the machines named; an id that is no longer a machine is skipped.
func (r *FileRegistry) setAway(away map[string]int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := append([]Entry(nil), r.entries...)
	changed := false
	for i := range next {
		if s, ok := away[next[i].ID]; ok && s != next[i].AwayS {
			next[i].AwayS, changed = s, true
		}
	}
	if !changed {
		return nil
	}
	if err := r.write(next); err != nil {
		return err
	}
	r.entries = next
	return nil
}
