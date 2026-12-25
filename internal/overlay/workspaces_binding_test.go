package overlay

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ADR-022 A1 WP1 (task #1810): workspaces.json records the binding of a workspace to a cloned project: its registry name, the remote then and the identity of the project directory.
// No path, no URL, no credential.

func boundRec(id string) WorkspaceRecord {
	r := wsRec(id)
	r.Root = "/srv/clones/api"
	r.Project, r.ProjectRemote, r.RootDev, r.RootIno = "api", "acme/api", 2049, 131075
	return r
}

func TestARecordWithoutABindingKeepsTheOldBytes(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(context.Background(), wsRec(wsA)); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	for _, k := range []string{"project", "project_remote", "root_dev", "root_ino"} {
		if strings.Contains(string(raw), k) {
			t.Errorf("a record with no binding writes %q:\n%s", k, raw)
		}
	}
}

func TestTheBindingOfAWorkspaceRoundTrips(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(context.Background(), boundRec(wsA)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s2.WorkspaceRecords()
	if err != nil || len(got) != 1 || got[0].Project != "api" || got[0].ProjectRemote != "acme/api" || got[0].RootDev != 2049 || got[0].RootIno != 131075 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestABadBindingRecordIsRefusedAtWrite(t *testing.T) {
	s, err := Open(newDir(t), clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	for name, mod := range map[string]func(*WorkspaceRecord){
		"upper case project":          func(r *WorkspaceRecord) { r.Project = "Api" },
		"a slash in the project":      func(r *WorkspaceRecord) { r.Project, r.Root = "a/b", "/srv/clones/a/b" },
		"dot dot":                     func(r *WorkspaceRecord) { r.Project, r.Root = "..", "/srv/clones/.." },
		"a 65 character project":      func(r *WorkspaceRecord) { n := strings.Repeat("a", 65); r.Project, r.Root = n, "/srv/clones/"+n },
		"a newline in the project":    func(r *WorkspaceRecord) { r.Project = "api\n" },
		"the root does not end in it": func(r *WorkspaceRecord) { r.Root = "/srv/clones/other" },
		"no remote":                   func(r *WorkspaceRecord) { r.ProjectRemote = "" },
		"a url as the remote":         func(r *WorkspaceRecord) { r.ProjectRemote = "https://github.com/acme/api" },
		"a remote with a space":       func(r *WorkspaceRecord) { r.ProjectRemote = "acme/a pi" },
		"an upper case organisation":  func(r *WorkspaceRecord) { r.ProjectRemote = "Acme/api" },
		"no inode":                    func(r *WorkspaceRecord) { r.RootIno = 0 },
		"a remote without a project":  func(r *WorkspaceRecord) { r.Project, r.Root = "", "/srv/clones/api" },
		"an inode without a project":  func(r *WorkspaceRecord) { r.Project, r.ProjectRemote, r.RootDev = "", "", 0 },
	} {
		r := boundRec(wsA)
		mod(&r)
		if err := s.PutWorkspace(context.Background(), r); err == nil {
			t.Errorf("%s: written", name)
		}
	}
}

func TestABadBindingInTheFileIsRefusedAtRead(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(context.Background(), boundRec(wsA)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	path := filepath.Join(dir, WorkspacesFileName)
	raw, _ := os.ReadFile(path)
	bad := strings.Replace(string(raw), `"root_ino":131075`, `"root_ino":0`, 1)
	if bad == string(raw) {
		t.Fatalf("the file has no root_ino:\n%s", raw)
	}
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(dir, clockAt(time.Now()))
	if err == nil {
		if _, err = s2.WorkspaceRecords(); err == nil {
			t.Error("a record with a zero inode was read")
		}
	}
}
