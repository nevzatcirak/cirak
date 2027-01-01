package archives

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// ARCHIVES-ALL (#3051): "Archives" lists what a removal kept as well as the archived agents: a workspace removed with its export (`<artifact_dir>/<workspace id>/<stamp>/`) and a project removed
// with its copy (`<artifact_dir>/projects/<name>/<stamp>/`). Neither has an entry in a record, so they are found from the folders, each by the manifest it holds (made before this version or not),
// and their id is made from where they are, so it is the same at every look. A folder whose manifest cannot be read is listed as KindUnreadable: named, never sent, never deleted from here.

// The kinds of an archive.
const (
	KindAgent      = "agent"
	KindWorkspace  = "workspace"
	KindProject    = "project"
	KindUnreadable = "unreadable"
)

// The kinds besides agents that "Delete by itself" covers once the person chose them (a bit each).
const (
	AlsoWorkspaces = 1
	AlsoProjects   = 2
)

// ValidAlso says a choice of kinds is one of the four.
func ValidAlso(a int) bool { return a >= 0 && a <= AlsoWorkspaces|AlsoProjects }

func covers(also int, kind string) bool {
	switch kind {
	case KindAgent:
		return true
	case KindWorkspace:
		return also&AlsoWorkspaces != 0
	case KindProject:
		return also&AlsoProjects != 0
	}
	return false // an unreadable folder is never deleted from here
}

// idOfPlace is the id of a folder found without a record: made from the kind and where it is, nothing a request says.
func idOfPlace(kind, owner, stamp string) string {
	h := sha256.Sum256([]byte("archive:" + kind + ":" + owner + ":" + stamp))
	return hex.EncodeToString(h[:6])
}

// validOther is the closed shape of an archive that is not an agent's.
func (a Archive) validOther() bool {
	if !archiveID.MatchString(a.ID) || !archiveStamp.MatchString(a.Stamp) || a.Bytes < 0 || a.Files < 0 || a.At.IsZero() {
		return false
	}
	if _, err := time.Parse(wslife.StampLayout, a.Stamp); err != nil {
		return false
	}
	switch a.Kind {
	case KindWorkspace:
		return receiptHex.MatchString(a.Receipt) && validWS(a.Workspace)
	case KindProject:
		return receiptHex.MatchString(a.Receipt) && archiveName.MatchString(a.Project)
	case KindUnreadable:
		return a.Receipt == "" && (a.Project == "") != (a.Workspace == "") && (a.Workspace == "" || validWS(a.Workspace)) && (a.Project == "" || archiveName.MatchString(a.Project))
	}
	return false
}

// facts is what a folder's manifest says, read loosely: the real check is verifyFolder's.
type facts struct {
	Files []fileEntry `json:"files"`
}

// describe reads the manifest of a folder found without a record. ok is false when it cannot be read.
func describe(dir string) (receipt string, bytesN int64, files int, ok bool) {
	mp := filepath.Join(dir, "manifest.json")
	f, err := os.OpenFile(mp, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", 0, 0, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !wslife.OwnedByBridge(st) || st.Size() > 1<<20 || st.Size() == 0 {
		return "", 0, 0, false
	}
	raw, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || len(raw) > 1<<20 {
		return "", 0, 0, false
	}
	var m facts
	if json.Unmarshal(raw, &m) != nil || m.Files == nil {
		return "", 0, 0, false
	}
	n := int64(len(raw))
	for _, x := range m.Files {
		if x.Size < 0 {
			return "", 0, 0, false
		}
		n += x.Size
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:]), n, len(m.Files), true
}

func stampTime(stamp string) time.Time {
	t, _ := time.Parse(wslife.StampLayout, stamp)
	return t.UTC()
}

func folderItem(kind, ws, project, stamp, dir string) Archive {
	a := Archive{Kind: kind, Stamp: stamp, Workspace: ws, Project: project, At: stampTime(stamp)}
	owner := ws
	if kind == KindProject {
		owner = project
	}
	rc, n, files, ok := describe(dir)
	if !ok {
		a.Kind = KindUnreadable
		a.ID = idOfPlace(KindUnreadable, owner, stamp)
		return a
	}
	a.ID, a.Receipt, a.Bytes, a.Files = idOfPlace(kind, owner, stamp), rc, n, files
	return a
}

