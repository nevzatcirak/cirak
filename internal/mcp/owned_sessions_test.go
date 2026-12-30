package mcp

import (
	"context"
	"errors"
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
	s.projectOfSession = func(_ context.Context, qualified string) (string, sessionPlace) {
		switch qualified {
		case "claudecode:in-hers":
			return "hers", placeInProject
		case "claudecode:in-his":
			return "his", placeInProject
		case "claudecode:in-plain":
			return "plain", placeInProject
		case "claudecode:unknown":
			return "", placeUnknown // discovery failed or was short: it is not known where this session lives
		}
		return "", placeInNoProject // a root: the view says it is in no project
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

// Without the test's seam the place of a session is what discovery says: a session that discovery does not list is not known (R2638-D P2-1), so it is nobody's, the fixed owner's too.
func TestAnUnlistedSessionIsNotKnownWhenNoSeamIsSet(t *testing.T) {
	s, _ := ownedServer(t)
	s.DeriveSessionOwners = true
	if p, st := s.sessionPlaceOf(context.Background(), "opencode:ses_c"); st != placeUnknown || p != "" {
		t.Errorf("sessionPlaceOf = %q, %v", p, st)
	}
	if s.seesSessionID(context.Background(), "default", "opencode:ses_c", access.RowActStart) {
		t.Error("a session that is not known is the fixed owner's")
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

// The lookup matches the session's own id: a view of another session that has a project place is not the answer, a session whose view says no project is "in no project", and one that is
// not listed (or any short or failed discovery) is "not known": never the same as "in no project".
func TestTheLookupMatchesTheSessionsOwnIdAndTellsNoProjectFromNotKnown(t *testing.T) {
	views := []Session{{SessionID: "claudecode:other", Project: &ProjectPlace{Name: "hers"}}, {SessionID: "claudecode:mine"}, {SessionID: "claudecode:placed", Project: &ProjectPlace{Name: "his"}}}
	if p, st := placeIn(views, nil, nil, "claudecode:mine"); st != placeInNoProject || p != "" {
		t.Errorf("a session with no place: %q, %v", p, st)
	}
	if p, st := placeIn(views, nil, nil, "claudecode:placed"); st != placeInProject || p != "his" {
		t.Errorf("placeIn = %q, %v", p, st)
	}
	if _, st := placeIn(views, nil, nil, "claudecode:absent"); st != placeUnknown {
		t.Errorf("an absent session: %v", st)
	}
	// a short discovery: even a session that is listed with no project is not known to be in none (the part that would place it may be the one that is missing)
	for name, c := range map[string]struct {
		un  []Unavailable
		err error
	}{"a part unavailable": {un: []Unavailable{{Part: PartOpenCodeSessions, Reason: WhyPartial}}}, "an error": {err: errors.New("more than 1000")}} {
		if _, st := placeIn(views, c.un, c.err, "claudecode:mine"); st != placeUnknown {
			t.Errorf("%s: a listed session with no project is %v, want not known", name, st)
		}
	}
	// a session that is placed in a project is placed even when a part is missing: the view says it
	if p, st := placeIn(views, []Unavailable{{Part: PartOpenCodeSessions, Reason: WhyPartial}}, nil, "claudecode:placed"); st != placeInProject || p != "his" {
		t.Errorf("a placed session in a short discovery: %q, %v", p, st)
	}
}

// R2638-D P2-1: a lookup that finds nothing because discovery failed or was short is NOT "the session is in no project". Bob's session is then refused to everybody but its owner of record;
// the administrator (the fixed owner) gets none of the rows the table refuses it on bob's things (conversation, send), and not even the state row.
func TestAFailedOrShortLookupNeverGivesASessionToTheFixedOwner(t *testing.T) {
	s := sessionsServer(t)
	ctx := context.Background()
	for _, row := range []access.Row{access.RowSeeState, access.RowSeeConversation, access.RowActStart} {
		for _, person := range []string{"default", "alice", "bob"} {
			if s.seesSessionID(ctx, person, "claudecode:unknown", row) {
				t.Errorf("%s on a session whose place is not known, %s: yes", person, row)
			}
		}
	}
	// a session in no project (the view says so) is the fixed owner's, still
	if !s.seesSessionID(ctx, "default", "claudecode:elsewhere", access.RowActStart) || s.seesSessionID(ctx, "alice", "claudecode:elsewhere", access.RowSeeState) {
		t.Error("a session in no project is no longer the fixed owner's alone")
	}
	// a recorded owner of the session is the owner of record whatever the lookup says
	own := s.Owners
	s.Owners = func(k access.Kind, id string) string {
		if k == access.KindSession && id == "claudecode:unknown" {
			return "alice"
		}
		return own(k, id)
	}
	if !s.seesSessionID(ctx, "alice", "claudecode:unknown", access.RowActStart) || s.seesSessionID(ctx, "bob", "claudecode:unknown", access.RowSeeState) {
		t.Error("the owner of record is not the answer when the place is not known")
	}
}

// R2638-D P3-1: the confirm id is asked of the same owner as the session id.
func TestTheConfirmSessionIdIsAskedOfTheOwnerOfItsProjectToo(t *testing.T) {
	s := sessionsServer(t)
	ctx := access.WithPerson(context.Background(), "alice")
	asPerson(t, "alice")
	for _, tool := range []string{"close_session", "archive_session", "send_prompt"} {
		if err := s.ownedCall(ctx, tool, args{SessionID: "claudecode:in-hers", ConfirmSessionID: "claudecode:in-hers"}); err != nil {
			t.Errorf("%s: both her own: %v", tool, err)
		}
		err := s.ownedCall(ctx, tool, args{SessionID: "claudecode:in-hers", ConfirmSessionID: "claudecode:in-his"})
		if err == nil || !strings.Contains(err.Error(), "session not authorized") {
			t.Errorf("%s: her session, his confirm id: %v", tool, err)
		}
		// and the fixed owner's own ids, a confirm id of his project's session: refused to the administrator on a row it has not
		if err := s.ownedCall(access.WithPerson(context.Background(), "default"), tool, args{SessionID: "claudecode:elsewhere", ConfirmSessionID: "claudecode:in-his"}); err == nil {
			t.Errorf("%s: the fixed owner confirms a session of bob's project: no error", tool)
		}
	}
}
