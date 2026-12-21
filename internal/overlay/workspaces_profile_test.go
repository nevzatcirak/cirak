package overlay

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ADR-038 A2 HP2: workspaces.json records the profile a workspace was rendered from, its version then, and the names of the files bound into it. Never a value.

func TestARecordWithoutAProfileKeepsTheOldBytes(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(context.Background(), wsRec(wsA)); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	for _, k := range []string{"profile", "profile_version", "profile_files"} {
		if strings.Contains(string(raw), k) {
			t.Errorf("a record with no profile writes %q:\n%s", k, raw)
		}
	}
}

func TestTheProfileOfAWorkspaceRoundTrips(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	r := wsRec(wsA)
	r.Profile, r.ProfileVersion, r.ProfileFiles = "team-a", 7, []string{"gitconfig", "github_token"}
	if err := s.PutWorkspace(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s2.WorkspaceRecords()
	if err != nil || len(got) != 1 || got[0].Profile != "team-a" || got[0].ProfileVersion != 7 || len(got[0].ProfileFiles) != 2 || got[0].ProfileFiles[1] != "github_token" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestABadProfileRecordIsRefusedAtWriteAndAtRead(t *testing.T) {
	s, err := Open(newDir(t), clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	for name, mod := range map[string]func(*WorkspaceRecord){
		"upper name":              func(r *WorkspaceRecord) { r.Profile, r.ProfileVersion = "Team", 1 },
		"slash name":              func(r *WorkspaceRecord) { r.Profile, r.ProfileVersion = "a/b", 1 },
		"version without a name":  func(r *WorkspaceRecord) { r.ProfileVersion = 1 },
		"name without a version":  func(r *WorkspaceRecord) { r.Profile = "team-a" },
		"negative version":        func(r *WorkspaceRecord) { r.Profile, r.ProfileVersion = "team-a", -1 },
		"huge version":            func(r *WorkspaceRecord) { r.Profile, r.ProfileVersion = "team-a", 1<<40 },
		"file with a slash":       func(r *WorkspaceRecord) { r.Profile, r.ProfileVersion, r.ProfileFiles = "a", 1, []string{"../x"} },
		"unsorted files":          func(r *WorkspaceRecord) { r.Profile, r.ProfileVersion, r.ProfileFiles = "a", 1, []string{"b", "a"} },
		"duplicate files":         func(r *WorkspaceRecord) { r.Profile, r.ProfileVersion, r.ProfileFiles = "a", 1, []string{"a", "a"} },
		"too many files":          func(r *WorkspaceRecord) { r.Profile, r.ProfileVersion, r.ProfileFiles = "a", 1, manyNames(20) },
		"files without a profile": func(r *WorkspaceRecord) { r.ProfileFiles = []string{"a"} },
	} {
		r := wsRec(wsA)
		mod(&r)
		if err := s.PutWorkspace(context.Background(), r); err == nil {
			t.Errorf("%s: written", name)
		}
	}
}

func manyNames(n int) []string {
	var out []string
	for i := 0; i < n; i++ {
		out = append(out, "f"+string(rune('a'+i)))
	}
	return out
}
