// Package passauth is the password sign-in for a Cirak that has no identity provider, from a one-time setup code (D188, D181 item 2; ADR-031 A5, ADR-042 A2 section 5). It is ONE
// piece of code for the main console and for the node's page: this package knows nothing of HTTP, cookies or the console. It holds the setup code (100 bits, printed once in the log,
// used once, ended by time, never burnt by wrong tries: D193), the password (at least 12 characters, a salted slow hash in a 0600 file in a 0700 directory), the lockout (per installation: five wrong
// passwords in ten minutes close the login for 15 minutes, then 30, then 60, and each wrong try waits a second) and the local reset (which deletes the password and makes a new code).
// The state is read from the files on every call, so `cirak console password reset` run by another process takes effect in the running one at once.
package passauth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	passFile = "password.json"
	codeFile = "setup-code"
	// MinPassword is the least length of a password, in characters.
	MinPassword = 12
	// DefaultIterations is the PBKDF2-HMAC-SHA256 count (OWASP's 2023 figure for this construction); it is not memory-hard (ADR-042 A2 DQ-N6).
	DefaultIterations = 600_000
	maxTries          = 5 // wrong passwords before a lock
	// CodeTTL is how long a setup code is good (D193: it ends by time or by being used, never by wrong tries; a new one is made only when the person asks on the server).
	CodeTTL     = 24 * time.Hour
	window      = 10 * time.Minute
	maxPassword = 1024
)

var (
	// ErrBadCode is the one answer for a wrong, burnt or absent code (the same sentence whatever is wrong with it).
	ErrBadCode = errors.New("the setup code is not right")
	// ErrShort is a password under MinPassword characters.
	ErrShort = errors.New("the password is too short")
	// ErrMismatch is two different passwords.
	ErrMismatch = errors.New("the two passwords differ")
	// ErrAlreadySet is a first password asked for when one exists.
	ErrAlreadySet = errors.New("a password is already set")
	// ErrNoPassword is a login before any password was set.
	ErrNoPassword = errors.New("no password is set")
)

// LockedError says the login is closed until a time.
type LockedError struct{ Until time.Time }

func (e *LockedError) Error() string {
	return "the sign-in is locked until " + e.Until.UTC().Format(time.RFC3339)
}

// Options are what Open needs. Dir must exist, be a directory and not be readable by group or others.
type Options struct {
	Dir        string
	Now        func() time.Time
	Sleep      func(time.Duration)
	Log        func(string) // where a new code is printed (the process's log)
	Iterations int          // 0: DefaultIterations (a test passes a small one)
	Command    string       // the command that prints the code again, named in the log line ("" : cirak console password code)
}

// Service is the state of one installation's password sign-in.
type Service struct {
	o       Options
	floor   int // the fewest rounds a stored password may have
	mu      sync.Mutex
	wrong   []time.Time
	level   int
	until   time.Time
	started string // the code this process has printed, so asking again prints nothing
}

