// Package loginstate holds the state of the console's OIDC provider across restarts and processes (LOGIN-L2, ADR-031 Amendment A4 section 4, D144): draft, tested, on; the last-way-in
// invariant; and the break-glass reset. It is one small file (console.login_state_file), written whole and atomically by a command run from a shell as the service user, and read by the
// gate. The file holds no secret and no token: a state word, the digest of the settings the state was reached for, one subject and times.
//
// A state belongs to the exact settings it was reached for: the file records their digest, and a provider whose settings differ now (any change of the issuer, the client, the secret
// file or the identities) is `draft` whatever the file says. That is the rule "any change returns the provider to draft" without the gate having to see the change.
package loginstate

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// The three states of a provider.
const (
	Draft  = "draft"  // saved; nobody can sign in with it
	Tested = "tested" // a real login at the provider matched an identity of the person, for these exact settings
	On     = "on"     // people sign in with it
)

// TestedFor is how long a test is good for turning the provider on (ADR-031 A4 section 4): ten minutes, so that a setting cannot be switched on untested, and a typo in the issuer, a
// wrong secret or a provider with no S256 is found before it matters.
const TestedFor = 10 * time.Minute

// MaxFile bounds the file.
const MaxFile = 4096

// The closed refusals. None carries a path, a value of the file or a provider's text.
var (
	ErrNotTested   = errors.New("login_not_tested")    // turn on needs a test of exactly these settings
	ErrTestStale   = errors.New("login_test_stale")    // the test is older than ten minutes
	ErrLastWayIn   = errors.New("login_last_way_in")   // the change would leave no way in
	ErrNoIdentity  = errors.New("login_no_identity")   // the subject of a test is not one of the identities
	ErrBadState    = errors.New("login_state_file")    // the file is not a state file of this version
	ErrNoStateFile = errors.New("login_no_state_file") // console.login_state_file is not set
	ErrNoTicket    = errors.New("login_no_ticket")     // the test ticket is wrong, used or old
)

// Record is the file's content.
type Record struct {
	Version int    `json:"version"`
	State   string `json:"state"`
	// Digest is the digest of the settings State was reached for (config.ConsoleLoginProvider.Digest).
	Digest string `json:"digest"`
	// TestedAt and TestedSub are the last passed test: when, and the subject that passed it. TestedSub is what makes "a tested identity" of the invariant.
	TestedAt  time.Time `json:"tested_at"`
	TestedSub string    `json:"tested_sub,omitempty"`
	// Forced is set by the reset: console.login is read as `proxy` until the provider is turned on again.
	Forced  bool      `json:"forced_proxy,omitempty"`
	ResetAt time.Time `json:"reset_at,omitzero"`
	// TicketHash and TicketUntil are the one test ticket a shell asked for (NewTicket): the hash of a random value that opens /login/oidc/test once, and when it stops being good.
	// The ticket is what makes a test the act of a person with a shell (D144): the test route is outside forward-auth, so it cannot read a proxy identity.
	TicketHash  string    `json:"ticket_hash,omitempty"`
	TicketUntil time.Time `json:"ticket_until,omitzero"`
}

// TicketFor is how long a test ticket is good for.
const TicketFor = 10 * time.Minute

var digestRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
var subRE = regexp.MustCompile(`^[\x21-\x7e]{1,255}$`)

// Valid says whether the record is one this version wrote.
func (r Record) Valid() bool {
	if r.Version != 1 || (r.State != Draft && r.State != Tested && r.State != On) {
		return false
	}
	if r.Digest != "" && !digestRE.MatchString(r.Digest) {
		return false
	}
	if r.TestedSub != "" && !subRE.MatchString(r.TestedSub) {
		return false
	}
	if r.TicketHash != "" && !digestRE.MatchString(r.TicketHash) {
		return false
	}
	return true
}

