// Package people is the people store of ADR-044 slice P2 / ADR-031 A4 (task #2716, SEVERAL-USERS-P4a): who a person is to Cirak. A person has an id, a name, a language choice and a list of provider
// identities `(iss, sub, client_id)`; the owner of the Cirak is the first person and has the id owner.Fixed. It is one private file, `<state_dir>/people.json`, and a Cirak that never writes to it
// has no file: one person's Cirak behaves, and stores, exactly as before.
//
// What it does not do yet: nothing calls it (no sign-in makes a person, no page shows one, no configuration key turns it on); a second person is refused with owner.ErrNotSupported unless the
// store was opened with Several(true), which nothing sets until the maintainer's D-item of P7 removes `owners_not_supported`. An identity is exact strings, never an email (ADR-031 A4 section 3).
package people

import (
	"bytes"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/security"
)

// The bounds of the store.
const (
	Version           = 1
	MaxPeople         = 256
	MaxIdentities     = 4 // ADR-031 A4 section 3
	MaxName           = 80
	MaxFileBytes      = 1 << 20
	maxIdentityString = 512
)

// Languages are the language choices a person may make: the languages of the pages. It is the list of internal/i18n once that package is on main (#2696); a test there pins the two together.
var Languages = []string{"en", "tr"}

// Errors are closed words; none carries a name, an issuer or a subject.
var (
	ErrNotPrivate   = errors.New("people: the file or its directory is not private (0600, owned by this user, directory not writable by others)")
	ErrCorrupt      = errors.New("people: the file is not a valid store")
	ErrUnknown      = errors.New("people: no such person or identity")
	ErrTaken        = errors.New("people: this identity belongs to a person already")
	ErrTooMany      = errors.New("people: the store holds its limit")
	ErrLastIdentity = errors.New("people: a person keeps at least one identity")
	ErrInvalid      = errors.New("people: a value is not of the shape the store keeps")
	ErrBusy         = errors.New("people: another process holds the store's lock")
)

// Identity is a login at a provider: exact strings as the provider gave them. ClientID is kept beside them because a pairwise `sub` changes with the client (ADR-031 A4 section 3).
type Identity struct {
	Iss      string `json:"iss"`
	Sub      string `json:"sub"`
	ClientID string `json:"client_id"`
}

// Person is one person.
type Person struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	Lang       string     `json:"lang,omitempty"`
	Identities []Identity `json:"identities"`
	Made       string     `json:"made"`
}

type fileData struct {
	Version int      `json:"version"`
	People  []Person `json:"people"`
}

// Store is the people store. It is safe for use by several goroutines; another process that writes the file is seen at the next call.
type Store struct {
	path    string
	several bool
	now     func() time.Time
	rnd     io.Reader
	mu      sync.Mutex
}

// Option changes how a store is opened.
type Option func(*Store)

// Several lets the store hold a second person. Nothing sets it until the maintainer's D-item of P7.
func Several(on bool) Option { return func(s *Store) { s.several = on } }

// WithClock replaces the clock (a test's).
func WithClock(now func() time.Time) Option { return func(s *Store) { s.now = now } }

// WithRandom replaces the source of new ids (a test's).
func WithRandom(r io.Reader) Option { return func(s *Store) { s.rnd = r } }

// Open opens the store at path (an absolute path of a file in a private directory). A missing file is an empty store: nothing is created until something is written.
func Open(path string, opts ...Option) (*Store, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, ErrNotPrivate
	}
	s := &Store{path: path, now: time.Now, rnd: rand.Reader}
	for _, o := range opts {
		o(s)
	}
	if err := checkDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	if _, err := s.read(); err != nil {
		return nil, err
	}
	return s, nil
}

var (
	idShape = regexp.MustCompile(`^p_[a-z2-7]{26}$`)
)

func validLang(l string) bool {
	if l == "" {
		return true
	}
	for _, x := range Languages {
		if x == l {
			return true
		}
	}
	return false
}

func validID(id string) bool { return id == owner.Fixed || idShape.MatchString(id) }

