package publish

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// PROJECT-KEY (task #2717, D211): a project may publish with a key of its own. The common key (publish.credential_file, the operator's helper) stays the default; the choice "own" is one word in the
// project's switch record (absent = common, so nothing changes at an upgrade). The own key is a file in the registry directory, 0600 under the rules of the other credential files, with its expiry
// in a small record beside it. Both names are made from the registry's own project name (projects.ValidName) and a fixed prefix and suffix, never from a request. Every use of the publishing key goes
// through Config.ForProject, which says which key a project uses; a project that chose its own key and has none usable is refused (publish_no_credential), it never falls back to the common one.

const (
	ownKeyPrefix = "project-key-"
	ownKeySuffix = ".key"
	ownMetaSufix = ".meta"
	// maxOwnKeyBytes bounds what is read of the key file or its record.
	maxOwnKeyBytes = 512
)

// OwnKeyFile and OwnKeyMeta are the two files of a project's own key in dir. The suffixes differ, so no project's file is ever another project's record.
func OwnKeyFile(dir, project string) string {
	return filepath.Join(dir, ownKeyPrefix+project+ownKeySuffix)
}

// OwnKeyMeta is the record (expiry, who, when) of the key's file.
func OwnKeyMeta(dir, project string) string {
	return filepath.Join(dir, ownKeyPrefix+project+ownMetaSufix)
}

type ownKeyRecord struct {
	Repo    string `json:"repo"` // "<org>/<repo>": the repository the key was set for; a project whose remote is another one has no key
	Expires string `json:"expires"`
	By      string `json:"by,omitempty"`
	At      string `json:"at"`
}

// OwnKeyStatus is what a page may say of a project's own key: never the value, never a path.
type OwnKeyStatus struct {
	Set      bool
	Repo     string // "<org>/<repo>" the key was set for, "" when none is recorded
	Expires  string // YYYY-MM-DD, "" when none is recorded
	At       string // when it was set (RFC 3339): a merge setting is bound to it
	Expired  bool
	Unusable bool // a file is there but the Bridge refuses to use it (owner, mode, links, ancestors, no record)
}

// Usable says a call may use the key now.
func (s OwnKeyStatus) Usable() bool { return s.Set && !s.Expired && !s.Unusable }

func readSmallFile(path string) ([]byte, error) {
	fi, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() || fi.Size() > maxOwnKeyBytes {
		return nil, errors.New("not a small regular file")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxOwnKeyBytes+1))
}

func readOwnRecord(dir, project string) (ownKeyRecord, bool) {
	b, err := readSmallFile(OwnKeyMeta(dir, project))
	var m ownKeyRecord
	if err != nil || json.Unmarshal(b, &m) != nil {
		return ownKeyRecord{}, false
	}
	if _, err := time.Parse("2006-01-02", m.Expires); err != nil {
		return ownKeyRecord{}, false
	}
	return m, true
}

// OwnKeyState reads the state of a project's own key.
func OwnKeyState(dir, project string, now time.Time) OwnKeyStatus {
	var st OwnKeyStatus
	if dir == "" || projects.ValidName(project) != nil {
		return st
	}
	fi, err := os.Lstat(OwnKeyFile(dir, project))
	if err != nil {
		return st
	}
	st.Set = fi.Mode().IsRegular() && fi.Size() > 0
	if !fi.Mode().IsRegular() {
		st.Unusable = true
	}
	if m, ok := readOwnRecord(dir, project); ok {
		st.Repo, st.Expires, st.At = m.Repo, m.Expires, m.At
		if exp, err := time.Parse("2006-01-02", m.Expires); err == nil && !now.UTC().Before(exp.Add(24*time.Hour)) {
			st.Expired = true
		}
	} else {
		st.Unusable = true
	}
	if projects.CheckCredentialFile(OwnKeyFile(dir, project), "the project's own key") != nil {
		st.Unusable = true
	}
	return st
}

