package publish

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// record is <registry_dir>/<project>/published.json (A3 section 3.3, revised in FIX-2130): per WORKSPACE ID and agent (a removed workspace made again with the same name has a new id), the workspace's
// name, the last commit the Bridge pushed, a `pending` tip written BEFORE a push (a crash between the push and the record leaves it, and the next publish reads a remote ref equal to it as already
// pushed) and when. It is the Bridge's own and outside every root a container sees; what it holds is what "a branch the Bridge made" means.
type record struct {
	V       int              `json:"v"`
	Entries map[string]entry `json:"entries"`
}

type entry struct {
	Name    string     `json:"name"` // the workspace's name in its project
	Commit  string     `json:"commit,omitempty"`
	Pending string     `json:"pending,omitempty"`
	At      string     `json:"at"`
	PR      int        `json:"pr,omitempty"`      // PUB-2: the number of the branch's pull request
	Draft   bool       `json:"draft,omitempty"`   // FIX-2172 (P3-4 of #2178): it was opened as a draft (a replay says so)
	Key     string     `json:"key,omitempty"`     // PUB-2: the hash of the idempotency_key that wrote the entry last (never the key)
	Input   string     `json:"input,omitempty"`   // PUB-2: the hash of the request it was used for
	Branch  string     `json:"branch,omitempty"`  // D168: the branch on GitHub this entry made; empty for an entry of before D168, whose branch is cirak/<workspace>/<agent>
	Owner   string     `json:"owner,omitempty"`   // ADR-044 slice P0: absent is the fixed owner (owner.Read); never written for it, so the file is the one of before
	Waiting int        `json:"waiting,omitempty"` // BRANCH-CATCH-UP: the commits from GitHub that are in the agent's copy as refs/remotes/github/<branch> but not in its branch (a publish clears it)
	Authors int        `json:"authors,omitempty"` // BRANCH-CATCH-UP: how many distinct authors the last catch-up's commits had (a count, never a name or an address)
	Merge   *mergeMark `json:"merge,omitempty"`   // MRG-1: what a merge of this branch's pull request did (ADR-022 A4 section 5)
}

// branches are the branch names the record lists (the entry's own, D168, or cirak/<workspace>/<agent> for an entry of before): what the open pull requests are counted against (A3 section 5).
func (r record) branches() map[string]bool {
	out := map[string]bool{}
	for k, e := range r.Entries {
		if i := strings.LastIndex(k, "/"); i > 0 {
			if b := r.branchOf(k, e); b != "" {
				out[b] = true
			}
		}
	}
	return out
}

func key(id, agent string) string { return id + "/" + agent }

// lookup is the commit and the pending tip of this workspace's agent; when the id has no entry, those of the latest entry of a FORMER id of the same workspace name and agent (the workspace was removed
// and made again: the branch on GitHub is still the Bridge's), and former says so.
func (r record) lookup(id workspace.ID, name, agent string) (commit, pending string, former bool) {
	if e, ok := r.Entries[key(string(id), agent)]; ok {
		return e.Commit, e.Pending, false
	}
	var best entry
	found := false
	for k, e := range r.Entries {
		if e.Name == name && len(k) > len(agent)+1 && k[len(k)-len(agent)-1:] == "/"+agent && (!found || e.At > best.At) {
			best, found = e, true
		}
	}
	if found {
		return best.Commit, best.Pending, true
	}
	return "", "", false
}

const recordFile = "published.json"

var hashShape = regexp.MustCompile(`^[0-9a-f]{16}$`)

const maxRecordBytes = 1 << 20