// validText is a name or an identity string: valid UTF-8 text with no control, format or line-separating character, within max runes, no leading or trailing space.
func validText(s string, max int, allowEmpty bool) bool {
	if !utf8.ValidString(s) || (s == "" && !allowEmpty) || len([]rune(s)) > max || s != strings.TrimSpace(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || r == 0xFFFD {
			return false
		}
	}
	return true
}

func validIdentity(i Identity) bool {
	return validText(i.Iss, maxIdentityString, false) && validText(i.Sub, maxIdentityString, false) && validText(i.ClientID, maxIdentityString, true)
}

// CleanName makes a name a person may be given from text a person or a provider typed: control and direction characters and runs of white space become one space, at most MaxName characters.
// A text that is not valid UTF-8 or is empty after cleaning is "": the caller refuses it.
func CleanName(s string) string {
	if !utf8.ValidString(s) {
		return ""
	}
	out := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || r == 0xFFFD {
			return ' '
		}
		return r
	}, s)), " ")
	if r := []rune(out); len(r) > MaxName {
		out = strings.TrimSpace(string(r[:MaxName]))
	}
	return out
}

// view is the people the store holds, the owner first: the owner exists without a file.
func (s *Store) view(d fileData) []Person {
	out := append([]Person(nil), d.People...)
	if !hasID(out, owner.Fixed) {
		out = append([]Person{{ID: owner.Fixed, Name: "", Identities: []Identity{}}}, out...)
	}
	return out
}

func hasID(ps []Person, id string) bool {
	for _, p := range ps {
		if p.ID == id {
			return true
		}
	}
	return false
}

// Owner is the owner of the Cirak: the first person, whatever the file holds.
func (s *Store) Owner() Person {
	p, _ := s.Person(owner.Fixed)
	return p
}

// Person is the person of an id.
func (s *Store) Person(id string) (Person, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return Person{}, err
	}
	for _, p := range s.view(d) {
		if p.ID == id {
			return clone(p), nil
		}
	}
	return Person{}, ErrUnknown
}

// List is every person, the owner first, the others in the order they were made.
func (s *Store) List() ([]Person, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return nil, err
	}
	var out []Person
	for _, p := range s.view(d) {
		out = append(out, clone(p))
	}
	return out, nil
}

// ByIdentity is the person who has the identity, compared as exact strings. A login the store does not know is ErrUnknown: a person is never made by a login that arrives first.
func (s *Store) ByIdentity(iss, sub string) (Person, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	d, err := s.read()
	if err != nil {
		return Person{}, err
	}
	for _, p := range s.view(d) {
		for _, i := range p.Identities {
			if i.Iss == iss && i.Sub == sub && iss != "" && sub != "" {
				return clone(p), nil
			}
		}
	}
	return Person{}, ErrUnknown
}

// PersonOf is the id of the person who has the identity: what owner.OwnerOf will ask when a person is a request's owner (the wiring is the next slice).
func (s *Store) PersonOf(iss, sub string) (string, error) {
	p, err := s.ByIdentity(iss, sub)
	return p.ID, err
}

// Lang is the person's language choice: "" when they made none (the browser's own order stays, as with the cookie of D209).
func (s *Store) Lang(id string) string {
	p, err := s.Person(id)
	if err != nil {
		return ""
	}
	return p.Lang
}

// Add makes a second person. It is refused with owner.ErrNotSupported unless the store was opened with Several(true).
func (s *Store) Add(name string) (Person, error) {
	if !validText(name, MaxName, false) {
		return Person{}, ErrInvalid
	}
	if !s.several {
		return Person{}, owner.ErrNotSupported
	}
	var made Person
	err := s.update(func(d *fileData) error {
		if len(s.view(*d)) >= MaxPeople {
			return ErrTooMany
		}
		id, err := s.newID(*d)
		if err != nil {
			return err
		}
		made = Person{ID: id, Name: name, Identities: []Identity{}, Made: s.stamp()}
		d.People = append(d.People, made)
		return nil
	})
	return clone(made), err
}