// setOwnKey stores the key (0600, atomically) and its record. The value is never returned, logged or audited.
func setOwnKey(dir, project, repo, token, expires, operator string, now time.Time) error {
	if dir == "" {
		return &Refusal{ReasonNoStore}
	}
	if projects.ValidName(project) != nil {
		return &Refusal{ReasonUnknownPrj}
	}
	if !ownRepoShape.MatchString(repo) {
		return &Refusal{ReasonNoRemote}
	}
	if classicToken.MatchString(token) {
		return &Refusal{ReasonClassic}
	}
	if !fineGrained.MatchString(token) {
		return &Refusal{ReasonBadToken}
	}
	exp, ok := ParseExpiry(expires, now)
	if !ok {
		return &Refusal{ReasonBadExpiry}
	}
	if fi, err := os.Lstat(OwnKeyFile(dir, project)); err == nil && !fi.Mode().IsRegular() {
		return &Refusal{ReasonStore} // a link or a directory where the file should be: never written through
	}
	m, _ := json.Marshal(ownKeyRecord{Repo: repo, Expires: exp.Format("2006-01-02"), By: operator, At: now.UTC().Format(time.RFC3339)})
	// the record first: a key without a record is "set, expiry unknown" and is not used; a record without a key is nothing
	if err := writeAtomic(dir, filepath.Base(OwnKeyMeta(dir, project)), m); err != nil {
		return &Refusal{ReasonStore}
	}
	if err := writeAtomic(dir, filepath.Base(OwnKeyFile(dir, project)), []byte(token+"\n")); err != nil {
		return &Refusal{ReasonStore}
	}
	return nil
}

// clearOwnKey removes the key and its record.
func clearOwnKey(dir, project string) error {
	if dir == "" {
		return &Refusal{ReasonNoStore}
	}
	if projects.ValidName(project) != nil {
		return &Refusal{ReasonUnknownPrj}
	}
	for _, p := range []string{OwnKeyFile(dir, project), OwnKeyMeta(dir, project)} {
		fi, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || !fi.Mode().IsRegular() {
			return &Refusal{ReasonStore}
		}
		if err := os.Remove(p); err != nil {
			return &Refusal{ReasonStore}
		}
	}
	return nil
}