// Store is the file and the clock. One Store is used by one process; the lock keeps its own read-change-write whole.
type Store struct {
	Path string
	// Place, when set, is the service user whose place rules ReadCached applies again whenever it has to read the file (FIX-2226); nil: not checked there.
	Place  *uint32
	Now    func() time.Time
	mu     sync.Mutex
	reads  atomic.Int64 // files read by Read (a test counts them)
	cmu    sync.Mutex   // the cache of ReadCached
	cached *cachedRecord
	// afterRead is a test hook: it runs in Test between the read and the write.
	afterRead func()
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Read returns the file's record. A missing file is the zero state (draft, no digest); a file that is not a state file of this version, is over the bound, is a link or is not private is
// ErrBadState: an unreadable state is never read as "on".
func (s *Store) Read() (Record, error) {
	if s == nil || s.Path == "" {
		return Record{}, ErrNoStateFile
	}
	s.reads.Add(1)
	f, err := os.OpenFile(s.Path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0) // a FIFO must not block the gate
	if errors.Is(err, os.ErrNotExist) {
		return Record{Version: 1, State: Draft}, nil
	}
	if err != nil {
		return Record{}, ErrBadState
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 || fi.Size() > MaxFile {
		return Record{}, ErrBadState
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxFile+1))
	if err != nil || len(b) > MaxFile {
		return Record{}, ErrBadState
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var r Record
	if err := dec.Decode(&r); err != nil {
		return Record{}, ErrBadState
	}
	if _, err := dec.Token(); err != io.EOF || !r.Valid() {
		return Record{}, ErrBadState
	}
	return r, nil
}

// write replaces the file whole: a private temporary file in the same directory, synced, renamed over it.
func (s *Store) write(r Record) error {
	r.Version = 1
	if !r.Valid() {
		return ErrBadState
	}
	b, err := json.Marshal(r)
	if err != nil {
		return ErrBadState
	}
	dir := filepath.Dir(s.Path)
	tmp, err := os.CreateTemp(dir, ".login-state-*")
	if err != nil {
		return fmt.Errorf("%w", ErrBadState)
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return ErrBadState
	}
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return ErrBadState
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return ErrBadState
	}
	if err := tmp.Close(); err != nil {
		return ErrBadState
	}
	if err := os.Rename(name, s.Path); err != nil {
		return ErrBadState
	}
	if err := syncDir(dir); err != nil { // the rename is durable before the caller is told: a power cut cannot bring back the record before a reset
		return ErrBadState
	}
	return nil
}

// Settings is what a state is reached for.
type Settings struct {
	Digest     string   // config.ConsoleLoginProvider.Digest
	Identities []string // the subjects of the provider's identities
}

func (s Settings) has(sub string) bool {
	for _, x := range s.Identities {
		if x == sub {
			return true
		}
	}
	return false
}

// Effective is the state of the provider with these settings: the file's state when its digest is the settings' digest, else draft.
func Effective(r Record, set Settings) string {
	if r.Digest == "" || r.Digest != set.Digest {
		return Draft
	}
	return r.State
}

// SignIn says whether people may sign in through the provider now: it is on for exactly these settings, and the file has not forced the proxy.
func SignIn(r Record, set Settings) bool {
	return !r.Forced && Effective(r, set) == On
}

// ReadAs is the mode console.login means now: the configured one, or `proxy` while the reset's mark stands.
func ReadAs(configured string, r Record) string {
	if r.Forced {
		return "proxy"
	}
	if configured == "" {
		return "proxy"
	}
	return configured
}

// WayIn is the last-way-in invariant (ADR-031 A4 section 4): the proxy path counts while console.login is proxy or both; with `oidc` alone, at least one provider is on and a person
// has passed a test at it. It returns nil when a person can still get in, and ErrLastWayIn when none can.
func WayIn(mode string, r Record, set Settings, haveProvider bool) error {
	switch ReadAs(mode, r) {
	case "proxy", "both":
		return nil
	}
	if haveProvider && SignIn(r, set) && r.TestedSub != "" && set.has(r.TestedSub) {
		return nil
	}
	return ErrLastWayIn
}

// Test records a passed test: sub is the subject the provider's ID token named, and it must be one of the identities. A record of other settings starts again from draft. A provider
// that is on stays on (a second test refreshes the time); one that is draft or tested becomes tested.
func (s *Store) Test(set Settings, sub string) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if !set.has(sub) || !subRE.MatchString(sub) {
		return ErrNoIdentity
	}
	r, err := s.Read()
	if err != nil {
		return err
	}
	if s.afterRead != nil {
		s.afterRead()
	}
	if r.Digest != set.Digest {
		r = Record{Version: 1, State: Draft, Digest: set.Digest, Forced: r.Forced, ResetAt: r.ResetAt}
	}
	if r.State != On {
		r.State = Tested
	}
	r.Digest, r.TestedAt, r.TestedSub = set.Digest, s.now().UTC(), sub
	return s.write(r)
}

