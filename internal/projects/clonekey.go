package projects

import (
	"bufio"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"
)

// CLONE-KEY (task #2714, D210): the key for READING private projects, which the console writes and nothing shows again. Its own file in the registry directory (0600, the file rules of the other
// credential files), its expiry beside it, replaced and removed from the console. The key is passed to git by Cirak's own credential helper (ServeCloneCredential), which answers only
// https://github.com/<an allowed organisation>/...; nothing is installed and the next clone reads it. A helper that the operator names (projects.credential_helper) wins.

const (
	// CloneKeyFile and CloneKeyMeta are the two names in the registry directory; they are never made from a request.
	CloneKeyFile = "clone-key"
	CloneKeyMeta = "clone-key.json"
	// maxCloneKeyBytes bounds what is read of any key file.
	maxCloneKeyBytes = 512
	// MaxCloneKeyLifetime is the most a stated expiry may lie ahead (GitHub's own bound for a fine-grained token).
	MaxCloneKeyLifetime = 366 * 24 * time.Hour
)

// The shapes of a token: a fine-grained one is accepted, a classic one reaches every repository of its owner and is refused (as the publishing key's).
var (
	cloneFineGrained = regexp.MustCompile(`^github_pat_[A-Za-z0-9_]{20,289}$`)
	cloneClassic     = regexp.MustCompile(`^(ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,295}$`)
)

// The closed reasons of a refusal of the key's form.
const (
	CloneKeyNoStore       = "no_store"
	CloneKeyClassic       = "key_classic"
	CloneKeyBadToken      = "key_bad"
	CloneKeyBadExpiry     = "expiry_bad"
	CloneKeySameAsPublish = "same_as_publishing"
	CloneKeyStore         = "store"
)

// KeyRefusal is a refusal with a closed reason (ClosedReasoner).
type KeyRefusal struct{ Reason string }

func (r *KeyRefusal) Error() string        { return r.Reason }
func (r *KeyRefusal) ClosedReason() string { return r.Reason }

type cloneKeyMeta struct {
	Expires string `json:"expires"`
	By      string `json:"by"`
	At      string `json:"at"`
}

// CloneKey is the store of the key for reading private projects. Its file and its record are in dir, the registry directory.
type CloneKey struct {
	dir         string
	publishFile string // publish.credential_file, only to refuse the same value: "" when there is none
	now         func() time.Time
	mu          sync.Mutex
}

// NewCloneKey is the store in dir. publishFile is the publishing key's file; the same value in both is refused. dir "" is a store that refuses everything (no_store).
func NewCloneKey(dir, publishFile string) *CloneKey {
	return &CloneKey{dir: dir, publishFile: publishFile, now: time.Now}
}

func (k *CloneKey) file() string { return filepath.Join(k.dir, CloneKeyFile) }
func (k *CloneKey) meta() string { return filepath.Join(k.dir, CloneKeyMeta) }

// parseCloneKeyExpiry reads YYYY-MM-DD after today and within MaxCloneKeyLifetime.
func parseCloneKeyExpiry(s string, now time.Time) (time.Time, bool) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return time.Time{}, false
	}
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	if !t.After(today) || t.After(today.Add(MaxCloneKeyLifetime)) {
		return time.Time{}, false
	}
	return t, true
}