var ownRepoShape = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}/[A-Za-z0-9._-]{1,100}$`)

// ownHelperSafe is what a part of the helper's command may be made of: git runs the helper through the shell.
var ownHelperSafe = regexp.MustCompile(`^[A-Za-z0-9/._-]+$`)

// ownHelper is the helper for one project's own key: the argv that readToken runs and the string git is given ("!" and the same words; git adds " get"). ok is false when a part is not safe for the
// shell or the binary or the directory is not absolute: the project then has no key at all (fail closed).
func ownHelper(binary, dir, project string, rem projects.Remote) (argv []string, git string, ok bool) {
	repo := rem.Org + "/" + rem.Repo
	if binary == "" || dir == "" || !filepath.IsAbs(binary) || !filepath.IsAbs(dir) || projects.ValidName(project) != nil || rem.Org == "" || rem.Repo == "" {
		return nil, "", false
	}
	for _, s := range []string{binary, dir, project, repo} {
		if !ownHelperSafe.MatchString(s) {
			return nil, "", false
		}
	}
	argv = []string{binary, "project-credential", "--dir", dir, "--project", project, "--repo", repo}
	return argv, "!" + strings.Join(argv, " "), true
}

// ForProject is the configuration for one project's calls, and the ONE place that says which key a project uses: the common key (cfg as it is) unless the project's switch record says "own". A project
// that chose its own key gets its own file and Cirak's own helper for it; if that key is not usable now (none, expired, a file the Bridge refuses to read, no way to name the helper) it gets NO key at
// all, so every caller refuses with publish_no_credential. Nothing falls back to the common key. A switch record that cannot be read gives no key either.
func (c Config) ForProject(project string, rem projects.Remote, now time.Time) Config {
	if c.Switches == nil {
		return c
	}
	v, err := c.Switches.View(project)
	if err != nil {
		return c.withoutKey()
	}
	if !v.OwnKey {
		return c
	}
	argv, git, ok := ownHelper(c.Binary, c.RegistryDir, project, rem)
	if st := OwnKeyState(c.RegistryDir, project, now); !ok || !st.Usable() || !strings.EqualFold(st.Repo, rem.String()) { // a key is for the one repository it was set for
		return c.withoutKey()
	}
	c.Own, c.CredentialFile, c.Helper, c.HelperArgv = true, OwnKeyFile(c.RegistryDir, project), git, argv
	return c
}

// withoutKey is the configuration with no key: credentialSet is false, so nothing reads one.
func (c Config) withoutKey() Config {
	c.Own, c.CredentialFile, c.Helper, c.HelperArgv = false, "", "", nil
	return c
}

// helperRun is what readToken starts: the project's own helper, or the operator's.
func (c Config) helperRun() (string, []string) {
	if len(c.HelperArgv) > 0 {
		return c.HelperArgv[0], append(append([]string{}, c.HelperArgv[1:]...), "get")
	}
	return c.Helper, []string{"get"}
}

// ServeProjectCredential is git's credential helper protocol for `get` for one project's own key: it answers only https://github.com/<repo> (exactly the one repository it was started for) and only
// while the key is usable (a regular file under the rules of a credential file, its record, not expired). For anything else it writes nothing and succeeds, so git goes on as if it had no helper.
func ServeProjectCredential(verb string, in io.Reader, out io.Writer, dir, project, repo string, now time.Time) {
	if verb != "get" || projects.ValidName(project) != nil {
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
	path := strings.TrimSuffix(strings.TrimPrefix(req["path"], "/"), ".git")
	if req["protocol"] != "https" || req["host"] != "github.com" || repo == "" || !strings.EqualFold(path, repo) {
		return
	}
	if st := OwnKeyState(dir, project, now); !st.Usable() || !strings.EqualFold(st.Repo, repo) {
		return
	}
	b, err := readSmallFile(OwnKeyFile(dir, project))
	tok := strings.TrimSpace(string(b))
	if err != nil || !fineGrained.MatchString(tok) {
		return
	}
	_, _ = io.WriteString(out, "username=x-access-token\npassword="+tok+"\n")
}

// OwnKeyFiles lists the files of the projects' own keys and their records in dir, by the names the Bridge writes (a project's name in its shape between the prefix and the suffix): what an agent's
// deny list names. It reads the directory's names only, never a file.
func OwnKeyFiles(dir string) []string {
	if dir == "" {
		return nil
	}
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range es {
		if ownKeyName(e.Name()) {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// ownKeyName: project-key-<valid name>.key or .meta, or a leftover temp file of either (`<file>.tmp-<digits>`, made by writeAtomic and left by a crash between its create and its rename).
func ownKeyName(n string) bool {
	rest, ok := strings.CutPrefix(n, ownKeyPrefix)
	if !ok {
		return false
	}
	for _, suf := range []string{ownKeySuffix, ownMetaSufix} {
		if name, ok := strings.CutSuffix(rest, suf); ok && projects.ValidName(name) == nil {
			return true
		}
		if i := strings.LastIndex(rest, suf+".tmp-"); i > 0 && projects.ValidName(rest[:i]) == nil && tmpDigits.MatchString(rest[i+len(suf):]) {
			return true
		}
	}
	return false
}

var tmpDigits = regexp.MustCompile(`^\.tmp-[0-9]+$`)

// SweepOwnKeyTemps removes the leftover temp files of the own keys (a regular file only; a link is left) and says how many. Called once at the start, before anything writes them.
func SweepOwnKeyTemps(dir string) int {
	n := 0
	for _, f := range OwnKeyFiles(dir) {
		b := filepath.Base(f)
		if !strings.Contains(b, ".tmp-") {
			continue
		}
		if fi, err := os.Lstat(f); err == nil && fi.Mode().IsRegular() && os.Remove(f) == nil {
			n++
		}
	}
	return n
}
