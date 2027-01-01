package archives

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// Package archives is the record of the archives of agents and their download (ARCHIVE-DOWNLOAD, task #2723, D213, D214). It is apart from internal/workspace/wslife, whose sources are held to
// two file removals by a guard: this package writes a record, reads exports through wslife.Verify, and (in the second slice) removes one export, none of which the delete guard may see.
//
// The record of the archives of agents. An export (ADR-038 6.3) holds the workspace id and the time and nothing of WHICH agent it is of, so the
// page "Archived agents" and a download of one need a record of their own: `<artifact_dir>/<workspace id>/archives.json`, written by the Bridge alone (0600, a temporary file, fsync and a rename,
// never through a link), of a closed shape, at most maxArchivesBytes, every string cleaned when it is written and again when it is read. An entry is made by ArchiveAgent after the export
// verified and before the agent's directory is removed, so a refused archive leaves none. The id of an entry (12 hex digits) is the only name a request ever uses: it is looked up here and
// the export's directory is built from the entry's stamp, which has the shape of a stamp and nothing else.

// ArchivesFile is the record's name in the workspace's directory of the artifact directory.
const ArchivesFile = "archives.json"

const (
	maxArchives      = 256
	maxArchivesBytes = 256 << 10
	maxJobRunes      = 80
)

var (
	receiptHex     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	archiveID      = regexp.MustCompile(`^[0-9a-f]{12}$`)
	archiveStamp   = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)
	archiveAgent   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	archiveName    = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	archiveOID     = regexp.MustCompile(`^[0-9a-f]{40}$`)
	errArchiveFile = errors.New("wslife: the archive record cannot be read")
)

// Archive is one archived agent: what the page lists and what a download is looked up by.
type Archive struct {
	ID        string    `json:"id"`      // 12 hex digits, made at random: the name of a request
	Stamp     string    `json:"stamp"`   // the export's directory name under the workspace's
	Receipt   string    `json:"receipt"` // the export's manifest hash, checked before every download
	Workspace string    `json:"workspace"`
	Name      string    `json:"name"` // the workspace's name in its project
	Project   string    `json:"project"`
	Agent     string    `json:"agent"`
	At        time.Time `json:"at"`
	Bytes     int64     `json:"bytes"`
	Files     int       `json:"files"`
	LastJob   string    `json:"last_job,omitempty"`  // the agent's last job as Chat gave it, cleaned
	Branch    string    `json:"branch,omitempty"`    // the agent's branch at the archive, cleaned
	Published string    `json:"published,omitempty"` // the commit the publication record held for the agent ("" when never)
	// Kind is not in the record: ListArchives sets it (KindAgent for an entry of a record; the others are found from the folders, kinds.go).
	Kind string `json:"-"`
}

type archivesDoc struct {
	V     int       `json:"v"`
	Items []Archive `json:"items"`
}

// AgentFacts is the part of a provider that says the facts of an agent's archive that the export does not hold: its last job, its branch and the commit published for it. It is optional:
// without it the entry says nothing of them and the page says "Not known".
type AgentFacts interface {
	AgentFacts(id workspace.ID, agent string) (lastJob, branch, published string)
}

// newArchiveID is a random id of the shape archiveID.
func newArchiveID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// cleanJobText makes the agent's text one that a page may show: valid UTF-8 (else ""), control, format and direction characters and runs of white space made one space, at most max runes cut
// with "…".
func cleanJobText(s string, max int) string {
	if !utf8.ValidString(s) || max <= 0 {
		return ""
	}
	out := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) || r == 0xFFFD {
			return ' '
		}
		return r
	}, s)), " ")
	if r := []rune(out); len(r) > max {
		out = strings.TrimSpace(string(r[:max])) + "…"
	}
	return out
}

