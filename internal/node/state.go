package node

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DefaultIterations is the count of PBKDF2-HMAC-SHA-256 rounds for a new password (DQ-N6: the standard library's, not memory-hard; a loopback page with a lockout and a local
// reset is not a remote login). The count is stored with the hash, so it can be raised later.
const DefaultIterations = 600000

const (
	minIterations = 1000
	maxIterations = 20_000_000
	stateFile     = "node.json"
	codeFile      = "setup-code"
	fileVersion   = 1
)

// State is the node's file: the password's hash (empty before the first password) and the epoch, which a local reset raises so that every session of a running node ends.
type State struct {
	V        int    `json:"v"`
	Password string `json:"password,omitempty"`
	Epoch    int64  `json:"epoch"`
}

// Store is the node's state directory: 0700, holding node.json and the setup code, both 0600; a looser file or directory, or a link, is refused.
type Store struct{ dir string }

// OpenStore makes the directory when it is not there and checks it.
func OpenStore(dir string) (*Store, error) {
	if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, errors.New("node.state_dir must be an absolute, clean path")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("the node's state directory cannot be made: %v", err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("the node's state directory cannot be read: %v", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, errors.New("the node's state directory is a link or not a directory")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("the node's state directory is open to others (mode %04o): it must be 0700", fi.Mode().Perm())
	}
	return &Store{dir: dir}, nil
}

func (s *Store) checkDir() error {
	fi, err := os.Lstat(s.dir)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() || fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("the node's state directory is open to others, a link or gone (it must be a 0700 directory)")
	}
	return nil
}

func (s *Store) readPrivate(name string) ([]byte, error) {
	if err := s.checkDir(); err != nil {
		return nil, err
	}
	p := filepath.Join(s.dir, name)
	fi, err := os.Lstat(p)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is a link or not a plain file", name)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s is open to others (mode %04o): it must be 0600", name, fi.Mode().Perm())
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if len(b) > 4096 {
		return nil, fmt.Errorf("%s is too large", name)
	}
	return b, nil
}

func (s *Store) writePrivate(name string, b []byte) error {
	if err := s.checkDir(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".tmp-")
	if err != nil {
		return err
	}
	n := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(n)
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(n)
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(n)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(n)
		return err
	}
	if err := os.Rename(n, filepath.Join(s.dir, name)); err != nil {
		os.Remove(n)
		return err
	}
	return nil
}

// Load reads node.json; a missing file is the empty state (no password yet).
func (s *Store) Load() (State, error) {
	b, err := s.readPrivate(stateFile)
	if errors.Is(err, os.ErrNotExist) {
		return State{V: fileVersion}, nil
	}
	if err != nil {
		return State{}, err
	}
	var st State
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil || st.V != fileVersion || dec.More() {
		return State{}, errors.New("node.json is not a node's file (version 1)")
	}
	if st.Password != "" {
		if _, _, _, err := parseHash(st.Password); err != nil {
			return State{}, errors.New("node.json holds a password hash that is not of this form")
		}
	}
	return st, nil
}

// Save writes node.json atomically.
func (s *Store) Save(st State) error {
	st.V = fileVersion
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return s.writePrivate(stateFile, b)
}

const codeAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"

// codeLen characters of 5 bits each are 100 bits (A2 section 1).
const codeLen = 20

// NewCode makes a setup code, writes it (0600) and returns it as it is shown: groups of four.
func (s *Store) NewCode() (string, error) {
	raw := make([]byte, codeLen)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	c := make([]byte, codeLen)
	for i, r := range raw {
		c[i] = codeAlphabet[r&31]
	}
	if err := s.writePrivate(codeFile, c); err != nil {
		return "", err
	}
	return GroupCode(string(c)), nil
}

// Code returns the setup code as it is shown, or ErrNoCode.
func (s *Store) Code() (string, error) {
	b, err := s.readPrivate(codeFile)
	if errors.Is(err, os.ErrNotExist) {
		return "", ErrNoCode
	}
	if err != nil {
		return "", err
	}
	if len(b) != codeLen {
		return "", errors.New("the setup code file is not a setup code")
	}
	return GroupCode(string(b)), nil
}

// ErrNoCode is the answer when no setup code is waiting (a password is set, or the node has not started).
var ErrNoCode = errors.New("no setup code is waiting")

// ClearCode removes the setup code file.
func (s *Store) ClearCode() error {
	if err := os.Remove(filepath.Join(s.dir, codeFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// GroupCode shows a code in groups of four: ABCD-EFGH-....
func GroupCode(c string) string {
	var sb strings.Builder
	for i := 0; i < len(c); i += 4 {
		if i > 0 {
			sb.WriteByte('-')
		}
		sb.WriteString(c[i:min(i+4, len(c))])
	}
	return sb.String()
}

// NormalizeCode is what a person typed or pasted, upper-cased without the dashes and spaces.
func NormalizeCode(s string) string {
	s = strings.ToUpper(s)
	return strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, s)
}

// HashPassword is "pbkdf2-sha256$<rounds>$<salt>$<hash>", the salt and hash base64 (raw URL).
func HashPassword(pw string, iter int) (string, error) {
	if iter < minIterations || iter > maxIterations {
		return "", errors.New("the iteration count is out of range")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	h, err := pbkdf2.Key(sha256.New, pw, salt, iter, 32)
	if err != nil {
		return "", err
	}
	e := base64.RawURLEncoding
	return "pbkdf2-sha256$" + strconv.Itoa(iter) + "$" + e.EncodeToString(salt) + "$" + e.EncodeToString(h), nil
}

func parseHash(s string) (iter int, salt, hash []byte, err error) {
	p := strings.Split(s, "$")
	if len(p) != 4 || p[0] != "pbkdf2-sha256" {
		return 0, nil, nil, errors.New("not a pbkdf2-sha256 hash")
	}
	iter, err = strconv.Atoi(p[1])
	if err != nil || iter < minIterations || iter > maxIterations {
		return 0, nil, nil, errors.New("rounds out of range")
	}
	e := base64.RawURLEncoding
	if salt, err = e.DecodeString(p[2]); err != nil || len(salt) != 16 {
		return 0, nil, nil, errors.New("bad salt")
	}
	if hash, err = e.DecodeString(p[3]); err != nil || len(hash) != 32 {
		return 0, nil, nil, errors.New("bad hash")
	}
	return iter, salt, hash, nil
}

// VerifyPassword compares in constant time.
func VerifyPassword(stored, pw string) bool {
	iter, salt, want, err := parseHash(stored)
	if err != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, 32)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ResetPassword is `cirak node password reset` (A2 section 1): it deletes the hash, raises the epoch (every session of a running node ends) and makes a new setup code. It touches
// nothing else, and no lockout blocks it: it reads and writes files and asks the node nothing.
func (s *Store) ResetPassword() (string, error) {
	st, err := s.Load()
	if err != nil {
		return "", err
	}
	st.Password = ""
	st.Epoch++
	if err := s.Save(st); err != nil {
		return "", err
	}
	return s.NewCode()
}
