package mcp

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/access"
)

// ADR-044 P1, the Chat side: with Owners set, every list holds what the person may see, a tool that names a thing the person may not use answers exactly as for a thing that does not
// exist (same code, same words), before anything is read, and a person is no longer refused the tool as a whole (ownedCall asks the table of the thing).
func ownedServer(t *testing.T) (*Server, *dashNative) {
	t.Helper()
	s, n := newDashServer(t, []string{"ses_a", "ses_b"}, nil)
	s.Owners = func(k access.Kind, id string) string {
		switch id {
		case "opencode:ses_a", "exec_bob":
			return "bob"
		case "opencode:ses_b", "exec_carol":
			return "carol"
		}
		return ""
	}
	return s, n
}

func asPerson(t *testing.T, p string) {
	t.Helper()
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(string) string { return p }
}

func TestEveryListOfTheChatServerHoldsOnlyWhatThePersonMaySee(t *testing.T) {
	s, _ := ownedServer(t)
	ids := func(person, tool string) []string {
		asPerson(t, person)
		out, err := s.call(context.Background(), tool, args{Limit: 50})
		if err != nil {
			t.Fatalf("%s as %s: %v", tool, person, err)
		}
		var l []Session
		switch v := out.(type) {
		case Sessions:
			l = v.Sessions
		case FoundSessions:
			l = v.Sessions
		default:
			t.Fatalf("%s: %T", tool, out)
		}
		var got []string
		for _, x := range l {
			got = append(got, x.SessionID)
		}
		return got
	}
	for _, tool := range []string{"list_sessions", "find_sessions"} {
		if got := ids("bob", tool); len(got) != 1 || got[0] != "opencode:ses_a" {
			t.Errorf("%s: bob sees %v", tool, got)
		}
		if got := ids("carol", tool); len(got) != 1 || got[0] != "opencode:ses_b" {
			t.Errorf("%s: carol sees %v", tool, got)
		}
		if got := ids("default", tool); len(got) != 2 { // the administrator: see: state
			t.Errorf("%s: the administrator sees %v", tool, got)
		}
	}
	// no person in the context of the discovery itself: nothing
	if got, err := s.discoverNative(context.Background()); err != nil || len(got) != 0 {
		t.Errorf("a discovery with no person holds %d (%v)", len(got), err)
	}
}

func TestAToolThatNamesAThingOfAnotherPersonAnswersAsForOneThatIsNotThere(t *testing.T) {
	s, n := ownedServer(t)
	s.ReadOnly = false // the refusal of a mutation by ownership comes before anything is done, with the read-only Bridge's gate out of the way
	asPerson(t, "bob")
	// an id outside the ACL is what "not there" is for a session
	_, want := s.call(context.Background(), "get_session", args{SessionID: "opencode:ses_nowhere"})
	if want == nil || !strings.Contains(want.Error(), "not authorized") {
		t.Fatalf("an unknown session answers %v", want)
	}
	n0 := len(n.log())
	for _, tool := range []string{"get_session", "read_session_history", "send_prompt", "get_harness_capabilities", "archive_session", "close_session", "interrupt_execution"} {
		a := args{SessionID: "opencode:ses_b", Prompt: "x", IdempotencyKey: "key-00000001", ExecutionID: "exec_carol"}
		if tool == "interrupt_execution" {
			a.SessionID = ""
		}
		_, err := s.call(context.Background(), tool, a)
		if err == nil {
			t.Errorf("%s: carol's thing was served to bob", tool)
			continue
		}
		wantErr := want.Error()
		if tool == "interrupt_execution" {
			wantErr = "NOT_FOUND: execution not found" // what an execution id that is not held answers
			if ee := err.Error(); !strings.Contains(ee, "execution not found") {
				t.Errorf("%s answers %v", tool, ee)
			}
			continue
		}
		if err.Error() != wantErr {
			t.Errorf("%s: not-yours answers %q, not-there answers %q", tool, err, wantErr)
		}
	}
	if got := n.log()[n0:]; len(got) != 0 {
		t.Errorf("a thing of another person made native requests: %v", got)
	}
	// bob's own session is served as before
	if _, err := s.call(context.Background(), "get_session", args{SessionID: "opencode:ses_a"}); err != nil {
		t.Errorf("bob's own session: %v", err)
	}
}

func TestWithNoOwnersNothingChangesAndASecondPersonIsStillRefusedEveryTool(t *testing.T) {
	s, _ := newDashServer(t, []string{"ses_a"}, nil)
	asPerson(t, "bob")
	if _, err := s.call(context.Background(), "list_sessions", args{}); err == nil || !strings.Contains(err.Error(), "no such tool") {
		t.Errorf("a second person with no Owners set was not refused: %v", err)
	}
}

// A Claude Code session is a session: list_sessions holds it for its owner only, and delete_session, which names a second session to confirm, is refused for the second name as well.
func TestTheChatListsAClaudeSessionForItsOwnerOnlyAndAConfirmNamesNoOthersSession(t *testing.T) {
	s, _ := newDashServer(t, []string{claudeGlobal}, nil)
	s.Claude = newFakeClaude()
	s.ReadOnly = false
	s.Owners = func(k access.Kind, id string) string {
		if id == "claudecode:"+claudeUUID {
			return "bob"
		}
		return "carol" // every other session is carol's
	}
	count := func(p string) int {
		asPerson(t, p)
		out, err := s.call(context.Background(), "list_sessions", args{})
		if err != nil {
			t.Fatal(err)
		}
		return len(out.(Sessions).Sessions)
	}
	if count("bob") != 1 || count("carol") != 0 {
		t.Errorf("bob sees %d, carol %d", count("bob"), count("carol"))
	}
	asPerson(t, "carol")
	_, err := s.call(context.Background(), "delete_session", args{SessionID: "opencode:ses_carols", ConfirmSessionID: "claudecode:" + claudeUUID})
	if err == nil || !strings.Contains(err.Error(), "session not authorized") {
		t.Errorf("a confirm that names bob's session: %v", err)
	}
}