// valid says an entry has the closed shape (every field), so that nothing read back is trusted as it stands.
func (a Archive) valid() bool {
	if a.Kind != "" && a.Kind != KindAgent {
		return a.validOther()
	}
	if !archiveID.MatchString(a.ID) || !archiveStamp.MatchString(a.Stamp) || !receiptHex.MatchString(a.Receipt) || !workspace.ValidID(a.Workspace) || !archiveName.MatchString(a.Name) ||
		!archiveName.MatchString(a.Project) || !archiveAgent.MatchString(a.Agent) || a.Bytes < 0 || a.Files < 0 || a.At.IsZero() {
		return false
	}
	if _, err := time.Parse(wslife.StampLayout, a.Stamp); err != nil {
		return false
	}
	return a.Published == "" || archiveOID.MatchString(a.Published)
}

// cleaned is the entry with its texts cleaned and cut.
func (a Archive) cleaned() Archive {
	a.LastJob = cleanJobText(a.LastJob, maxJobRunes)
	a.Branch = cleanJobText(a.Branch, 80)
	if a.Published != "" && !archiveOID.MatchString(a.Published) {
		a.Published = ""
	}
	a.At = a.At.UTC().Truncate(time.Second)
	return a
}

// Dir is the export's directory: built from the artifact directory, the workspace's id and the entry's stamp (both of closed shape), never from a request.
func (a Archive) Dir(artifactDir string) string {
	if a.Kind == KindProject {
		return filepath.Join(artifactDir, "projects", a.Project, a.Stamp)
	}
	return filepath.Join(artifactDir, a.Workspace, a.Stamp)
}

// validWS says a string is a workspace id (kinds.go does not import the workspace package: a guard names the files that do).
func validWS(s string) bool { return workspace.ValidID(s) }

// recMu serialises every read-modify-write of a record (an archive being made, a delete by hand, the sweep): the Bridge is the only writer and it is one process.
var recMu sync.Mutex

func archivesPath(artifactDir string, id workspace.ID) string {
	return filepath.Join(artifactDir, string(id), ArchivesFile)
}

