// Package oauthstore is the grant store of ADR-039 (S1) as amended by A1 (several people): the clients, the grants and their tokens, kept as hashes only, in one private file,
// replaced atomically, with a lock per grant and an owner on every grant from the first version.
//
// It is used only when auth.mode is both or oauth; the bearer mode never opens it. It has no network code: the endpoints (S2, S3) and the resource check (S4) are other slices.
package oauthstore

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Version is the store's format. A file with another version, a grant without an owner or an unknown field is refused, never read leniently.
const Version = 1

// The lifetimes of ADR-039 section 9 (D75): access token 1 h; refresh token 30 days idle and 90 days absolute.
const (
	AccessLife   = time.Hour
	IdleLife     = 30 * 24 * time.Hour
	AbsoluteLife = 90 * 24 * time.Hour
	// MaxGrantsPerOwner is the number of live grants one owner may hold (A1 section 2: a stolen console cookie must not be able to mint without bound).
	MaxGrantsPerOwner = 3
	maxGrants         = 64
	maxClients        = 8
	maxFileBytes      = 1 << 20
	maxAccessPerGrant = 4
)

// Errors are closed words; none carries a token, a hash or a path of the store's content.
var (
	ErrNotPrivate  = errors.New("oauth store: the file or its directory is not private (0600, owned by this user, directory not writable by others)")
	ErrCorrupt     = errors.New("oauth store: the file is not a valid store")
	ErrNoOwner     = errors.New("oauth store: a grant has no owner, or an owner the configuration does not list")
	ErrUnknown     = errors.New("oauth store: unknown client, grant or token")
	ErrRevoked     = errors.New("oauth store: the grant is revoked")
	ErrExpired     = errors.New("oauth store: the token or the grant has expired")
	ErrTooMany     = errors.New("oauth store: too many grants for this owner")
	ErrPrevious    = errors.New("oauth store: this is the previous refresh token")
	ErrBadRedirect = errors.New("oauth store: redirect URI is not one the client was registered with")
)

type clientRec struct {
	ID         string    `json:"id"`
	SecretHash string    `json:"secret_hash"`
	Redirects  []string  `json:"redirects"`
	Created    time.Time `json:"created"`
}

type tokenRec struct {
	Hash    string    `json:"hash"`
	Expires time.Time `json:"expires"`
}

type grantRec struct {
	ID          string     `json:"id"`
	Owner       string     `json:"owner"`
	ClientID    string     `json:"client_id"`
	Redirect    string     `json:"redirect"`
	Resource    string     `json:"resource"`
	Created     time.Time  `json:"created"`
	LastUsed    time.Time  `json:"last_used"`
	IdleExpires time.Time  `json:"idle_expires"`
	AbsExpires  time.Time  `json:"abs_expires"`
	Access      []tokenRec `json:"access"`
	Refresh     string     `json:"refresh"`
	Previous    string     `json:"previous_refresh,omitempty"`
	Rotated     time.Time  `json:"rotated,omitempty"`
	Revoked     bool       `json:"revoked,omitempty"`
	RevokedAt   time.Time  `json:"revoked_at,omitempty"`
}

type lockRec struct {
	Locked bool        `json:"locked"`
	Failed []time.Time `json:"invalidated,omitempty"`
}

type fileData struct {
	Version int         `json:"version"`
	Clients []clientRec `json:"clients"`
	Grants  []grantRec  `json:"grants"`
	Lock    lockRec     `json:"lock"`
}

// Store is one open grant store. It is safe for concurrent use.
type Store struct {
	path   string
	owners map[string]bool
	now    func() time.Time
	rnd    io.Reader

	mu     sync.Mutex // the data and the file write
	data   fileData
	stamp  fileStamp
	glMu   sync.Mutex
	glocks map[string]*sync.Mutex // one lock per grant id
	// beforeCommit runs inside the write, after the temporary file is complete and before the rename (a test blocks here to prove serialisation).
	beforeCommit func()
}

