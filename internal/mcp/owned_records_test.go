package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/projects"
)

type fakeProjectOwners map[string]string

func (f fakeProjectOwners) OwnerOf(name string) (string, bool) { o, ok := f[name]; return o, ok }
func (f fakeProjectOwners) List() []projects.Entry {
	var out []projects.Entry
	for n, o := range f {
		out = append(out, projects.Entry{Name: n, Owner: o})
	}
	return out
}

type fakeWorkspaceOwners map[string]string

func (f fakeWorkspaceOwners) WorkspaceOwner(id string) (string, bool) { o, ok := f[id]; return o, ok }

// ADR-044 P2: the owner of a project, of its workspace and of a workspace by ID is read from the record; a project that is not held, a root and every other kind fall to the resolver below.
func TestTheOwnersOfProjectsAndWorkspacesAreReadFromTheirRecords(t *testing.T) {
	base := func(k access.Kind, id string) string {
		if k == access.KindExecution && id == "exec_x" {
			return "carol"
		}
		return "base"
	}
	o := OwnersWith(base, fakeProjectOwners{"hers": "alice", "plain": ""}, fakeWorkspaceOwners{"ws_a": "alice", "ws_p": ""})
	for _, c := range []struct {
		k    access.Kind
		id   string
		want string
	}{
		{access.KindProject, "hers", "alice"},
		{access.KindProject, "hers/main", "alice"}, // a workspace of a project is the project's
		{access.KindProject, "plain", ""},
		{access.KindProject, "unknown", "base"}, // not held: the resolver below says
		{access.KindProject, "/srv/root", "base"},
		{access.KindWorkspace, "ws_a", "alice"},
		{access.KindWorkspace, "ws_p", ""},
		{access.KindWorkspace, "ws_none", "base"},
		{access.KindExecution, "exec_x", "carol"},
		{access.KindSession, "opencode:ses", "base"},
	} {
		if got := o(c.k, c.id); got != c.want {
			t.Errorf("%s %q: %q, want %q", c.k, c.id, got, c.want)
		}
	}
	if OwnersWith(base, nil, nil)(access.KindProject, "hers") != "base" {
		t.Error("no sources: the resolver below must answer")
	}
}

// ADR-044 P2: a person may onboard a project that does not exist yet (it will be theirs), is refused one that is held by somebody else's name, and uses their own projects only.
func TestAPersonOnboardsANewProjectAndUsesOnlyTheirOwn(t *testing.T) {
	s, _ := ownedServer(t)
	s.ReadOnly = false
	held := fakeProjectOwners{"hers": "alice", "his": "bob", "common": ""}
	s.Projects = &ProjectsConfig{Registry: held}
	s.Owners = OwnersWith(s.Owners, held, nil)
	asPerson(t, "alice")
	ctx := access.WithPerson(context.Background(), "alice")
	for _, c := range []struct {
		tool string
		a    args
		ok   bool
	}{
		{"onboard_repository", args{Name: "brandnew", Remote: "x"}, true},
		{"onboard_repository", args{Name: "hers", Remote: "x"}, true}, // her own: a replay or a retry is hers
		{"onboard_repository", args{Name: "his", Remote: "x"}, false},
		{"onboard_repository", args{Name: "common", Remote: "x"}, false},
		{"create_session", args{Project: "hers"}, true},
		{"create_session", args{Project: "hers", Workspace: "main"}, true},
		{"create_session", args{Project: "his"}, false},
		{"create_session", args{Project: "brandnew"}, false}, // a session in a project that is nobody's yet is not made
		{"publish_branch", args{Project: "his", Agent: "x"}, false},
		{"publish_branch", args{Project: "hers", Agent: "x"}, true},
	} {
		err := s.ownedCall(ctx, c.tool, c.a)
		if c.ok && err != nil {
			t.Errorf("%s %+v: refused: %v", c.tool, c.a, err)
		}
		if !c.ok && (err == nil || !strings.Contains(err.Error(), "project not authorized")) {
			t.Errorf("%s %+v: not refused: %v", c.tool, c.a, err)
		}
	}
}
