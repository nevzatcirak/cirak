package dashboard

import (
	"context"
	"fmt"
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

// bothReads is a source as the live Bridge is: the list holds counts only; it answers the batch (ProjectWorkspacesOf) and the one (ProjectPagesOf), and counts each kind of read.
type bothReads struct {
	listThenOne
	batches [][]string
	singles int
}

func (b *bothReads) ProjectPagesOf(ctx context.Context, name string) (ProjectPagesModel, error) {
	b.singles++
	return b.listThenOne.ProjectPagesOf(ctx, name)
}

func (b *bothReads) ProjectWorkspacesOf(_ context.Context, names []string) map[string][]ProjectWorkspaceRow {
	b.batches = append(b.batches, append([]string(nil), names...))
	out := map[string][]ProjectWorkspaceRow{}
	for _, n := range names {
		for _, r := range b.full.Rows {
			if r.Name == n {
				out[n] = r.Workspaces
			}
		}
	}
	return out
}

func wsRead(t *testing.T, src ProjectPagesSource, rows []WorkspaceRow) string {
	t.Helper()
	o := Options{Workspaces: &fakeWorkspaces{model: WorkspacesModel{Rows: rows, ActionsOn: true}}, Projects: src, Label: "box"}
	rec := httptest.NewRecorder()
	NewHandlerOptions(NullSource{}, nil, o).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/workspaces", nil))
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	return rec.Body.String()
}

func oneAgentProject(name, id string) ProjectPageRow {
	return ProjectPageRow{Name: name, Workspaces: []ProjectWorkspaceRow{{Name: "main", State: "stopped", ID: id, Agents: []ProjectAgentRow{{Name: "kindi", Directory: "/work/kindi", Title: "Job of " + name}}}}}
}

// FIX-2979 (D's P2-1 of #2971): the page of workspaces asks for the rows the way Home does: ONE batch read for all the projects, and the one-by-one read only for a source that has no batch.
func TestWorkspacesAsksOneBatchReadAndNoWholeModelBuildWhenTheSourceHasTheBatch(t *testing.T) {
	src := &bothReads{listThenOne: listThenOne{full: ProjectPagesModel{Rows: []ProjectPageRow{oneAgentProject("portfolio", wlA), oneAgentProject("cirak", wlB)}}}}
	b := wsRead(t, src, wlRows()[:2])
	if len(src.batches) != 1 || src.singles != 0 || len(src.asked) != 0 {
		t.Errorf("batch reads %v, single reads %d %v: want one batch and no single", src.batches, src.singles, src.asked)
	}
	if strings.Contains(b, "No agent has worked here yet.") || !strings.Contains(b, "Kindi") {
		t.Errorf("the batch rows did not reach the page")
	}
}

func TestWorkspacesFallsBackToOneReadPerProjectOnlyForASourceWithoutTheBatch(t *testing.T) {
	src := &listThenOne{full: ProjectPagesModel{Rows: []ProjectPageRow{oneAgentProject("portfolio", wlA), oneAgentProject("cirak", wlB)}}}
	b := wsRead(t, src, wlRows()[:2])
	if len(src.asked) != 2 || strings.Contains(b, "No agent has worked here yet.") {
		t.Errorf("single reads %v", src.asked)
	}
}

// the bound is Home's: 24 projects at most are asked for, in the order of the list.
func TestWorkspacesAsksForAtMost24ProjectsLikeHome(t *testing.T) {
	full := ProjectPagesModel{}
	for i := 0; i < 30; i++ {
		full.Rows = append(full.Rows, oneAgentProject(fmt.Sprintf("p%02d", i), wlA))
	}
	src := &bothReads{listThenOne: listThenOne{full: full}}
	wsRead(t, src, wlRows()[:1])
	if len(src.batches) != 1 || len(src.batches[0]) != 24 || src.batches[0][0] != "p00" || src.batches[0][23] != "p23" {
		t.Errorf("batches %v", src.batches)
	}
}

// what is not asked: a project that already carries its rows, a project the list says holds no workspace, a name that is not a project's name.
func TestWorkspacesDoesNotAskForAProjectThatHasRowsHoldsNoneOrHasNoName(t *testing.T) {
	full := ProjectPagesModel{Rows: []ProjectPageRow{oneAgentProject("asked", wlA), oneAgentProject("empty", wlB), oneAgentProject("has-rows", wlC), oneAgentProject("Bad Name", wlD)}}
	src := &bothReads{listThenOne: listThenOne{full: full}}
	// the list: "has-rows" carries its rows already; "empty" counts none; "Bad Name" is no name
	list := &listCarrying{bothReads: src}
	wsRead(t, list, wlRows()[:3])
	if len(src.batches) != 1 || strings.Join(src.batches[0], ",") != "asked" {
		t.Errorf("batches %v, want only [asked]", src.batches)
	}
}

type listCarrying struct{ *bothReads }

func (l *listCarrying) ProjectPages(ctx context.Context) (ProjectPagesModel, error) {
	m, _ := l.bothReads.listThenOne.ProjectPages(ctx)
	for i, r := range m.Rows {
		switch r.Name {
		case "empty":
			m.Rows[i].Held = &ProjectHeld{}
		case "has-rows":
			m.Rows[i].Workspaces = l.full.Rows[i].Workspaces
		}
	}
	return m, nil
}