// Link gives the person an identity. An identity that another person has is ErrTaken; a person has at most MaxIdentities. The owner has no file entry until this writes it.
func (s *Store) Link(id string, i Identity) error {
	if !validIdentity(i) || !validID(id) {
		return ErrInvalid
	}
	return s.update(func(d *fileData) error {
		p, err := s.entry(d, id)
		if err != nil {
			return err
		}
		for _, q := range s.view(*d) {
			for _, x := range q.Identities {
				if x.Iss == i.Iss && x.Sub == i.Sub {
					if q.ID != id {
						return ErrTaken
					}
					if x.ClientID == i.ClientID {
						return nil // linked already: the same call twice is one
					}
					for k := range p.Identities { // the same person, the provider's client replaced (FIX-2824, A's P3-1): the identity keeps its place, its client changes
						if p.Identities[k].Iss == i.Iss && p.Identities[k].Sub == i.Sub {
							p.Identities[k].ClientID = i.ClientID
						}
					}
					return nil
				}
			}
		}
		if len(p.Identities) >= MaxIdentities {
			return ErrTooMany
		}
		p.Identities = append(p.Identities, i)
		return nil
	})
}

// Unlink takes an identity from the person. Their last identity is never taken (ErrLastIdentity); one they do not have is ErrUnknown.
func (s *Store) Unlink(id, iss, sub string) error {
	if !validID(id) {
		return ErrInvalid
	}
	return s.update(func(d *fileData) error {
		p, err := s.entry(d, id)
		if err != nil {
			return err
		}
		for k, x := range p.Identities {
			if x.Iss == iss && x.Sub == sub {
				if len(p.Identities) == 1 {
					return ErrLastIdentity
				}
				p.Identities = append(p.Identities[:k:k], p.Identities[k+1:]...)
				return nil
			}
		}
		return ErrUnknown
	})
}

// SetName gives the person a name (valid text, at most MaxName characters; use CleanName for text that is not the person's own).
func (s *Store) SetName(id, name string) error {
	if !validID(id) || !validText(name, MaxName, true) {
		return ErrInvalid
	}
	return s.update(func(d *fileData) error {
		p, err := s.entry(d, id)
		if err != nil {
			return err
		}
		p.Name = name
		return nil
	})
}

// SetLang records the person's language choice; "" takes it back (no choice). A code that is not one of Languages is ErrInvalid.
func (s *Store) SetLang(id, lang string) error {
	if !validID(id) || !validLang(lang) {
		return ErrInvalid
	}
	return s.update(func(d *fileData) error {
		p, err := s.entry(d, id)
		if err != nil {
			return err
		}
		p.Lang = lang
		return nil
	})
}

// entry is the person's own entry of the file to change; the owner gets one when it has none (the first write to it).
func (s *Store) entry(d *fileData, id string) (*Person, error) {
	for k := range d.People {
		if d.People[k].ID == id {
			return &d.People[k], nil
		}
	}
	if id == owner.Fixed {
		d.People = append([]Person{{ID: owner.Fixed, Identities: []Identity{}, Made: s.stamp()}}, d.People...)
		return &d.People[0], nil
	}
	return nil, ErrUnknown
}

func (s *Store) stamp() string { return s.now().UTC().Format(time.RFC3339) }

func (s *Store) newID(d fileData) (string, error) {
	for try := 0; try < 8; try++ {
		var b [16]byte
		if _, err := io.ReadFull(s.rnd, b[:]); err != nil {
			return "", err
		}
		id := "p_" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b[:]))[:26]
		if !hasID(d.People, id) {
			return id, nil
		}
	}
	return "", ErrCorrupt
}

func clone(p Person) Person {
	p.Identities = append([]Identity{}, p.Identities...)
	return p
}

