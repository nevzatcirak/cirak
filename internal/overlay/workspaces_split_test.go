package overlay

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// SPLIT-1 (task #2047, ADR-022 A2 3.1): a workspace's name in its project. `main` is the empty name and is never written, so every earlier record (and every main) keeps its bytes;
// a further name is written as project_workspace, read back, and refused when it is not a name, when it is `main` itself or when it comes without a project.

func TestAMainRecordWritesNoWorkspaceNameAndAFurtherNameRoundTrips(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(context.Background(), boundRec(wsA)); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if strings.Contains(string(raw), "project_workspace") {
		t.Fatalf("main writes a name:\n%s", raw)
	}
	b := boundRec(wsB)
	b.ProjectWorkspace = "b"
	if err := s.PutWorkspace(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	s.Close()
	raw, _ = os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if strings.Count(string(raw), `"project_workspace":"b"`) != 1 {
		t.Fatalf("the name is not written once:\n%s", raw)
	}
	s2, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s2.WorkspaceRecords()
	if err != nil || len(got) != 2 || got[0].ProjectWorkspace != "" || got[1].ProjectWorkspace != "b" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestABadWorkspaceNameIsRefusedAtWriteAndAtRead(t *testing.T) {
	s, err := Open(newDir(t), clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"main", "B", "-b", "1b", "b/c", "b\n", strings.Repeat("b", 17)} {
		r := boundRec(wsA)
		r.ProjectWorkspace = bad
		if err := s.PutWorkspace(context.Background(), r); err == nil {
			t.Errorf("%q: written", bad)
		}
	}
	r := wsRec(wsA)
	r.ProjectWorkspace = "b"
	if err := s.PutWorkspace(context.Background(), r); err == nil {
		t.Error("a name without a project was written")
	}
	// at read: a file whose record says main by name is refused
	dir := newDir(t)
	s3, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	b := boundRec(wsA)
	b.ProjectWorkspace = "b"
	if err := s3.PutWorkspace(context.Background(), b); err != nil {
		t.Fatal(err)
	}
	s3.Close()
	path := filepath.Join(dir, WorkspacesFileName)
	raw, _ := os.ReadFile(path)
	bad := strings.Replace(string(raw), `"project_workspace":"b"`, `"project_workspace":"main"`, 1)
	if bad == string(raw) {
		t.Fatalf("no name in the file:\n%s", raw)
	}
	if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	if s4, err := Open(dir, clockAt(time.Now())); err == nil {
		if _, err = s4.WorkspaceRecords(); err == nil {
			t.Error("a record named main was read")
		}
	}
}