func isFolder(base string, name string) bool {
	if !archiveStamp.MatchString(name) {
		return false
	}
	i, err := os.Lstat(filepath.Join(base, name))
	return err == nil && i.IsDir()
}

// scanWorkspace finds the exports of a workspace's folder that its record does not name: workspaces removed with their export.
func scanWorkspace(artifactDir, ws string, recorded []Archive) []Archive {
	base := filepath.Join(artifactDir, ws)
	es, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	named := map[string]bool{}
	for _, r := range recorded {
		named[r.Stamp] = true
	}
	var out []Archive
	for _, e := range es {
		if named[e.Name()] || !isFolder(base, e.Name()) {
			continue
		}
		out = append(out, folderItem(KindWorkspace, ws, "", e.Name(), filepath.Join(base, e.Name())))
	}
	return out
}

// scanProjects finds the copies of removed projects.
func scanProjects(artifactDir string) []Archive {
	group := filepath.Join(artifactDir, "projects")
	if i, err := os.Lstat(group); err != nil || !i.IsDir() {
		return nil
	}
	names, err := os.ReadDir(group)
	if err != nil {
		return nil
	}
	var out []Archive
	for _, n := range names {
		if !archiveName.MatchString(n.Name()) {
			continue
		}
		base := filepath.Join(group, n.Name())
		if i, err := os.Lstat(base); err != nil || !i.IsDir() {
			continue
		}
		es, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range es {
			if isFolder(base, e.Name()) {
				out = append(out, folderItem(KindProject, "", n.Name(), e.Name(), filepath.Join(base, e.Name())))
			}
		}
	}
	return out
}

// verifyFolder is wslife.Verify for the folder of an archive of any kind: a project's copy has the layout of an export and a manifest of its own.
func verifyFolder(a Archive, dir string) error {
	if a.Kind != KindProject {
		_, err := wslife.Verify(dir, a.Receipt)
		return err
	}
	return verifyProject(dir, a.Receipt, a.Project)
}

func verifyProject(dir, receipt, project string) error {
	bad := errDownloadShape
	if !receiptHex.MatchString(receipt) {
		return bad
	}
	if i, err := os.Lstat(dir); err != nil || !i.IsDir() || i.Mode().Perm() != 0o700 || !wslife.OwnedByBridge(i) {
		return bad
	}
	raw, err := readPrivate(filepath.Join(dir, "manifest.json"), 1<<20)
	if err != nil {
		return bad
	}
	if h := sha256.Sum256(raw); hex.EncodeToString(h[:]) != receipt {
		return bad
	}
	var m manifest
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil || dec.More() || m.FormatVersion != 1 || m.Project != project {
		return bad
	}
	want := map[string]bool{"manifest.json": true}
	for _, f := range m.Files {
		if !fileNameOK.MatchString(f.Name) || want[f.Name] || !receiptHex.MatchString(f.Sha256) || f.Size < 0 {
			return bad
		}
		want[f.Name] = true
		p := filepath.Join(dir, f.Name)
		i, err := os.Lstat(p)
		if err != nil || !i.Mode().IsRegular() || i.Mode().Perm() != 0o600 || !wslife.OwnedByBridge(i) || i.Size() != f.Size {
			return bad
		}
		fh, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			return bad
		}
		h := sha256.New()
		_, cerr := io.Copy(h, fh)
		_ = fh.Close()
		if cerr != nil || hex.EncodeToString(h.Sum(nil)) != f.Sha256 {
			return bad
		}
	}
	es, err := os.ReadDir(dir)
	if err != nil || len(es) != len(want) {
		return bad
	}
	for _, e := range es {
		if !want[e.Name()] {
			return bad
		}
	}
	return nil
}

func readPrivate(p string, max int64) ([]byte, error) {
	i, err := os.Lstat(p)
	if err != nil || !i.Mode().IsRegular() || i.Mode().Perm() != 0o600 || !wslife.OwnedByBridge(i) || i.Size() > max || i.Size() == 0 {
		return nil, errDownloadShape
	}
	return os.ReadFile(p)
}