type fileStamp struct {
	size int64
	mod  time.Time
	ino  uint64
}

// Option changes a Store for a test.
type Option func(*Store)

// WithClock sets the clock; WithRandom the random source.
func WithClock(f func() time.Time) Option { return func(s *Store) { s.now = f } }
func WithRandom(r io.Reader) Option       { return func(s *Store) { s.rnd = r } }

// Open opens (or starts) the store at path. owners are the owners the configuration lists (one today): a grant of any other owner makes the store refuse to open. A missing file is an empty
// store; it is created private on the first write. A file that is not 0600, not this user's, a link, or in a directory that others can write, is refused.
func Open(path string, owners []string, opts ...Option) (*Store, error) {
	if !filepath.IsAbs(path) || len(owners) == 0 {
		return nil, ErrNotPrivate
	}
	s := &Store{path: path, owners: map[string]bool{}, now: time.Now, rnd: rand.Reader, glocks: map[string]*sync.Mutex{}}
	for _, o := range owners {
		if o == "" {
			return nil, ErrNoOwner
		}
		s.owners[o] = true
	}
	for _, o := range opts {
		o(s)
	}
	if err := checkDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func checkDir(dir string) error {
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Perm()&0o022 != 0 || !ownedByMe(fi) {
		return ErrNotPrivate
	}
	return nil
}

// load reads the file (if any) and replaces the in-memory data. The caller holds s.mu, or is Open.
func (s *Store) load() error {
	fi, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.data = fileData{Version: Version}
		s.stamp = fileStamp{}
		return nil
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || !ownedByMe(fi) {
		return ErrNotPrivate
	}
	if fi.Size() > maxFileBytes {
		return ErrCorrupt
	}
	f, err := os.OpenFile(s.path, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return ErrNotPrivate
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil || len(b) > maxFileBytes {
		return ErrCorrupt
	}
	var d fileData
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(&d) != nil || dec.More() || d.Version != Version {
		return ErrCorrupt
	}
	for _, g := range d.Grants {
		if g.Owner == "" || !s.owners[g.Owner] {
			return ErrNoOwner
		}
		if g.ID == "" || g.Refresh == "" {
			return ErrCorrupt
		}
	}
	if len(d.Grants) > maxGrants || len(d.Clients) > maxClients {
		return ErrCorrupt
	}
	s.data = d
	s.stamp = stampOf(fi)
	return nil
}

// write replaces the file atomically: a temporary file in the same private directory (0600, exclusive), content, fsync, rename, directory fsync. The data is committed in memory by the caller
// only when this returns nil, so a failed write leaves memory and file as they were. The caller holds s.mu.
func (s *Store) write(d fileData) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	if len(b) > maxFileBytes {
		return ErrCorrupt
	}
	dir := filepath.Dir(s.path)
	name, err := randomText(s.rnd, 8)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "."+filepath.Base(s.path)+"."+name+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err = f.Write(b); err == nil {
		err = f.Chmod(0o600)
	}
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if s.beforeCommit != nil {
		s.beforeCommit()
	}
	if err = os.Rename(tmp, s.path); err != nil {
		return err
	}
	ok = true
	if df, derr := os.Open(dir); derr == nil {
		_ = df.Sync()
		_ = df.Close()
	}
	if fi, err := os.Lstat(s.path); err == nil {
		s.stamp = stampOf(fi)
	}
	return nil
}

// reloadIfChanged re-reads the file when another process (the command line: revoke, unlock) replaced it, so a revocation takes effect without a restart. The caller holds s.mu.
func (s *Store) reloadIfChanged() error {
	fi, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrNotPrivate
	}
	if stampOf(fi) == s.stamp {
		return nil
	}
	return s.load()
}

func (s *Store) grantLock(id string) *sync.Mutex {
	s.glMu.Lock()
	defer s.glMu.Unlock()
	m := s.glocks[id]
	if m == nil {
		m = &sync.Mutex{}
		s.glocks[id] = m
	}
	return m
}
