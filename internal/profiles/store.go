// Package profiles is the harness profile store of ADR-038 A2 (D90), slice HP1: named profiles in the Bridge's state, the non-secret fields in one strict
// file (profiles.json, 0600, in a 0700 directory) and every secret in a file of its own under a 0700 secrets/ directory. A secret is WRITE-ONLY: this package has
// no function that reads a secret file back, and no value ever reaches a return value, an error or a log line. HP1 renders nothing into a workspace (HP2).
package profiles

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/owner"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/nevzatcirak/cirak/internal/ocrender"
)

// The bounds of ADR-038 A2 section 2.1 and 2.2.
const (
	DefaultName   = "default"
	FileName      = "profiles.json"
	SecretsDir    = "secrets"
	MaxProfiles   = 32
	MaxSecrets    = 16 // per profile
	MaxSecretLen  = 1024
	MaxDescLen    = 200
	MaxModelLen   = 64
	MaxGitLen     = 100
	maxFileBytes  = 256 << 10
	maxExpiryYear = 10
)

var (
	nameRe   = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)
	secretRe = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	modelRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:\[\]-]{0,63}$`)
	emailRe  = regexp.MustCompile(`^[A-Za-z0-9._%+-]{1,64}@[A-Za-z0-9.-]{1,64}$`)
)

// The closed refusals. An error returned to a caller is one of these words (never a path, an OS error text or a value).
var (
	ErrName      = errors.New("name")
	ErrSecret    = errors.New("secret_name")
	ErrField     = errors.New("field")
	ErrValue     = errors.New("value")
	ErrExpiry    = errors.New("expiry")
	ErrNotFound  = errors.New("not_found")
	ErrExists    = errors.New("exists")
	ErrStale     = errors.New("stale")
	ErrTooMany   = errors.New("too_many")
	ErrStore     = errors.New("store_unusable")
	ErrNoSuchSec = errors.New("no_such_secret")
	ErrOpenCode  = errors.New("opencode_invalid")
)

// Reason is the closed word of an error of this package.
func Reason(err error) string {
	for _, e := range []error{ErrName, ErrSecret, ErrField, ErrValue, ErrExpiry, ErrNotFound, ErrExists, ErrStale, ErrTooMany, ErrNoSuchSec, ErrOpenCode} {
		if errors.Is(err, e) {
			return e.Error()
		}
	}
	return ErrStore.Error()
}

// SecretMeta is what is known about a secret: never its value.
type SecretMeta struct {
	Name        string
	Fingerprint string    // 8 hex of a salted hash
	SetAt       time.Time // when the value was last written
	Expires     time.Time // zero: none entered
}

// Profile is one named profile as the console and the lists show it.
type Profile struct {
	Name, Description string
	Version           int
	Model             string // the default Claude model (the one key of the closed list)
	OpenCode          string // the canonical OpenCode body (HP4): secret references, never a value; empty: none
	GitName, GitEmail string
	Secrets           []SecretMeta // sorted by name
	// Owner is the profile's owner (ADR-042 M0): always owner.Fixed; a file with a second owner's profile is refused whole.
	Owner string
}

// Fields are the non-secret fields the console edits.
type Fields struct{ Description, Model, GitName, GitEmail string }

type secretRec struct {
	Fingerprint string `json:"fingerprint"`
	SetAt       string `json:"set_at"`
	Expires     string `json:"expires,omitempty"`
}
type profileRec struct {
	Description string               `json:"description"`
	Version     int                  `json:"version"`
	Model       string               `json:"model"`
	GitName     string               `json:"git_name"`
	GitEmail    string               `json:"git_email"`
	OpenCode    string               `json:"opencode,omitempty"`
	Owner       string               `json:"owner,omitempty"` // ADR-042 M0: absent is owner.Fixed; never written by this release, so the file keeps rc.24's bytes
	Secrets     map[string]secretRec `json:"secrets"`
}
type fileRec struct {
	Format   int                   `json:"format"`
	Salt     string                `json:"salt"`
	Profiles map[string]profileRec `json:"profiles"`
}

// Store is the profile store of one Bridge. One writer: the mutex serialises every change, and a change is one atomic rename.
type Store struct {
	Dir string
	Now func() time.Time
	mu  sync.Mutex
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// ValidName reports whether name is a profile name.
func ValidName(name string) bool { return nameRe.MatchString(name) }

// ValidSecretName reports whether name is a secret name.
// A name that holds a run of 16 or more hexadecimal characters looks like a key pasted into the wrong field: it would land in a URL, a proxy's access
// log and the audit lines, so it is refused (review #1485 P3-3). A name is a label such as github_token.
func ValidSecretName(name string) bool {
	return secretRe.MatchString(name) && !hexRun.MatchString(name)
}

var hexRun = regexp.MustCompile(`[0-9a-f]{16}`)

func cleanText(s string, max int) bool {
	if len(s) > max || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return false
		}
	}
	return true
}

// Validate checks the non-secret fields.
func (f Fields) Validate() error {
	switch {
	case !cleanText(f.Description, MaxDescLen), !cleanText(f.GitName, MaxGitLen):
		return ErrField
	case f.Model != "" && !modelRe.MatchString(f.Model):
		return ErrField
	case f.GitEmail != "" && (len(f.GitEmail) > MaxGitLen || !emailRe.MatchString(f.GitEmail)):
		return ErrField
	}
	return nil
}

// ValidValue reports whether v can be a secret: 1 to 1024 printable ASCII bytes, no space.
func ValidValue(v string) bool {
	if len(v) < 1 || len(v) > MaxSecretLen {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 0x21 || v[i] > 0x7e {
			return false
		}
	}
	return true
}

func (s *Store) path(parts ...string) string {
	return filepath.Join(append([]string{s.Dir}, parts...)...)
}

// ensureDir makes the directory 0700 (never wider) and refuses a directory that is not the Bridge's own.
func ensureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ErrStore
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return ErrStore
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return ErrStore
	}
	return nil
}

// checkDir is ensureDir without the creation: a read never makes a directory (review #1486 P3-1: a missing state_dir must not be created
// with the wrong mode and group by a page view). A directory that does not exist is "nothing stored".
func checkDir(dir string) (bool, error) {
	fi, err := os.Lstat(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return false, ErrStore
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return false, ErrStore
	}
	return true, nil
}

// load reads the record and creates nothing.
func (s *Store) load() (fileRec, error) {
	if ok, err := checkDir(s.Dir); err != nil {
		return fileRec{}, err
	} else if !ok {
		return fileRec{Format: 1, Profiles: map[string]profileRec{}}, nil
	}
	fd, err := unix.Open(s.path(FileName), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if errors.Is(err, unix.ENOENT) {
		return fileRec{Format: 1, Profiles: map[string]profileRec{}}, nil
	}
	if err != nil {
		return fileRec{}, ErrStore
	}
	f := os.NewFile(uintptr(fd), FileName)
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 || fi.Size() > maxFileBytes {
		return fileRec{}, ErrStore
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil || len(raw) > maxFileBytes {
		return fileRec{}, ErrStore
	}
	var rec fileRec
	if noDuplicateKeys(raw) != nil {
		return fileRec{}, ErrStore
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&rec) != nil || rec.Format != 1 || len(rec.Profiles) > MaxProfiles {
		return fileRec{}, ErrStore
	}
	if _, err := dec.Token(); err != io.EOF {
		return fileRec{}, ErrStore
	}
	if _, err := hex.DecodeString(rec.Salt); err != nil || (rec.Salt != "" && len(rec.Salt) != 64) {
		return fileRec{}, ErrStore
	}
	for n, p := range rec.Profiles {
		if p.OpenCode != "" {
			// the body is kept in its canonical form and nothing else: a widening key, a literal key or a hand-made layout is refused at load
			if c, err := ocrender.Canonical([]byte(p.OpenCode)); err != nil || string(c) != p.OpenCode {
				return fileRec{}, ErrStore
			}
		}
		if !nameRe.MatchString(n) || p.Version < 1 || len(p.Secrets) > MaxSecrets || (Fields{p.Description, p.Model, p.GitName, p.GitEmail}).Validate() != nil {
			return fileRec{}, ErrStore
		}
		if owner.Check(p.Owner) != nil {
			return fileRec{}, ErrStore // ADR-042 M0: a second owner's profile
		}
		p.Owner = owner.Stored(p.Owner)
		rec.Profiles[n] = p
		for sn, sr := range p.Secrets {
			if !secretRe.MatchString(sn) || len(sr.Fingerprint) != 8 {
				return fileRec{}, ErrStore
			}
			if _, err := time.Parse(time.RFC3339, sr.SetAt); err != nil {
				return fileRec{}, ErrStore
			}
			if sr.Expires != "" {
				if _, err := time.Parse(time.RFC3339, sr.Expires); err != nil {
					return fileRec{}, ErrStore
				}
			}
		}
	}
	if rec.Profiles == nil {
		rec.Profiles = map[string]profileRec{}
	}
	return rec, nil
}

// noDuplicateKeys refuses an object with a repeated key anywhere (the decoder would keep the last one).
// randRead is crypto/rand.Read; a test replaces it to make a temporary name predictable.
var randRead = rand.Read

var keyRe = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)

func noDuplicateKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var walk func() error
	walk = func() error {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := t.(json.Delim)
		if !ok {
			return nil
		}
		seen := map[string]bool{}
		for dec.More() {
			if d == '{' {
				k, err := dec.Token()
				if err != nil {
					return err
				}
				ks, _ := k.(string)
				// Go's decoder matches a struct key case-insensitively ("Format" is "format", and the Kelvin sign folds to "k"): every key of this
				// file is lower-case [a-z0-9_-], so any other byte in a key is refused (review #1486 P3-5).
				if !keyRe.MatchString(ks) {
					return errors.New("key")
				}
				if seen[ks] {
					return errors.New("duplicate")
				}
				seen[ks] = true
			}
			if err := walk(); err != nil {
				return err
			}
		}
		_, err = dec.Token()
		return err
	}
	return walk()
}

// loadForWrite is load for a writer: the directory is made (0700) first.
func (s *Store) loadForWrite() (fileRec, error) {
	if err := ensureDir(s.Dir); err != nil {
		return fileRec{}, err
	}
	return s.load()
}

// atomicWrite writes data to dir/name as a 0600 file made O_EXCL|O_NOFOLLOW under a temporary name and renamed over the target.
func atomicWrite(dir, name string, data []byte) error {
	tmp, err := writeTemp(dir, name, data)
	if err != nil {
		return err
	}
	return commitTemp(tmp, filepath.Join(dir, name))
}

// commitTemp renames a finished temporary file over its target; the temporary file is removed when that fails.
func commitTemp(tmp, target string) error {
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return ErrStore
	}
	return nil
}

// writeTemp writes data to a new 0600 temporary file of dir (O_EXCL|O_NOFOLLOW: a file or link already there is never followed or reused) and returns its path.
func writeTemp(dir, name string, data []byte) (string, error) {
	var tmp string
	for i := 0; ; i++ {
		var b [6]byte
		_, _ = randRead(b[:])
		tmp = filepath.Join(dir, "."+name+"."+hex.EncodeToString(b[:])+".tmp")
		fd, err := unix.Open(tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if err == nil {
			f := os.NewFile(uintptr(fd), tmp)
			_, werr := f.Write(data)
			if werr == nil {
				werr = f.Sync()
			}
			cerr := f.Close()
			if werr != nil || cerr != nil {
				_ = os.Remove(tmp)
				return "", ErrStore
			}
			return tmp, nil
		}
		if !errors.Is(err, unix.EEXIST) || i > 8 {
			return "", ErrStore
		}
	}
}

func (s *Store) save(rec fileRec) error {
	if rec.Salt == "" {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			return ErrStore
		}
		rec.Salt = hex.EncodeToString(b[:])
	}
	raw, err := json.MarshalIndent(rec, "", " ")
	if err != nil || len(raw) > maxFileBytes {
		return ErrStore
	}
	return atomicWrite(s.Dir, FileName, append(raw, '\n'))
}

func toProfile(name string, r profileRec) Profile {
	p := Profile{Name: name, Description: r.Description, Version: r.Version, Model: r.Model, GitName: r.GitName, GitEmail: r.GitEmail, OpenCode: r.OpenCode, Owner: owner.Read(r.Owner)}
	for sn, sr := range r.Secrets {
		m := SecretMeta{Name: sn, Fingerprint: sr.Fingerprint}
		m.SetAt, _ = time.Parse(time.RFC3339, sr.SetAt)
		if sr.Expires != "" {
			m.Expires, _ = time.Parse(time.RFC3339, sr.Expires)
		}
		p.Secrets = append(p.Secrets, m)
	}
	sort.Slice(p.Secrets, func(i, j int) bool { return p.Secrets[i].Name < p.Secrets[j].Name })
	return p
}

// List returns every profile, sorted by name; the profile default always exists (empty until it is changed).
func (s *Store) List() ([]Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load()
	if err != nil {
		return nil, err
	}
	if _, ok := rec.Profiles[DefaultName]; !ok {
		rec.Profiles[DefaultName] = profileRec{Version: 1}
	}
	out := make([]Profile, 0, len(rec.Profiles))
	for n, r := range rec.Profiles {
		out = append(out, toProfile(n, r))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// ListIfExists is List for a read-only check: a state directory that does not exist yet is "no profiles", and nothing is created.
func (s *Store) ListIfExists() ([]Profile, error) {
	if _, err := os.Lstat(s.Dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return s.List()
}

// Get returns one profile; ErrNotFound for a name that does not exist (default always does).
func (s *Store) Get(name string) (Profile, error) {
	if !nameRe.MatchString(name) {
		return Profile{}, ErrName
	}
	all, err := s.List()
	if err != nil {
		return Profile{}, err
	}
	for _, p := range all {
		if p.Name == name {
			return p, nil
		}
	}
	return Profile{}, ErrNotFound
}

// SetFields replaces the non-secret fields of a profile, creating it when it does not exist (expect 0 means "new"). A change raises the version by one.
func (s *Store) SetFields(name string, expect int, f Fields) (Profile, error) {
	if !nameRe.MatchString(name) {
		return Profile{}, ErrName
	}
	if err := f.Validate(); err != nil {
		return Profile{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForWrite()
	if err != nil {
		return Profile{}, err
	}
	cur, exists := rec.Profiles[name]
	if !exists && name == DefaultName {
		cur, exists = profileRec{Version: 1}, true
		if expect == 0 {
			expect = 1
		}
	}
	switch {
	case exists && cur.Version != expect:
		return Profile{}, ErrStale
	case !exists && expect != 0:
		return Profile{}, ErrNotFound
	case !exists && len(rec.Profiles) >= MaxProfiles:
		return Profile{}, ErrTooMany
	}
	next := cur
	next.Description, next.Model, next.GitName, next.GitEmail = f.Description, f.Model, f.GitName, f.GitEmail
	next.Version = cur.Version + 1
	if !exists {
		next.Version = 1
	}
	if next.Secrets == nil {
		next.Secrets = map[string]secretRec{}
	}
	rec.Profiles[name] = next
	if err := s.save(rec); err != nil {
		return Profile{}, err
	}
	return toProfile(name, next), nil
}

func (s *Store) fingerprint(salt string, value string) string {
	sum := sha256.Sum256([]byte(salt + "\x00" + value))
	return hex.EncodeToString(sum[:4])
}

// PutSecret writes a secret of a profile. replace is false for "set" (the secret must not exist) and true for "replace" (it must). expires is the operator's
// date or the zero time. The version of the profile rises by one; the value is written to its own 0600 file and is not kept anywhere else.
func (s *Store) PutSecret(profile, secret, value string, replace bool, expires time.Time) (Profile, SecretMeta, error) {
	switch {
	case !nameRe.MatchString(profile):
		return Profile{}, SecretMeta{}, ErrName
	case !ValidSecretName(secret):
		return Profile{}, SecretMeta{}, ErrSecret
	case !ValidValue(value):
		return Profile{}, SecretMeta{}, ErrValue
	}
	now := s.now()
	if !expires.IsZero() && (!expires.After(now) || expires.After(now.AddDate(maxExpiryYear, 0, 0))) {
		return Profile{}, SecretMeta{}, ErrExpiry
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForWrite()
	if err != nil {
		return Profile{}, SecretMeta{}, err
	}
	cur, exists := rec.Profiles[profile]
	if !exists && profile == DefaultName {
		cur, exists = profileRec{Version: 1}, true
	}
	if !exists {
		return Profile{}, SecretMeta{}, ErrNotFound
	}
	_, had := cur.Secrets[secret]
	switch {
	case had && !replace:
		return Profile{}, SecretMeta{}, ErrExists
	case !had && replace:
		return Profile{}, SecretMeta{}, ErrNoSuchSec
	case !had && len(cur.Secrets) >= MaxSecrets:
		return Profile{}, SecretMeta{}, ErrTooMany
	}
	if rec.Salt == "" {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			return Profile{}, SecretMeta{}, ErrStore
		}
		rec.Salt = hex.EncodeToString(b[:])
	}
	dir := s.path(SecretsDir, profile)
	if err := ensureDir(s.path(SecretsDir)); err != nil {
		return Profile{}, SecretMeta{}, err
	}
	if err := ensureDir(dir); err != nil {
		return Profile{}, SecretMeta{}, err
	}
	// the value goes to a temporary file first, the record is saved, and only then is the file renamed into place: a save that fails
	// leaves the old value and the old record together (review #1486 P3-2)
	tmp, err := writeTemp(dir, secret, []byte(value))
	if err != nil {
		return Profile{}, SecretMeta{}, err
	}
	sr := secretRec{Fingerprint: s.fingerprint(rec.Salt, value), SetAt: now.Format(time.RFC3339)}
	if !expires.IsZero() {
		sr.Expires = expires.UTC().Format(time.RFC3339)
	}
	next := cur
	next.Secrets = map[string]secretRec{}
	for k, v := range cur.Secrets {
		next.Secrets[k] = v
	}
	next.Secrets[secret] = sr
	next.Version = cur.Version + 1
	old := rec.Profiles[profile]
	hadProfile := exists && !(profile == DefaultName && old.Version == 0)
	rec.Profiles[profile] = next
	if err := s.save(rec); err != nil {
		_ = os.Remove(tmp)
		return Profile{}, SecretMeta{}, err
	}
	if err := commitTemp(tmp, filepath.Join(dir, secret)); err != nil {
		// the record is ahead of the file: put the old record back (best effort) so the two agree
		if hadProfile {
			rec.Profiles[profile] = old
		} else {
			delete(rec.Profiles, profile)
		}
		_ = s.save(rec)
		return Profile{}, SecretMeta{}, err
	}
	p := toProfile(profile, next)
	for _, m := range p.Secrets {
		if m.Name == secret {
			return p, m, nil
		}
	}
	return p, SecretMeta{}, nil
}

// DeleteSecret removes a secret's file and record; the version rises by one.
func (s *Store) DeleteSecret(profile, secret string) (Profile, error) {
	switch {
	case !nameRe.MatchString(profile):
		return Profile{}, ErrName
	case !ValidSecretName(secret):
		return Profile{}, ErrSecret
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForWrite()
	if err != nil {
		return Profile{}, err
	}
	cur, ok := rec.Profiles[profile]
	if !ok {
		return Profile{}, ErrNotFound
	}
	if _, had := cur.Secrets[secret]; !had {
		return Profile{}, ErrNoSuchSec
	}
	next := cur
	next.Secrets = map[string]secretRec{}
	for k, v := range cur.Secrets {
		if k != secret {
			next.Secrets[k] = v
		}
	}
	next.Version = cur.Version + 1
	rec.Profiles[profile] = next
	// the file first, and a failure other than "already gone" is an error: the console must never say "saved" while the value is still on disk
	// (review #1485 P3-1). A save that fails after that leaves a record without its file, which a retry (the file is gone: fine) completes.
	if err := os.Remove(s.path(SecretsDir, profile, secret)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Profile{}, ErrStore
	}
	if err := s.save(rec); err != nil {
		return Profile{}, err
	}
	return toProfile(profile, next), nil
}

// ExpiryNote is one expiry warning (A2 2.4): at 30 days, at 7 days and on the day, and an expired secret.
type ExpiryNote struct {
	Profile, Secret string
	Days            int    // whole days left; negative once expired
	Level           string // notice (30), warn (7), expired (0 or less)
}

// ExpiryNotes lists the secrets that are within 30 days of their entered expiry, soonest first.
func ExpiryNotes(ps []Profile, now time.Time) []ExpiryNote {
	var out []ExpiryNote
	for _, p := range ps {
		for _, m := range p.Secrets {
			if m.Expires.IsZero() {
				continue
			}
			days := int(m.Expires.Sub(now).Hours() / 24)
			if m.Expires.Before(now) {
				days = -1 - int(now.Sub(m.Expires).Hours()/24)
			}
			n := ExpiryNote{Profile: p.Name, Secret: m.Name, Days: days}
			switch {
			case !m.Expires.After(now):
				n.Level = "expired"
			case days <= 7:
				n.Level = "warn"
			case days <= 30:
				n.Level = "notice"
			default:
				continue
			}
			out = append(out, n)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Days < out[j].Days })
	return out
}

// Line is the one-line text of a note for `cirak config check` and doctor; it carries names and a count of days, never a value.
func (n ExpiryNote) Line() string {
	switch n.Level {
	case "expired":
		return fmt.Sprintf("profile %s: secret %s expired", n.Profile, n.Secret)
	}
	return fmt.Sprintf("profile %s: secret %s expires in %d day(s)", n.Profile, n.Secret, n.Days)
}

// OpenSecret is the ONE reader of a secret file (ADR-038 A2 HP2; review #1485 P3-5): the workspace render copies the value from it into the workspace's private
// directory and closes it. It fails closed with ErrStore, never the path or a byte of the value: the names are checked, the record must list the secret, the store
// directory, `secrets/` and `secrets/<profile>` are directories of this user with no group or other bit (a link or a wide mode refuses), and the file is opened
// O_NOFOLLOW as a regular file of this user, 0600, with exactly one name and 1 to MaxSecretLen bytes. It creates nothing.
func (s *Store) OpenSecret(profile, secret string) (io.ReadCloser, error) {
	switch {
	case !nameRe.MatchString(profile):
		return nil, ErrName
	case !ValidSecretName(secret):
		return nil, ErrSecret
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.load()
	if err != nil {
		return nil, err
	}
	p, ok := rec.Profiles[profile]
	if !ok {
		return nil, ErrNotFound
	}
	if _, ok := p.Secrets[secret]; !ok {
		return nil, ErrNoSuchSec
	}
	for _, d := range []string{s.path(SecretsDir), s.path(SecretsDir, profile)} {
		if ok, err := checkDir(d); err != nil || !ok {
			return nil, ErrStore
		}
	}
	fd, err := unix.Open(s.path(SecretsDir, profile, secret), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, ErrStore
	}
	f := os.NewFile(uintptr(fd), "secret")
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o177 != 0 || fi.Size() < 1 || fi.Size() > MaxSecretLen {
		f.Close()
		return nil, ErrStore
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Geteuid() || st.Nlink != 1 {
		f.Close()
		return nil, ErrStore
	}
	return f, nil
}

// SetOpenCode replaces the OpenCode body of a profile (ADR-038 A2 HP4). raw is the body as the console sent it; it is kept in its canonical form (references to
// secrets of this profile, never a value). A key outside the closed schema, a key given as a literal and a reference to a secret the profile does not hold are
// refused and nothing changes; an empty raw clears the body. Like every change it is guarded by the profile's version and raises it. The profile must exist
// (default always does).
func (s *Store) SetOpenCode(name string, expect int, raw []byte) (Profile, error) {
	if !nameRe.MatchString(name) {
		return Profile{}, ErrName
	}
	canon := ""
	var body *ocrender.Body
	if len(raw) > 0 {
		b, err := ocrender.Decode(raw)
		if err != nil {
			return Profile{}, ErrOpenCode
		}
		c, err := b.Canonical()
		if err != nil {
			return Profile{}, ErrOpenCode
		}
		canon, body = string(c), b
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.loadForWrite()
	if err != nil {
		return Profile{}, err
	}
	cur, exists := rec.Profiles[name]
	if !exists && name == DefaultName {
		cur, exists = profileRec{Version: 1}, true
		if expect == 0 {
			expect = 1
		}
	}
	switch {
	case !exists:
		return Profile{}, ErrNotFound
	case cur.Version != expect:
		return Profile{}, ErrStale
	}
	if body != nil {
		if err := body.Validate(func(n string) bool { _, ok := cur.Secrets[n]; return ok }); err != nil {
			return Profile{}, ErrNoSuchSec
		}
	}
	next := cur
	next.OpenCode = canon
	next.Version = cur.Version + 1
	if next.Secrets == nil {
		next.Secrets = map[string]secretRec{}
	}
	rec.Profiles[name] = next
	if enc, err := json.MarshalIndent(rec, "", " "); err != nil || len(enc) >= maxFileBytes {
		return Profile{}, ErrTooMany
	}
	if err := s.save(rec); err != nil {
		return Profile{}, err
	}
	return toProfile(name, next), nil
}