func loadRecord(registryDir, project string) (record, error) {
	rec := record{V: 2, Entries: map[string]entry{}}
	b, err := readRegular(filepath.Join(registryDir, project), recordFile)
	if errors.Is(err, fs.ErrNotExist) {
		return rec, nil
	}
	if err != nil {
		return rec, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var got record
	if err := dec.Decode(&got); err != nil || got.V != 2 || dec.More() {
		return rec, errors.New("the publication record is not the shape the Bridge writes")
	}
	for k, e := range got.Entries {
		okOid := func(s string) bool { return s == "" || oidShape.MatchString(s) }
		okHash := func(s string) bool { return s == "" || hashShape.MatchString(s) }
		if k == "" || !okOid(e.Commit) || !okOid(e.Pending) || !nameShape.MatchString(e.Name) || (e.Commit == "" && e.Pending == "") || e.PR < 0 || e.Waiting < 0 || e.Waiting > 1<<20 || e.Authors < 0 || e.Authors > 1<<20 || (e.Branch != "" && !branchFits(e.Name, agentOf(k), e.Branch)) || !okHash(e.Key) || !okHash(e.Input) || (e.Key == "") != (e.Input == "") {
			return rec, errors.New("the publication record holds a value the Bridge does not write")
		}
	}
	for _, e := range got.Entries {
		if owner.Check(e.Owner) != nil { // a second owner is refused (owners_not_supported), as in every other record
			return rec, errors.New("the publication record names an owner this Bridge does not support")
		}
	}
	for _, e := range got.Entries {
		if e.Merge != nil && !e.Merge.valid() {
			return rec, errors.New("the publication record holds a merge mark the Bridge does not write")
		}
	}
	if got.Entries == nil {
		got.Entries = map[string]entry{}
	}
	return got, nil
}

func readRegular(dir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	li, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !li.Mode().IsRegular() || li.Size() > maxRecordBytes {
		return nil, errors.New("not a regular file within the bound")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var buf bytes.Buffer
	_, err = buf.ReadFrom(f)
	return buf.Bytes(), err
}

// saveRecord changes this workspace's entry with mutate and writes the file atomically (a temporary file of the Bridge's own, 0600, renamed over).
func saveRecord(registryDir, project string, id workspace.ID, name, agent string, mutate func(*entry), at time.Time) error {
	rec, err := loadRecord(registryDir, project)
	if err != nil {
		return err
	}
	k := key(string(id), agent)
	e := rec.Entries[k]
	e.Name, e.At = name, at.UTC().Format(time.RFC3339)
	if e.Owner == "" {
		e.Owner = owner.Stored(owner.OwnerOf(string(id))) // a new entry has the owner of its workspace (the fixed one today, stored as nothing)
	}
	mutate(&e)
	rec.Entries[k] = e
	return writeRecord(registryDir, project, rec)
}

// saveRecordFor is saveRecord for a workspace id given as its text (the merge engine does not import the workspace package).
func saveRecordFor(registryDir, project, id, name, agent string, mutate func(*entry), at time.Time) error {
	return saveRecord(registryDir, project, workspace.ID(id), name, agent, mutate, at)
}

func writeRecord(registryDir, project string, rec record) error {
	dir := filepath.Join(registryDir, project)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, recordFile+".tmp-")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(b)
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return werr
	}
	if err := os.Chmod(tmp.Name(), 0o600); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, recordFile))
}

// dropRecord removes every entry of this workspace name and agent (any workspace id): the branch is gone from GitHub, nobody owns the name.
func dropRecord(registryDir, project, name, agent string) error {
	_, err := forgetRecord(registryDir, project, name, agent)
	return err
}

// PublishedCommit is the commit the Bridge published for this agent of this workspace, from the publication record alone (never a network call): "" when it never did, or when the record cannot
// be read (WORK-STATE, task #2725, D215: the agent's page says "never published" only for a record that was read; a caller that must tell the two apart uses PublishedCommitRead).
func PublishedCommit(registryDir, project string, id workspace.ID, name, agent string) string {
	c, _ := PublishedCommitRead(registryDir, project, id, name, agent)
	return c
}

// PublishedCommitRead is PublishedCommit with ok false when the record could not be read; a pending (not yet confirmed) tip is never the published commit.
func PublishedCommitRead(registryDir, project string, id workspace.ID, name, agent string) (commit string, ok bool) {
	rec, err := loadRecord(registryDir, project)
	if err != nil {
		return "", false
	}
	c, _, _ := rec.lookup(id, name, agent)
	if !oidShape.MatchString(c) {
		return "", true
	}
	return c, true
}