// readSmall reads a regular file of at most maxCloneKeyBytes without following a link.
func readSmall(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxCloneKeyBytes {
		return nil, errors.New("not a small regular file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxCloneKeyBytes+1))
}

// SetToken stores the key (0600, atomically) and its expiry. The value is never returned, logged or audited: the only outputs are nil and a *KeyRefusal.
func (k *CloneKey) SetToken(token, expires, _ string) error {
	if k == nil || k.dir == "" {
		return &KeyRefusal{CloneKeyNoStore}
	}
	if cloneClassic.MatchString(token) {
		return &KeyRefusal{CloneKeyClassic}
	}
	if !cloneFineGrained.MatchString(token) {
		return &KeyRefusal{CloneKeyBadToken}
	}
	exp, ok := parseCloneKeyExpiry(expires, k.now())
	if !ok {
		return &KeyRefusal{CloneKeyBadExpiry}
	}
	if k.publishFile != "" {
		if b, err := readSmall(k.publishFile); err == nil && subtle.ConstantTimeCompare([]byte(strings.TrimSpace(string(b))), []byte(token)) == 1 {
			return &KeyRefusal{CloneKeySameAsPublish}
		}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if fi, err := os.Lstat(k.file()); err == nil && !fi.Mode().IsRegular() {
		return &KeyRefusal{CloneKeyStore} // a link or a directory where the file should be: never written through
	}
	m, _ := json.Marshal(cloneKeyMeta{Expires: exp.Format("2006-01-02"), At: k.now().UTC().Format(time.RFC3339)})
	// the record first: a key without a record is "set, expiry unknown" and is refused by KeyFile; a record without a key is nothing
	if err := writeFileAtomic(k.dir, CloneKeyMeta, m); err != nil {
		return &KeyRefusal{CloneKeyStore}
	}
	if err := writeFileAtomic(k.dir, CloneKeyFile, []byte(token+"\n")); err != nil {
		return &KeyRefusal{CloneKeyStore}
	}
	return nil
}

// ClearToken removes the key and its record.
func (k *CloneKey) ClearToken(_ string) error {
	if k == nil || k.dir == "" {
		return &KeyRefusal{CloneKeyNoStore}
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for _, p := range []string{k.file(), k.meta()} {
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !fi.Mode().IsRegular() {
			return &KeyRefusal{CloneKeyStore}
		}
		if err := os.Remove(p); err != nil {
			return &KeyRefusal{CloneKeyStore}
		}
	}
	return nil
}

// CloneKeyStatus is what the page may say: never the value, never a path.
type CloneKeyStatus struct {
	Set      bool
	Expires  string // YYYY-MM-DD, "" when none is recorded
	Expired  bool
	Unusable bool // a file is there but Cirak refuses to use it (owner, mode, links, ancestors, no record)
}

// Status reads the state of the key.
func (k *CloneKey) Status() CloneKeyStatus {
	var st CloneKeyStatus
	if k == nil || k.dir == "" {
		return st
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	fi, err := os.Lstat(k.file())
	if err != nil {
		return st
	}
	st.Set = fi.Mode().IsRegular() && fi.Size() > 0
	if !fi.Mode().IsRegular() {
		st.Unusable = true
	}
	if m, ok := k.readMeta(); ok {
		st.Expires = m.Expires
		if exp, err := time.Parse("2006-01-02", m.Expires); err == nil && !k.now().UTC().Before(exp.Add(24*time.Hour)) {
			st.Expired = true
		}
	} else {
		st.Unusable = true
	}
	if CheckCredentialFile(k.file(), "the key for reading private projects") != nil {
		st.Unusable = true
	}
	return st
}

func (k *CloneKey) readMeta() (cloneKeyMeta, bool) {
	b, err := readSmall(k.meta())
	var m cloneKeyMeta
	if err != nil || json.Unmarshal(b, &m) != nil {
		return cloneKeyMeta{}, false
	}
	if _, err := time.Parse("2006-01-02", m.Expires); err != nil {
		return cloneKeyMeta{}, false
	}
	return m, true
}

// Usable says whether a clone may use the key now: set, recorded, not expired, and the file passes the rules of a credential file.
func (k *CloneKey) Usable() bool {
	st := k.Status()
	return st.Set && !st.Expired && !st.Unusable
}

// writeFileAtomic writes dir/name with mode 0600 (os.CreateTemp makes the file 0600) through a temporary file in dir and a rename.
func writeFileAtomic(dir, name string, data []byte) error {
	f, err := os.CreateTemp(dir, "."+name+"-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, name)); err != nil {
		return err
	}
	ok = true
	return nil
}

// cloneHelperSafe is what a part of the helper's command may be made of: git runs the helper through the shell.
var cloneHelperSafe = regexp.MustCompile(`^[A-Za-z0-9/._-]+$`)

// CloneKeyHelper is the helper string for git (the value of credential.<url>.helper) that makes Cirak's own binary answer for the key in dir: "!<binary> clone-credential --dir <dir> --orgs
// <a,b>" (git adds " get"). "" when a part is not safe for the shell or nothing is allowed.
func CloneKeyHelper(binary, dir string, orgs []string) string {
	if binary == "" || dir == "" || len(orgs) == 0 || !filepath.IsAbs(binary) || !filepath.IsAbs(dir) || !cloneHelperSafe.MatchString(binary) || !cloneHelperSafe.MatchString(dir) {
		return ""
	}
	for _, o := range orgs {
		if !cloneHelperSafe.MatchString(o) || strings.Contains(o, "/") {
			return ""
		}
	}
	return "!" + binary + " clone-credential --dir " + dir + " --orgs " + strings.Join(orgs, ",")
}

// ServeCloneCredential is git's credential helper protocol for `get`: it reads the request from in and, only for https://github.com/<an allowed organisation>/... and a usable key, writes the
// key to out. For any other request, any other verb, or no usable key it writes nothing and succeeds, so git goes on as if it had no helper. The key is read from dir through the rules of a
// credential file and is never written anywhere but out.
func ServeCloneCredential(verb string, in io.Reader, out io.Writer, dir string, orgs []string, now time.Time) {
	if verb != "get" {
		return
	}
	req := map[string]string{}
	sc := bufio.NewScanner(io.LimitReader(in, 4<<10))
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			break
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			req[k] = v
		}
	}
	if req["protocol"] != "https" || req["host"] != "github.com" {
		return
	}
	org, _, ok := strings.Cut(strings.TrimPrefix(req["path"], "/"), "/")
	if !ok || org == "" {
		return
	}
	allowed := false
	for _, o := range orgs {
		if strings.EqualFold(o, org) {
			allowed = true
		}
	}
	if !allowed {
		return
	}
	k := NewCloneKey(dir, "")
	k.now = func() time.Time { return now }
	if !k.Usable() {
		return
	}
	b, err := readSmall(k.file())
	tok := strings.TrimSpace(string(b))
	if err != nil || !cloneFineGrained.MatchString(tok) {
		return
	}
	_, _ = io.WriteString(out, "username=x-access-token\npassword="+tok+"\n")
}
