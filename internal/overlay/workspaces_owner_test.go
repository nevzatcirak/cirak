package overlay

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/owner"
)

// ADR-042 M0 (task #2192): the workspace record gains owner and machine. Absent means the fixed owner and the server; neither is ever written for them, so a file of this
// release is byte-identical to one of rc.24 (and rc.24, whose decoder refuses an unknown field, reads it unchanged). A record or a file that names a second owner or another
// machine is refused (owners_not_supported).
func TestAWorkspaceRecordIsTheFixedOwnersOnTheServerAndWritesNeither(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	a := boundRec(wsA)
	a.Owner, a.Machine = owner.Fixed, owner.Machine // the fixed values given explicitly are not written either
	if err := s.PutWorkspace(context.Background(), a); err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(context.Background(), wsRec(wsB)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if strings.Contains(string(raw), `"owner"`) || strings.Contains(string(raw), `"machine"`) {
		t.Fatalf("the fixed owner or the server was written:\n%s", raw)
	}
	// what rc.24 does with this file: its strict decoder (the entry without the two fields) reads it
	var old struct {
		Version    int                  `json:"version"`
		Workspaces []rc24WorkspaceEntry `json:"workspaces"`
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&old); err != nil || len(old.Workspaces) != 2 {
		t.Fatalf("rc.24 cannot read the file: %v", err)
	}
	s2, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s2.WorkspaceRecords()
	if err != nil || len(got) != 2 {
		t.Fatal(got, err)
	}
	for _, r := range got {
		if r.Owner != owner.Fixed || r.Machine != owner.Machine {
			t.Fatalf("%s: owner %q machine %q", r.ID, r.Owner, r.Machine)
		}
	}
	// a file that names the fixed values explicitly is read (a later release may write them)
	s2.Close()
	path := filepath.Join(dir, WorkspacesFileName)
	explicit := strings.Replace(string(raw), `"id":"`+wsA+`"`, `"id":"`+wsA+`","owner":"default","machine":"server"`, 1)
	if explicit == string(raw) {
		t.Fatal("no edit")
	}
	if err := os.WriteFile(path, []byte(explicit), 0o600); err != nil {
		t.Fatal(err)
	}
	s3, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s3.WorkspaceRecords(); err != nil || len(got) != 2 || got[0].Owner != owner.Fixed {
		t.Fatalf("%+v %v", got, err)
	}
	s3.Close()
}

func TestASecondOwnerOrAnotherMachineIsRefusedAtWriteAndAtRead(t *testing.T) {
	s, err := Open(newDir(t), clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	r := wsRec(wsA)
	r.Owner = "alice"
	if err := s.PutWorkspace(context.Background(), r); err == nil {
		t.Error("a second owner was written")
	}
	r = wsRec(wsA)
	r.Machine = "mac"
	if err := s.PutWorkspace(context.Background(), r); err == nil {
		t.Error("another machine was written")
	}
	for _, field := range []string{`"owner":"alice"`, `"machine":"mac"`} {
		dir := newDir(t)
		s, err := Open(dir, clockAt(time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.PutWorkspace(context.Background(), wsRec(wsA)); err != nil {
			t.Fatal(err)
		}
		s.Close()
		path := filepath.Join(dir, WorkspacesFileName)
		raw, _ := os.ReadFile(path)
		bad := strings.Replace(string(raw), `"id":"`+wsA+`"`, `"id":"`+wsA+`",`+field, 1)
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		s2, err := Open(dir, clockAt(time.Now()))
		if err == nil {
			_, err = s2.WorkspaceRecords()
			s2.Close()
		}
		if err == nil {
			t.Errorf("%s: read", field)
		}
	}
}

// rc24WorkspaceEntry is the entry of rc.24 (overlay/workspaces.go at 31e9e50a), kept as that release decodes it.
type rc24WorkspaceEntry struct {
	ID        string `json:"id"`
	Template  string `json:"template"`
	Root      string `json:"root"`
	Worker    string `json:"worker"`
	State     string `json:"state"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	Receipt   string `json:"receipt"`
	// the template state is written only when there is some, so a record without it is byte-identical to every earlier file
	TemplateVersion int      `json:"template_version,omitempty"`
	Options         []string `json:"options,omitempty"`
	AsksAgain       []string `json:"asks_again,omitempty"`
	// the profile state is written only when there is some, so a record without it is byte-identical to every earlier file
	Profile        string   `json:"profile,omitempty"`
	ProfileVersion int      `json:"profile_version,omitempty"`
	ProfileFiles   []string `json:"profile_files,omitempty"`
	// the binding is written only when there is one, so a record without it is byte-identical to every earlier file
	Project       string `json:"project,omitempty"`
	ProjectRemote string `json:"project_remote,omitempty"`
	RootDev       uint64 `json:"root_dev,omitempty"`
	RootIno       uint64 `json:"root_ino,omitempty"`
	// the name is written only for a workspace that is not `main`, so every earlier record (and every `main`) is byte-identical to before (SPLIT-1)
	ProjectWorkspace string `json:"project_workspace,omitempty"`
	// the limits are written only when the workspace has some, so a record without them is byte-identical to every earlier file
	Limits *WorkspaceLimits `json:"limits,omitempty"`
}

// FIX-2620 (R2620-A P2-1): a workspace record that names a second owner is refused at the write, so nothing is written that the reader would drop: the file stays as it was and a reopened
// store holds the fixed owner's record only.
func TestAWorkspaceRecordOfASecondOwnerIsNeverWritten(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.PutWorkspace(ctx, wsRec(wsA)); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	r := wsRec(wsB)
	r.Owner = "alice"
	if err := s.PutWorkspace(ctx, r); err == nil {
		t.Fatal("a second owner's record was written")
	}
	after, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if string(before) != string(after) {
		t.Errorf("the refused write changed the file:\n%s\n%s", before, after)
	}
	s.Close()
	s2, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	got, err := s2.WorkspaceRecords()
	if err != nil || len(got) != 1 || got[0].ID != wsA {
		t.Errorf("reopened: %+v %v", got, err)
	}
	if _, ok := s2.WorkspaceOwner(wsB); ok {
		t.Error("the refused workspace is held")
	}
}
