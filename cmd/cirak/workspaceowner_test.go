package main

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-044 P2: the owner of a workspace record reaches the overlay's file on a Put (where a second owner is still refused) and the fixed owner's record reads back with
// none and answers WorkspaceOwner with the fixed owner.
func TestTheOwnerOfAWorkspaceRecordReachesTheOverlayStore(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := overlay.Open(dir, overlay.Options{Writer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg := workspace.NewRegistry(wsStateStore{st})
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	rec := workspace.Record{ID: workspaceIDFor("o1", "/srv/clones/api"), Template: "untrusted", Root: "/srv/clones/api", Status: workspace.StatusStopped, CreatedAt: now, UpdatedAt: now}
	if err := reg.Put(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if o, ok := st.WorkspaceOwner(string(rec.ID)); !ok || o != "" {
		t.Errorf("WorkspaceOwner = %q, %v", o, ok)
	}
	if _, ok := st.WorkspaceOwner("ws_zzzzzzzzzzzzzzzzzzzzzzzzzz"); ok {
		t.Error("WorkspaceOwner answers for a workspace that is not held")
	}
	got, _ := reg.List(context.Background())
	if len(got) != 1 || got[0].Owner != "" {
		t.Errorf("the fixed owner's record reads back %+v", got)
	}
	rec.Owner = "alice"
	err = reg.Put(context.Background(), rec)
	if err == nil { // the closed answer of the workspace layer (workspace_unavailable): the store refused a second owner
		t.Error("a second owner's record was not refused through the store")
	}
	if got, _ := reg.List(context.Background()); len(got) != 1 || got[0].Owner != "" {
		t.Errorf("a refused owner changed the file: %+v", got)
	}
}

// ADR-044 P2: the workspace the first create_session makes is made for the person of the request ("" when the request names none: the fixed owner).
func TestTheWorkspaceTheEnsurerMakesIsMadeForThePersonOfTheRequest(t *testing.T) {
	for _, c := range []struct{ name, person, want string }{{"a person", "alice", "alice"}, {"none in the context", "", ""}, {"the fixed owner", "default", ""}} {
		x := newBindFx(t, "untrusted", 4)
		var got []string
		x.ws.createHook = func(s workspace.Spec) { got = append(got, s.Owner) }
		ctx := context.Background()
		if c.person != "" {
			ctx = access.WithPerson(ctx, c.person)
		}
		if _, _, err := x.e.WorkDir(ctx, bindClone+"/api", "pkg"); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: the spec's owner = %q, want %q", c.name, got, c.want)
		}
	}
}

// ADR-044 P2: the Bridge's Owners reads a project's owner from the registry and a workspace's from the workspace registry, and a deployment with neither keeps the resolver it had.
func TestWireOwnersReadsTheRecordsAndASourceThatIsNilAsksNobody(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := overlay.Open(dir, overlay.Options{Writer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg := workspace.NewRegistry(wsStateStore{st})
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	rec := workspace.Record{ID: workspaceIDFor("o2", "/srv/clones/api"), Template: "untrusted", Root: "/srv/clones/api", Status: workspace.StatusStopped, CreatedAt: now, UpdatedAt: now}
	if err := reg.Put(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if o, ok := (registryOwners{reg}).WorkspaceOwner(string(rec.ID)); !ok || o != "" {
		t.Errorf("WorkspaceOwner = %q, %v", o, ok)
	}
	if _, ok := (registryOwners{reg}).WorkspaceOwner("ws_zzzzzzzzzzzzzzzzzzzzzzzzzz"); ok {
		t.Error("a workspace that is not held answers")
	}
	s := &mcp.Server{Owners: func(k access.Kind, id string) string { return "below" }}
	wireOwners(s, nil, nil)
	if got := s.Owners(access.KindProject, "x"); got != "below" {
		t.Errorf("with no source the resolver below answers: %q", got)
	}
	wireOwners(s, nil, &workspaceRuntime{registry: reg})
	if got := s.Owners(access.KindWorkspace, string(rec.ID)); got != "" {
		t.Errorf("the workspace's own record answers: %q", got)
	}
	if got := s.Owners(access.KindWorkspace, "ws_zzzzzzzzzzzzzzzzzzzzzzzzzz"); got != "below" {
		t.Errorf("a workspace not held falls to the resolver below: %q", got)
	}
}

// FIX-2620 (R2620-A P3-4): a workspace store that cannot be read answers "nobody's", which no person (the fixed owner included) is; it never falls to the fixed owner's as "not held" does.
func TestAWorkspaceStoreThatCannotBeReadIsNobodys(t *testing.T) {
	reg := workspace.NewRegistry(brokenState{})
	o, ok := (registryOwners{reg}).WorkspaceOwner("ws_aaaaaaaaaaaaaaaaaaaaaaaaaa")
	if !ok || o == "" || owner.ValidPerson(o) {
		t.Errorf("WorkspaceOwner = %q, %v", o, ok)
	}
	if access.Own("default", o) || access.Own("alice", o) {
		t.Errorf("somebody owns the record of an unreadable store")
	}
}

type brokenState struct{}

func (brokenState) Records(context.Context) ([]workspace.Record, error) {
	return nil, errors.New("unreadable")
}
func (brokenState) Put(context.Context, workspace.Record) error { return errors.New("unreadable") }
func (brokenState) Remove(context.Context, workspace.ID) error  { return errors.New("unreadable") }