// validate holds the file to the shape the store writes.
func (s *Store) validate(d fileData) error {
	if d.Version != Version || len(d.People) > MaxPeople {
		return ErrCorrupt
	}
	ids := map[string]bool{}
	idents := map[[2]string]bool{}
	for k, p := range d.People {
		if !validID(p.ID) || ids[p.ID] || !validText(p.Name, MaxName, true) || !validLang(p.Lang) || len(p.Identities) > MaxIdentities || p.Identities == nil || p.Made == "" {
			return ErrCorrupt
		}
		if _, err := time.Parse(time.RFC3339, p.Made); err != nil {
			return ErrCorrupt
		}
		if p.ID == owner.Fixed && k != 0 {
			return ErrCorrupt // the owner is first
		}
		ids[p.ID] = true
		for _, i := range p.Identities {
			key := [2]string{i.Iss, i.Sub}
			if !validIdentity(i) || idents[key] {
				return ErrCorrupt
			}
			idents[key] = true
		}
	}
	others := 0
	for _, p := range d.People {
		if p.ID != owner.Fixed {
			others++
		}
	}
	if others > 0 && !s.several {
		return owner.ErrNotSupported // a file with a second person is not read by a Cirak that does not support one (as every record of ADR-042 section 9)
	}
	return nil
}

// ---- the file

// checkDir is the repository's own rule for a private directory (ADR-032 S1, internal/security CheckPrivateChain, as the gate's secret file and the artifact directory): every component from
// the root down to the directory is a real directory owned by root or this user and not group- or other-writable (a sticky root-owned one such as /tmp is exempt), and the directory itself is
// this user's. A private directory under one that others can write is not private: they can rename it away and put their own (FIX-2824, A's P2-1 of #2834).
func checkDir(dir string) error {
	issues, exists, err := security.CheckPrivateChain(dir, os.Geteuid(), security.ChainOptions{})
	if err != nil || !exists || len(issues) > 0 {
		return ErrNotPrivate
	}
	fi, err := os.Lstat(dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Perm()&0o022 != 0 || !ownedByMe(fi) {
		return ErrNotPrivate
	}
	return nil
}

// read is the file's content: empty when there is no file. The file is a private regular file of the user, at most MaxFileBytes, the exact shape, nothing after it.
func (s *Store) read() (fileData, error) {
	fi, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return fileData{Version: Version}, nil
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || !ownedByMe(fi) {
		return fileData{}, ErrNotPrivate
	}
	if fi.Size() > MaxFileBytes {
		return fileData{}, ErrCorrupt
	}
	f, err := os.OpenFile(s.path, os.O_RDONLY|noFollow, 0)
	if err != nil {
		return fileData{}, ErrNotPrivate
	}
	defer f.Close()
	if fi2, err := f.Stat(); err != nil || !os.SameFile(fi, fi2) {
		return fileData{}, ErrNotPrivate
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxFileBytes+1))
	if err != nil || len(b) > MaxFileBytes {
		return fileData{}, ErrCorrupt
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var d fileData
	if err := dec.Decode(&d); err != nil || dec.More() {
		return fileData{}, ErrCorrupt
	}
	if err := s.validate(d); err != nil {
		return fileData{}, err
	}
	return d, nil
}

// update reads the file under the lock, lets change edit it, checks it and replaces the file atomically (a temporary file in the same directory, fsync, rename, fsync of the directory).
func (s *Store) update(change func(*fileData) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := lockFile(s.path+".lock", 5*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	d, err := s.read()
	if err != nil {
		return err
	}
	if err := change(&d); err != nil {
		return err
	}
	if err := s.validate(d); err != nil {
		return err
	}
	sort.SliceStable(d.People, func(i, j int) bool { return d.People[i].ID == owner.Fixed && d.People[j].ID != owner.Fixed })
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil || len(b) > MaxFileBytes {
		return ErrTooMany
	}
	return writeAtomic(s.path, append(b, '\n'))
}

func writeAtomic(path string, b []byte) error {
	tmp := path + ".tmp"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, 0o600)
	if err != nil {
		return ErrNotPrivate
	}
	_, werr := f.Write(b)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = os.Remove(tmp)
		return errors.Join(werr, serr, cerr)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