// On turns the provider on. It needs a test of exactly these settings, passed at most ten minutes ago. It also ends the reset's mark: the provider is the way in again.
func (s *Store) On(set Settings) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	r, err := s.Read()
	if err != nil {
		return err
	}
	if r.Digest != set.Digest || (r.State != Tested && r.State != On) || r.TestedSub == "" || !set.has(r.TestedSub) {
		return ErrNotTested
	}
	if s.now().Sub(r.TestedAt) > TestedFor || r.TestedAt.After(s.now().Add(time.Minute)) {
		return ErrTestStale
	}
	r.State, r.Forced = On, false
	return s.write(r)
}

// Off turns the provider off (back to tested: the test still stands). It is refused when it would leave no way in.
func (s *Store) Off(mode string, set Settings) error {
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	r, err := s.Read()
	if err != nil {
		return err
	}
	next := r
	if Effective(r, set) == On {
		next.State = Tested
	}
	if err := WayIn(mode, next, set, true); err != nil {
		return err
	}
	return s.write(next)
}

// Reset is the break-glass (D144, DQ-OIDC-4): from a shell as the service user, every provider becomes draft, console.login is read as `proxy`, and the identities are kept (they are
// the configuration's, not the file's). It cannot be refused: it is the way back in.
//
// It takes the inter-process lock when it can; when it cannot (the lock file is not usable, or another process holds it too long) it goes on without it, since the way back in is never refused,
// and it then reads the file back: a write of the gate that began before it and landed after it is seen (the mark is gone) and the reset is written again (FIX-2197).
func (s *Store) Reset() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if un, err := s.flock(); err == nil {
		defer un()
	}
	var last error
	for i := 0; i < 5; i++ {
		r, _ := s.Read() // a file that cannot be read is replaced
		if last = s.write(Record{Version: 1, State: Draft, Digest: r.Digest, Forced: true, ResetAt: s.now().UTC()}); last != nil {
			return last
		}
		if back, err := s.Read(); err == nil && back.Forced && back.State == Draft {
			return nil
		}
	}
	return ErrBadState
}

// NewTicket makes the one test ticket (it replaces any earlier): the returned value is shown once, only its hash is kept.
func (s *Store) NewTicket() (string, error) {
	unlock, err := s.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	r, err := s.Read()
	if err != nil {
		return "", err
	}
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", ErrBadState
	}
	t := hex.EncodeToString(b)
	h := sha256.Sum256([]byte(t))
	r.TicketHash, r.TicketUntil = hex.EncodeToString(h[:]), s.now().UTC().Add(TicketFor)
	if err := s.write(r); err != nil {
		return "", err
	}
	return t, nil
}

var ticketRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

// TakeTicket spends the test ticket: it must be the one asked for, not used and not old. It is gone after the first try that names it rightly; a wrong value spends nothing.
func (s *Store) TakeTicket(ticket string) error {
	unlock, err := s.lock()
	if err != nil {
		return ErrNoTicket
	}
	defer unlock()
	if !ticketRE.MatchString(ticket) {
		return ErrNoTicket
	}
	r, err := s.Read()
	if err != nil || r.TicketHash == "" {
		return ErrNoTicket
	}
	h := sha256.Sum256([]byte(ticket))
	if subtle.ConstantTimeCompare([]byte(hex.EncodeToString(h[:])), []byte(r.TicketHash)) != 1 || s.now().After(r.TicketUntil) {
		return ErrNoTicket
	}
	r.TicketHash, r.TicketUntil = "", time.Time{}
	return s.write(r)
}
