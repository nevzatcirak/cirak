package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// FIX-REMOVE-PAGE part 3 (#2949): on the live Bridge /workspaces said "No agent has worked here yet." for workspaces that hold 1, 3 and 3 agents (all asleep), because the list of projects never reads a
// workspace (it only counts what a project holds) and the page took its agents from that list. The page of ONE project shows them; so does /workspaces now.

// listThenOne is a source as the live Bridge is: the list carries no workspace, only what each project holds; the page of one project carries them.
type listThenOne struct {
	full  ProjectPagesModel
	asked []string
}

func (s *listThenOne) ProjectPages(context.Context) (ProjectPagesModel, error) {
	m := s.full
	m.Rows = nil
	for _, r := range s.full.Rows {
		held := ProjectHeld{}
		for _, w := range r.Workspaces {
			held.Workspaces++
			held.Agents += len(w.Agents)
		}
		r.Workspaces, r.Held = nil, &held
		m.Rows = append(m.Rows, r)
	}
	return m, nil
}

func (s *listThenOne) ProjectPagesOf(_ context.Context, name string) (ProjectPagesModel, error) {
	s.asked = append(s.asked, name)
	m := s.full
	m.Rows = nil
	for _, r := range s.full.Rows {
		if r.Name == name {
			m.Rows = append(m.Rows, r)
		}
	}
	return m, nil
}

func TestWorkspacesNamesTheAgentsOfSleepingWorkspacesThatTheListOfProjectsDoesNotRead(t *testing.T) {
	agent := func(n string) ProjectAgentRow {
		return ProjectAgentRow{Name: n, Directory: "/work/" + n, Title: "Job of " + n}
	}
	src := &listThenOne{full: ProjectPagesModel{Rows: []ProjectPageRow{
		{Name: "portfolio", Workspaces: []ProjectWorkspaceRow{{Name: "main", State: "stopped", ID: wlA, Agents: []ProjectAgentRow{agent("kindi")}}}},
		{Name: "cirak", Workspaces: []ProjectWorkspaceRow{
			{Name: "main", State: "stopped", ID: wlB, Agents: []ProjectAgentRow{agent("hopper"), agent("popper"), agent("sinan")}},
			{Name: "stuck-worker", State: "stopped", ID: wlC, Agents: []ProjectAgentRow{agent("amdahl"), agent("curie"), agent("cezeri")}}}},
	}}}
	o := Options{Workspaces: &fakeWorkspaces{model: WorkspacesModel{Rows: wlRows()[:3], ActionsOn: true}}, Projects: src, Label: "box"}
	rec := httptest.NewRecorder()
	NewHandlerOptions(NullSource{}, nil, o).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/workspaces", nil))
	b := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	if strings.Contains(b, "No agent has worked here yet.") {
		t.Errorf("a workspace that holds agents says none worked there")
	}
	for _, n := range []string{"Kindi", "Hopper", "Popper", "Sinan", "Amdahl", "Curie", "Cezeri"} {
		if !strings.Contains(b, n) {
			t.Errorf("the page does not name the agent %s", n)
		}
	}
	if strings.Join(src.asked, ",") != "cirak,portfolio" && strings.Join(src.asked, ",") != "portfolio,cirak" {
		t.Errorf("the pages of one project were asked for %v", src.asked)
	}
}
