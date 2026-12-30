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
	if !strings.Contains(b, want) || strings.Contains(b, "No workspace yet") {
		t.Errorf("the list does not say %q: %s", want, b)
	}
}

func TestTheListSaysNoWorkspaceOnlyWhereNoneIsHeldOrKnown(t *testing.T) {
	for name, h := range map[string]*ProjectHeld{"none held": {}, "not told": nil, "absurd": {Workspaces: 1 << 20, Agents: 5}, "negative agents": {Workspaces: 1, Agents: -1}} {
		m, _ := stoppedModel()
		m.Rows[0].Held = h
		if b := liveGet(t, m, "/projects"); !strings.Contains(b, "No workspace yet") {
			t.Errorf("%s: the list does not say No workspace yet", name)
		}
	}
	m, _ := stoppedModel()
	m.Rows[0].Held = &ProjectHeld{Workspaces: 1, Agents: 1}
	if b := liveGet(t, m, "/projects"); !strings.Contains(b, "1 workspace, 1 agent") {
		t.Error("the singular form is not used")
	}
}
