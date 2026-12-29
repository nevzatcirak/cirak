package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/execution"
)

// FIX-2583 (R2583-A P1-1): every tool of the table names a thing, or is a list, and nothing else: a tool in the table with no entry here would be open to a second person by default.
func TestEveryToolOfTheTableHasItsThing(t *testing.T) {
	for name := range access.ToolRows {
		if _, ok := toolThings[name]; !ok {
			t.Errorf("%s is in the table of rows and names no thing: it must be a list, name a session or an execution, or name a project", name)
		}
	}
	for name := range toolThings {
		if _, ok := access.ToolRows[name]; !ok {
			t.Errorf("%s names a thing and has no row", name)
		}
	}
}

// FIX-2583 (P1-1): a person who owns nothing is refused publish_branch, create_session and onboard_repository for a project, a workspace or a root that is the fixed owner's (or whose
// owner nobody knows), and is allowed them for a project that is theirs; the refusal comes before anything is done.
func TestAPersonWhoOwnsNothingIsRefusedTheToolsThatNameAProject(t *testing.T) {
	s, _ := ownedServer(t)
	s.ReadOnly = false
	prev := s.Owners
	s.Owners = func(k access.Kind, id string) string {
		if k == access.KindProject && (id == "mine" || id == "mine/b") {
			return "mallory"
		}
		return prev(k, id)
	}
	asPerson(t, "mallory")
	ctx := access.WithPerson(context.Background(), "mallory")
	for _, c := range []struct {
		tool string
		a    args
		ok   bool
	}{
		{"publish_branch", args{Project: "theirs", Agent: "x"}, false},
		{"publish_branch", args{Project: "mine", Agent: "x"}, true},
		{"publish_branch", args{Project: "mine", Workspace: "b", Agent: "x"}, true},
		{"publish_branch", args{Project: "mine", Workspace: "other", Agent: "x"}, false}, // a workspace of the project is its own thing
		{"create_session", args{Project: "theirs"}, false},
		{"create_session", args{Project: "mine"}, true},
		{"create_session", args{Root: "/srv/anything"}, false},
		{"create_session", args{}, false}, // names nothing: closed
		{"onboard_repository", args{Name: "newone", Remote: "x"}, false},
	} {
		err := s.ownedCall(ctx, c.tool, c.a)
		if c.ok && err != nil {
			t.Errorf("%s %+v: refused: %v", c.tool, c.a, err)
		}
		if !c.ok && (err == nil || !strings.Contains(err.Error(), "project not authorized")) {
			t.Errorf("%s %+v: not refused: %v", c.tool, c.a, err)
		}
	}
	// the call itself, as production makes it: refused with the same words, nothing created
	if _, err := s.call(context.Background(), "create_session", args{Project: "theirs", IdempotencyKey: "k-0000000000000001"}); err == nil || !strings.Contains(err.Error(), "project not authorized") {
		t.Errorf("create_session through call: %v", err)
	}
	// a tool of the row table that names no thing is closed (the table test above keeps it from happening; this keeps the guard)
	saved := toolThings["get_session"]
	delete(toolThings, "get_session")
	t.Cleanup(func() { toolThings["get_session"] = saved })
	if err := s.ownedCall(ctx, "get_session", args{}); err == nil || !strings.Contains(err.Error(), "no such tool") {
		t.Errorf("a tool with no thing: %v", err)
	}
}

type fakeClaudeRuns map[string]execution.Execution

func (f fakeClaudeRuns) Get(id string) (execution.Execution, error) {
	if x, ok := f[id]; ok {
		return x, nil
	}
	return execution.Execution{}, execution.Fail("NOT_FOUND", "execution not found")
}

// FIX-2583 (P2-1): the owner of a Claude Code run is read: its own person sees it, and the fixed owner's and every other person's answer is the miss; a run that is not held is the fixed owner's.
func TestTheOwnerOfAClaudeRunIsRead(t *testing.T) {
	x := execution.Execution{ID: "exec_claude"}
	x.SetOwner("bob")
	fixed := execution.Execution{ID: "exec_fixed"}
	owners := RecordOwners(nil, fakeClaudeRuns{"exec_claude": x, "exec_fixed": fixed})
	if o := owners(access.KindExecution, "exec_claude"); o != "bob" {
		t.Errorf("a Claude run of bob is %q's", o)
	}
	if o := owners(access.KindExecution, "exec_fixed"); o != "" {
		t.Errorf("a fixed owner's run is %q's", o)
	}
	if o := owners(access.KindExecution, "exec_nowhere"); o != "" {
		t.Errorf("a run that is not held is %q's", o)
	}
	if !owners.Sees("bob", access.KindExecution, "exec_claude", access.RowSeeState) || owners.Sees("carol", access.KindExecution, "exec_claude", access.RowSeeState) {
		t.Error("bob's Claude run is not seen by bob only")
	}
}
