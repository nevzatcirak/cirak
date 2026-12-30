package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/access"
)

func sessionsServer(t *testing.T) *Server {
	t.Helper()
	s, _ := ownedServer(t)
	held := fakeProjectOwners{"hers": "alice", "his": "bob", "plain": ""}
	s.Projects = &ProjectsConfig{Registry: held}
	s.Owners = OwnersWith(s.Owners, held, nil)
	s.DeriveSessionOwners = true
	s.projectOfSession = func(_ context.Context, qualified string) (string, bool) {
		switch qualified {
		case "claudecode:in-hers":
			return "hers", true
		case "claudecode:in-his":
			return "his", true
		case "claudecode:in-plain":
			return "plain", true
		}
		return "", false // a root: no project
	}
	return s
}

// ADR-044 P2 part 2 (DQ-P2-1, the recommendation): a session of a project's workspace is its project's owner's; one in a root nobody owns is the fixed owner's. Off unless the Server says
// a second person can exist, so a Bridge of one person asks nothing more than before.
func TestASessionIsOwnedByTheOwnerOfItsProject(t *testing.T) {
	s := sessionsServer(t)
	ctx := context.Background()
	for _, c := range []struct {
		person, id string
		want       bool
	}{
		{"alice", "claudecode:in-hers", true},
		{"alice", "claudecode:in-his", false},
		{"bob", "claudecode:in-hers", false},
		{"bob", "claudecode:in-his", true},
		{"alice", "claudecode:in-plain", false}, // the fixed owner's project
		{"alice", "claudecode:elsewhere", false},
		{"default", "claudecode:in-plain", true},
		{"default", "claudecode:elsewhere", true},
	} {
		got := s.seesSessionID(ctx, c.person, c.id, access.RowActStart)
		if got != c.want {
			t.Errorf("%s on %s: %v, want %v", c.person, c.id, got, c.want)
		}
	}
	// the one row an administrator has on anybody's thing: see state
	if !s.seesSessionID(ctx, "default", "claudecode:in-hers", access.RowSeeState) {
		t.Error("the administrator does not see the state of a project's session")
	}
	s.DeriveSessionOwners = false
	if s.seesSessionID(ctx, "alice", "claudecode:in-hers", access.RowActStart) {
		t.Error("with derivation off a session is the fixed owner's")
	}
}

// Every by-id tool of a session asks it before anything is read: a session in somebody else's project is answered as one that is not authorized.
func TestAToolThatNamesASessionOfAnotherPersonsProjectIsRefused(t *testing.T) {
	s := sessionsServer(t)
	ctx := access.WithPerson(context.Background(), "alice")
	asPerson(t, "alice")
	for _, tool := range []string{"get_session", "read_session_history", "send_prompt", "archive_session", "close_session"} {
		if err := s.ownedCall(ctx, tool, args{SessionID: "claudecode:in-hers"}); err != nil {
			t.Errorf("%s on her own project's session: %v", tool, err)
		}
		err := s.ownedCall(ctx, tool, args{SessionID: "claudecode:in-his"})
		if err == nil || !strings.Contains(err.Error(), "session not authorized") {
			t.Errorf("%s on his project's session: %v", tool, err)
		}
	}
}

// A list holds the sessions of the person's own projects (and, as the table says for state, nothing else): the project's place is read off the view.
func TestAListOfSessionsHoldsThoseOfTheProjectsOfThePerson(t *testing.T) {
	s := sessionsServer(t)
	views := []Session{
		{SessionID: "claudecode:in-hers", Project: &ProjectPlace{Name: "hers"}},
		{SessionID: "claudecode:in-his", Project: &ProjectPlace{Name: "his"}},
		{SessionID: "claudecode:elsewhere"},
	}
	ids := func(person string) string {
		var out []string
		for _, v := range s.keepMineViews(access.WithPerson(context.Background(), person), views) {
			out = append(out, v.SessionID)
		}
		return strings.Join(out, ",")
	}
	if got := ids("alice"); got != "claudecode:in-hers" {
		t.Errorf("alice: %s", got)
	}
	if got := ids("bob"); got != "claudecode:in-his" {
		t.Errorf("bob: %s", got)
	}
	if got := ids("default"); got != "claudecode:in-hers,claudecode:in-his,claudecode:elsewhere" {
		t.Errorf("the administrator's list of state: %s", got)
	}
}

// Without the test's seam the project of a session is what discovery says: a native session of the rig lives in no project, so it is the fixed owner's, and the lookup answers "none".
func TestTheProjectOfASessionComesFromDiscoveryWhenNoSeamIsSet(t *testing.T) {
	s, _ := ownedServer(t)
	s.DeriveSessionOwners = true
	if p, ok := s.sessionProject(context.Background(), "opencode:ses_c"); ok || p != "" {
		t.Errorf("sessionProject = %q, %v", p, ok)
	}
	if !s.seesSessionID(context.Background(), "default", "opencode:ses_c", access.RowActStart) {
		t.Error("a session in no project is not the fixed owner's")
	}
}

// With derivation off a list asks nothing of the project: every session is the fixed owner's, as before the slice.
func TestWithDerivationOffAListIsTheFixedOwnersAsBefore(t *testing.T) {
	s := sessionsServer(t)
	s.DeriveSessionOwners = false
	views := []Session{{SessionID: "claudecode:in-hers", Project: &ProjectPlace{Name: "hers"}}}
	if got := s.keepMineViews(access.WithPerson(context.Background(), "alice"), views); len(got) != 0 {
		t.Errorf("alice sees %v", got)
	}
	if got := s.keepMineViews(access.WithPerson(context.Background(), "default"), views); len(got) != 1 {
		t.Errorf("the fixed owner sees %v", got)
	}
}

// The console's by-id reads ask the same question: a session of another person's project is not mine to read, one of my own project is.
func TestTheDashboardSourceAsksTheSameQuestionOfASessionById(t *testing.T) {
	s := sessionsServer(t)
	d := &dashSource{srv: s}
	if !d.mine(access.WithPerson(context.Background(), "alice"), "claudecode:in-hers", access.RowSeeConversation) {
		t.Error("alice does not see her project's session")
	}
	if d.mine(access.WithPerson(context.Background(), "alice"), "claudecode:in-his", access.RowSeeConversation) {
		t.Error("alice sees bob's project's session")
	}
	if d.mine(context.Background(), "claudecode:in-hers", access.RowSeeConversation) {
		t.Error("a context with no person sees a session")
	}
}

// The lookup matches the session's own id: a view of another session that has a project place is not the answer.
func TestTheLookupMatchesTheSessionsOwnId(t *testing.T) {
	views := []Session{{SessionID: "claudecode:other", Project: &ProjectPlace{Name: "hers"}}, {SessionID: "claudecode:mine"}, {SessionID: "claudecode:placed", Project: &ProjectPlace{Name: "his"}}}
	if p, ok := projectIn(views, "claudecode:mine"); ok {
		t.Errorf("a session with no place was given the project %q", p)
	}
	if p, ok := projectIn(views, "claudecode:placed"); !ok || p != "his" {
		t.Errorf("projectIn = %q, %v", p, ok)
	}
	if _, ok := projectIn(views, "claudecode:absent"); ok {
		t.Error("an absent session was placed")
	}
}