// readArchives reads a workspace's record: a private regular file of at most maxArchivesBytes, the exact shape, nothing after it. A missing file is an empty record.
func readArchives(artifactDir string, id workspace.ID) ([]Archive, error) {
	f, err := os.OpenFile(archivesPath(artifactDir, id), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, errArchiveFile
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 || !wslife.OwnedByBridge(st) || st.Size() > maxArchivesBytes {
		return nil, errArchiveFile
	}
	b, err := io.ReadAll(io.LimitReader(f, maxArchivesBytes+1))
	if err != nil || len(b) > maxArchivesBytes {
		return nil, errArchiveFile
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var d archivesDoc
	if err := dec.Decode(&d); err != nil || d.V != 1 || dec.More() || len(d.Items) > maxArchives {
		return nil, errArchiveFile
	}
	seen := map[string]bool{}
	for i, a := range d.Items {
		if !a.valid() || a.Workspace != string(id) || seen[a.ID] {
			return nil, errArchiveFile
		}
		seen[a.ID] = true
		d.Items[i] = a.cleaned()
	}
	return d.Items, nil
}

func writeArchives(artifactDir string, id workspace.ID, items []Archive) error {
	b, err := json.Marshal(archivesDoc{V: 1, Items: items})
	if err != nil || len(b) > maxArchivesBytes {
		return errArchiveFile
	}
	dir := filepath.Join(artifactDir, string(id))
	if err := wslife.PrivateDirExists(dir); err != nil {
		return err
	}
	tmp := filepath.Join(dir, ArchivesFile+".tmp")
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = os.Remove(tmp)
		return errors.Join(werr, serr, cerr)
	}
	if err := os.Rename(tmp, filepath.Join(dir, ArchivesFile)); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if d, err := os.Open(dir); err == nil { // the rename is made durable
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// AppendArchive adds an entry to the workspace's record (its id is made here when empty) and returns it. A record that cannot be read is never overwritten: the append fails and the caller
// refuses the archive before anything is removed. At most maxArchives entries are kept; the oldest are the first to be refused to a new one (the append fails, nothing is dropped silently).
func AppendArchive(artifactDir string, a Archive) (Archive, error) {
	recMu.Lock()
	defer recMu.Unlock()
	if !workspace.ValidID(a.Workspace) {
		return Archive{}, errArchiveFile
	}
	id := workspace.ID(a.Workspace)
	items, err := readArchives(artifactDir, id)
	if err != nil {
		return Archive{}, err
	}
	if len(items) >= maxArchives {
		return Archive{}, errArchiveFile
	}
	if a.ID == "" {
		for i := 0; i < 8; i++ {
			n, err := newArchiveID()
			if err != nil {
				return Archive{}, err
			}
			if !archiveHas(items, n) {
				a.ID = n
				break
			}
		}
	}
	a.Kind = KindAgent // an entry of a record is an agent's, whatever the caller set
	a = a.cleaned()
	if !a.valid() || archiveHas(items, a.ID) {
		return Archive{}, errArchiveFile
	}
	if err := writeArchives(artifactDir, id, append(items, a)); err != nil {
		return Archive{}, err
	}
	return a, nil
}

func archiveHas(items []Archive, id string) bool {
	for _, x := range items {
		if x.ID == id {
			return true
		}
	}
	return false
}

// ListArchives reads the records of every workspace under the artifact directory, newest first. A workspace directory whose record cannot be read is skipped (its archives are not listed and
// cannot be downloaded: fail closed), and the count of such directories is returned so that the page can say so.
func ListArchives(artifactDir string) (all []Archive, unreadable int, err error) {
	if err := wslife.CheckArtifactDir(artifactDir); err != nil {
		return nil, 0, err
	}
	es, err := os.ReadDir(artifactDir)
	if err != nil {
		return nil, 0, errArchiveFile
	}
	for _, e := range es {
		if !e.IsDir() || !workspace.ValidID(e.Name()) {
			continue
		}
		items, err := readArchives(artifactDir, workspace.ID(e.Name()))
		if err != nil {
			unreadable++
			continue
		}
		for _, it := range items {
			it.Kind = KindAgent
			all = append(all, it)
		}
		all = append(all, scanWorkspace(artifactDir, e.Name(), items)...)
	}
	all = append(all, scanProjects(artifactDir)...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].At.After(all[j].At) })
	return all, unreadable, nil
}

// FindArchive is the entry of an id (12 hex digits), looked up in every record; false for an id of another shape, an unknown id or a record that cannot be read.
func FindArchive(artifactDir, id string) (Archive, bool) {
	if !archiveID.MatchString(id) {
		return Archive{}, false
	}
	all, _, err := ListArchives(artifactDir)
	if err != nil {
		return Archive{}, false
	}
	for _, a := range all {
		if a.ID == id {
			return a, true
		}
	}
	return Archive{}, false
}

// RemoveArchive takes one entry out of the workspace's record (the archive that made it failed after it was written, or the owner deleted the export). A record that cannot be read is left as
// it is and the call fails; an id that is not in it is not an error.
func RemoveArchive(artifactDir string, id workspace.ID, entry string) error {
	recMu.Lock()
	defer recMu.Unlock()
	items, err := readArchives(artifactDir, id)
	if err != nil {
		return err
	}
	var keep []Archive
	for _, x := range items {
		if x.ID != entry {
			keep = append(keep, x)
		}
	}
	if len(keep) == len(items) {
		return nil
	}
	return writeArchives(artifactDir, id, keep)
}

// Recorder is the record of one artifact directory as wslife.Manager uses it (wslife.ArchiveRecorder).
type Recorder struct{ Dir string }

// Record adds the entry and returns its id.
func (r Recorder) Record(e wslife.ArchiveEntry) (string, error) {
	a, err := AppendArchive(r.Dir, Archive{Stamp: e.Stamp, Receipt: e.Receipt, Workspace: e.Workspace, Name: e.Name, Project: e.Project, Agent: e.Agent, At: e.At, Bytes: e.Bytes, Files: e.Files,
		LastJob: e.LastJob, Branch: e.Branch, Published: e.Published})
	return a.ID, err
}

// Forget takes the entry out again.
func (r Recorder) Forget(ws workspace.ID, id string) error { return RemoveArchive(r.Dir, ws, id) }

var _ wslife.ArchiveRecorder = Recorder{}