type stored struct {
	V          int    `json:"v"`
	Alg        string `json:"alg"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
	Hash       string `json:"hash"`
}

// Open checks the directory and returns the service.
func Open(o Options) (*Service, error) {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Sleep == nil {
		o.Sleep = time.Sleep
	}
	if o.Log == nil {
		o.Log = func(string) {}
	}
	floor := DefaultIterations // D191: a stored count below this is refused; only a test (which asks for fewer rounds itself) lowers it
	if o.Iterations <= 0 {
		o.Iterations = DefaultIterations
	} else if o.Iterations < floor {
		floor = o.Iterations
	}
	s := &Service{o: o, floor: floor}
	if err := s.checkDir(); err != nil {
		return nil, err
	}
	if _, err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// checkDir is asked again at every read and write, not only at Open: a directory that was loosened or replaced by a link while the program runs is refused at once (R2510-C).
func (s *Service) checkDir() error {
	fi, err := os.Lstat(s.o.Dir)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 || fi.Mode().Perm()&0o077 != 0 {
		return errors.New("the state directory for the password must be a real directory only its owner can use (mode 0700)")
	}
	return nil
}

func (s *Service) path(n string) string { return filepath.Join(s.o.Dir, n) }

// readSecret reads a file that must be a regular file only its owner can use.
func (s *Service) readSecret(name string) ([]byte, error) {
	if err := s.checkDir(); err != nil {
		return nil, err
	}
	fi, err := os.Lstat(s.path(name))
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s must be a plain file only its owner can use (mode 0600)", name)
	}
	if fi.Size() > 4096 {
		return nil, fmt.Errorf("%s is too large", name)
	}
	return os.ReadFile(s.path(name))
}

func (s *Service) load() (*stored, error) {
	b, err := s.readSecret(passFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var st stored
	if err := json.Unmarshal(b, &st); err != nil || st.V != 1 || st.Alg != "pbkdf2-sha256" || st.Iterations < 1 || st.Iterations > 10_000_000 {
		return nil, errors.New("the password file is not the shape this program writes")
	}
	if st.Iterations < s.floor {
		return nil, fmt.Errorf("the stored password was hashed with %d rounds, fewer than the %d this program accepts: a weak hash is refused, not used. Delete it with `cirak console password reset` and set a new one", st.Iterations, s.floor)
	}
	return &st, nil
}

func (s *Service) write(name string, b []byte) error {
	if err := s.checkDir(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.o.Dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), s.path(name))
}

// HasPassword says a password is set.
func (s *Service) HasPassword() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	return err == nil && st != nil
}

// Epoch names the password in force: it changes when the password is set, replaced or reset, so a session made under another epoch is no session.
func (s *Service) Epoch() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	if err != nil || st == nil {
		return "none"
	}
	sum := sha256.Sum256([]byte(st.Salt + st.Hash))
	return hex.EncodeToString(sum[:8])
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func newCode() (string, error) {
	var raw [13]byte // 104 bits; 20 base32 characters carry 100 of them
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	c := b32.EncodeToString(raw[:])[:20]
	return c[0:4] + " " + c[4:8] + " " + c[8:12] + " " + c[12:16] + " " + c[16:20], nil
}

func normalize(c string) string {
	return strings.ToUpper(strings.Join(strings.Fields(c), ""))
}

// issue makes a code, writes it and prints it.
func (s *Service) issue() (string, error) {
	c, err := newCode()
	if err != nil {
		return "", err
	}
	if err := s.write(codeFile, []byte(c+"\n"+s.o.Now().Add(CodeTTL).UTC().Format(time.RFC3339)+"\n")); err != nil {
		return "", err
	}
	s.started = c
	cmd := s.o.Command
	if cmd == "" {
		cmd = "cirak console password code"
	}
	s.o.Log("setup code: " + c + "  (good once, for 24 hours or until the first password is set; `" + cmd + "` prints it again)")
	return c, nil
}

// StartCode is called when the program starts: with no password it makes a code (once per process) and prints it in the log; with a password it returns "".
func (s *Service) StartCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, err := s.load(); err != nil || st != nil {
		return ""
	}
	if s.started != "" {
		if c := s.live(); c == s.started {
			return c
		}
	}
	c, err := s.issue()
	if err != nil {
		return ""
	}
	return c
}

// readCode is the code on disk and the time it ends. A file with no readable ending time is an ended code (the file of an earlier version).
func (s *Service) readCode() (string, time.Time, error) {
	b, err := s.readSecret(codeFile)
	if err != nil {
		return "", time.Time{}, err
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	code := strings.TrimSpace(lines[0])
	var end time.Time
	if len(lines) == 2 {
		end, _ = time.Parse(time.RFC3339, strings.TrimSpace(lines[1]))
	}
	return code, end, nil
}

// live is the code in force: "" when there is none or its time has ended.
func (s *Service) live() string {
	c, end, err := s.readCode()
	if err != nil || c == "" || end.IsZero() || !s.o.Now().Before(end) {
		return ""
	}
	return c
}

// CheckCode says whether code is the code in force. It changes nothing, prints nothing and never waits: it is how a caller whose rate limit has closed a peer still lets the right code
// in (D193: the slowing of wrong tries never refuses the right code). A password set is not asked about here.
func (s *Service) CheckCode(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, err := s.load(); err != nil || st != nil {
		return false
	}
	have := s.live()
	return have != "" && subtle.ConstantTimeCompare([]byte(normalize(code)), []byte(normalize(have))) == 1
}

// Code is what the local command prints: the code in force, a new one (made and printed) when the last one has ended, an error when none was ever made, or an error when a password is set. Only the
// person at the server asks this: no request over the network makes a new code (D193).
func (s *Service) Code() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, err := s.load(); err != nil {
		return "", err
	} else if st != nil {
		return "", ErrAlreadySet
	}
	if c := s.live(); c != "" {
		return c, nil
	}
	if _, err := s.readSecret(codeFile); errors.Is(err, fs.ErrNotExist) {
		return "", err // no code was ever made here: the server's start makes the first one
	}
	return s.issue() // an ended code: the person at the server asked, so a new one is made
}

func hash(pw string, salt []byte, iter int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, pw, salt, iter, 32)
}

// SetPassword sets the first password from the setup code. A wrong code waits a second and changes nothing (D193: no burning, no new code). A right code with a bad password costs nothing.
func (s *Service) SetPassword(code, pw, pw2 string) error {
	err := s.setPassword(code, pw, pw2)
	if errors.Is(err, ErrBadCode) {
		s.o.Sleep(time.Second) // R2511-B P2-1: a wrong code waits as a wrong password does (not under the lock), so the code cannot be turned over without a wait
	}
	return err
}

func (s *Service) setPassword(code, pw, pw2 string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, err := s.load(); err != nil {
		return err
	} else if st != nil {
		return ErrAlreadySet
	}
	have := s.live()
	if have == "" || subtle.ConstantTimeCompare([]byte(normalize(code)), []byte(normalize(have))) != 1 {
		return ErrBadCode // D193: a wrong try costs a second (SetPassword) and nothing else: the code is not burnt, no new one is made
	}
	switch {
	case pw != pw2:
		return ErrMismatch
	case utf8.RuneCountInString(pw) < MinPassword || len(pw) > maxPassword:
		return ErrShort
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	h, err := hash(pw, salt, s.o.Iterations)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(stored{V: 1, Alg: "pbkdf2-sha256", Iterations: s.o.Iterations, Salt: base64.StdEncoding.EncodeToString(salt), Hash: base64.StdEncoding.EncodeToString(h)})
	if err := s.write(passFile, b); err != nil {
		return err
	}
	_ = os.Remove(s.path(codeFile)) // the code is used: compare-and-delete under the lock
	s.started = ""
	return nil
}

// Login checks a password. It returns (false, nil) for a wrong one after waiting a second, a *LockedError while the login is closed (a right password included).
func (s *Service) Login(pw string) (bool, error) {
	s.mu.Lock()
	st, err := s.load()
	if err != nil {
		s.mu.Unlock()
		return false, err
	}
	if st == nil {
		s.mu.Unlock()
		return false, ErrNoPassword
	}
	now := s.o.Now()
	if now.Before(s.until) {
		u := s.until
		s.mu.Unlock()
		return false, &LockedError{Until: u}
	}
	salt, e1 := base64.StdEncoding.DecodeString(st.Salt)
	want, e2 := base64.StdEncoding.DecodeString(st.Hash)
	var got []byte
	if len(pw) <= maxPassword && e1 == nil && e2 == nil {
		got, _ = hash(pw, salt, st.Iterations)
	}
	ok := got != nil && subtle.ConstantTimeCompare(got, want) == 1
	if ok {
		s.wrong, s.level, s.until = nil, 0, time.Time{}
		s.mu.Unlock()
		return true, nil
	}
	keep := s.wrong[:0]
	for _, t := range s.wrong {
		if now.Sub(t) < window {
			keep = append(keep, t)
		}
	}
	s.wrong = append(keep, now)
	if len(s.wrong) >= maxTries {
		steps := []time.Duration{15 * time.Minute, 30 * time.Minute, 60 * time.Minute}
		d := steps[min(s.level, len(steps)-1)]
		s.until, s.wrong = now.Add(d), nil
		s.level++
	}
	s.mu.Unlock()
	s.o.Sleep(time.Second)
	return false, nil
}

// Reset deletes the password, clears the lockout and makes a new code, which it returns. It touches nothing else and never waits for a lock.
func (s *Service) Reset() (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.Remove(s.path(passFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	s.wrong, s.level, s.until = nil, 0, time.Time{}
	return s.issue()
}

// Status says whether a password is set, and an error when the file is there and refused (a weak hash, a loose mode, a shape this program does not write): a caller that shows a
// first-password page must not show it for a file it refused.
func (s *Service) Status() (set bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.load()
	return st != nil, err
}

// LockedUntil is the time the login is closed until, or the zero time when it is open.
func (s *Service) LockedUntil() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.o.Now().Before(s.until) {
		return s.until
	}
	return time.Time{}
}
