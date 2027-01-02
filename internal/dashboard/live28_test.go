package dashboard

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// CONSOLE-LIVE-28 (task #2652) item 1: the Projects list and the project's own page say the same of a project whose workspaces are stopped.

func stoppedModel() (ProjectPagesModel, []ProjectWorkspaceRow) {
	rows := []ProjectWorkspaceRow{
		{Name: "main", State: "stopped", Agents: []ProjectAgentRow{{Name: "main", Directory: "/work", Branch: "main"}}},
		{Name: "second", State: "stopped", Agents: []ProjectAgentRow{{Name: "kindi", Directory: "/work/kindi", Branch: "x"}, {Name: "sinan", Directory: "/work/sinan", Branch: "y"}, {Name: "hopper", Directory: "/work/hopper", Branch: "z"}}},
	}
	m := projectModel()
	m.Rows = []ProjectPageRow{projectRow("cirak")}
	return m, rows
}

func liveGet(t *testing.T, m ProjectPagesModel, path string) string {
	t.Helper()
	h := NewHandlerOptions(NullSource{}, nil, Options{Now: func() time.Time { return time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC) }, Projects: fakeProjectPages{m: m}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	if rec.Code != 200 {
		t.Fatalf("%s: %d", path, rec.Code)
	}
	return rec.Body.String()
}

func TestTheListAndThePageCountAProjectWithStoppedWorkspacesAlike(t *testing.T) {
	m, rows := stoppedModel()
	page := m
	page.Rows = []ProjectPageRow{projectRow("cirak")}
	page.Rows[0].Workspaces = rows
	list := m
	list.Rows = []ProjectPageRow{projectRow("cirak")}
	list.Rows[0].Held = &ProjectHeld{Workspaces: 2, Agents: 4} // what the real list's source gives: numbers, no rows
	const want = "2 workspaces, 4 agents"
	if b := liveGet(t, page, "/projects/cirak"); !strings.Contains(b, want) {
		t.Errorf("the page lacks %q", want)
	}
	b := liveGet(t, list, "/projects")
	if strings.Contains(b, want) || strings.Contains(b, "workspaces") {
		t.Errorf("the list counts workspaces (D254 point 8: one line on the state, no counts): %s", b)
	}
}

func TestTheListSaysNoWorkspaceOnlyWhereNoneIsHeldOrKnown(t *testing.T) {
	for name, h := range map[string]*ProjectHeld{"none held": {}, "not told": nil, "absurd": {Workspaces: 1 << 20, Agents: 5}, "negative agents": {Workspaces: 1, Agents: -1}} {
		m, _ := stoppedModel()
		m.Rows[0].Held = h
		if b := liveGet(t, m, "/projects"); strings.Contains(b, "No workspace yet") || strings.Contains(b, "workspace") {
			t.Errorf("%s: the list counts or names workspaces", name)
		}
	}
	m, _ := stoppedModel()
	m.Rows[0].Held = &ProjectHeld{Workspaces: 1, Agents: 1}
	if b := liveGet(t, m, "/projects"); strings.Contains(b, "1 workspace, 1 agent") {
		t.Error("the list counts")
	}
}

// CONSOLE-LIVE-28 item 3: the page of an agent whose workspace is stopped.

func stoppedAgentModel(state string, last *AgentLast) ProjectPagesModel {
	m := projectModel()
	m.Rows = []ProjectPageRow{projectRow("cirak")}
	m.Rows[0].Workspaces = []ProjectWorkspaceRow{{Name: "main", State: state, Agents: []ProjectAgentRow{{Name: "kindi", Directory: "/work/kindi", Branch: "x", Last: last}}}}
	return m
}

func TestAStoppedAgentsPageSaysWhatItDidLastFromTheHost(t *testing.T) {
	b := liveGet(t, stoppedAgentModel("stopped", &AgentLast{Asked: "Fix the sign-out", Answer: "I fixed the sign-out."}), "/projects/cirak/main/kindi")
	for _, w := range []string{"Fix the sign-out", "I fixed the sign-out."} {
		if !strings.Contains(b, w) {
			t.Errorf("the page lacks %q", w)
		}
	}
	if strings.Contains(b, "Nothing to read here yet") {
		t.Error("the page says it is empty, and it is not")
	}
}

func TestAStoppedAgentWithNothingToReadSaysWhyAndWhatStartDoes(t *testing.T) {
	b := liveGet(t, stoppedAgentModel("stopped", nil), "/projects/cirak/main/kindi")
	if !strings.Contains(b, `<p class="label agent-quiet">Nothing to read here yet. The workspace is stopped`) || !strings.Contains(b, "Start brings it up and changes nothing else") {
		t.Errorf("no sentence: %s", b)
	}
	if b := liveGet(t, stoppedAgentModel("running", nil), "/projects/cirak/main/kindi"); strings.Contains(b, "agent-quiet") {
		t.Error("a running workspace says it is stopped")
	}
}

func TestTheBootstrapPromptIsNotShownAsWhatAStoppedAgentWasAsked(t *testing.T) {
	b := liveGet(t, stoppedAgentModel("stopped", &AgentLast{Asked: bootstrapPromptText, Answer: "ready"}), "/projects/cirak/main/kindi")
	if strings.Contains(b, strings.TrimSpace(bootstrapPromptText)[:30]) || !strings.Contains(b, "ready") {
		t.Error("the bootstrap prompt is shown, or the answer is not")
	}
	if b := liveGet(t, stoppedAgentModel("stopped", &AgentLast{Asked: bootstrapPromptText}), "/projects/cirak/main/kindi"); !strings.Contains(b, "agent-quiet") {
		t.Error("nothing left after cleaning must say why the page is empty")
	}
}

func TestADormantWorkspaceSaysItToo(t *testing.T) {
	if b := liveGet(t, stoppedAgentModel("dormant", nil), "/projects/cirak/main/kindi"); !strings.Contains(b, "agent-quiet") {
		t.Error("a dormant workspace gives no sentence")
	}
}
