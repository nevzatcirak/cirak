package dashboard

import (
	"context"
	"fmt"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

// SHARE-2 (task #2048, ADR-022 A2 section 6): the project's page lists its workspaces with their agents.

func agentsModel(ws ...ProjectWorkspaceRow) ProjectPagesModel {
	m := projectModel()
	m.Rows[0].Workspaces = ws
	return m
}

func TestTheProjectPageListsItsWorkspacesWithTheirAgentsBranchesAndLastRun(t *testing.T) {
	when := time.Date(2026, 12, 26, 21, 5, 0, 0, time.UTC)
	w, body := getProjects(t, agentsModel(ProjectWorkspaceRow{Name: "main", State: "running", Agents: []ProjectAgentRow{
		{Name: "a2", Directory: "/work/a2", Branch: "cirak/a2", Running: true, LastRun: when},
		{Name: "main", Directory: "/work/main", Branch: "cirak/main"},
	}}, ProjectWorkspaceRow{Name: "b", State: "stopped"}), "/projects/api")
	if w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	for _, want := range []string{"Workspaces and agents", `<h3>main <span class="chip">running</span></h3>`, `<h3>b <span class="chip">stopped</span></h3>`,
		`<th scope="row">a2</th><td>/work/a2</td><td>cirak/a2</td><td>running</td><td>2026-12-26 21:05 UTC</td>`,
		`<th scope="row">main</th><td>/work/main</td><td>cirak/main</td><td>no</td><td>no run yet</td>`, "No agent yet."} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}

func TestAProjectWithoutWorkspacesHasNoAgentsSectionAndTheListNeverShowsAgents(t *testing.T) {
	_, body := getProjects(t, projectModel(), "/projects/api")
	if strings.Contains(body, "Workspaces and agents") {
		t.Error("an agents section without a workspace")
	}
	m := agentsModel(ProjectWorkspaceRow{Name: "main", State: "running", Agents: []ProjectAgentRow{{Name: "main", Directory: "/work/main", Branch: "cirak/main"}}})
	_, list := getProjects(t, m, "/projects")
	if strings.Contains(list, "cirak/main") || strings.Contains(list, "/work/main") {
		t.Error("the list shows an agent")
	}
}

// Every name and word a source gives is checked against its closed shape: a name or directory that is not one is left out, a branch that is not safe is "unknown", a state that is not a word
// is "unknown", and nothing is written unescaped.
func TestWhatASourceGivesAboutAgentsIsCheckedAndEscaped(t *testing.T) {
	_, body := getProjects(t, agentsModel(
		ProjectWorkspaceRow{Name: "main", State: "/srv/clones/secret", Agents: []ProjectAgentRow{
			{Name: "ok", Directory: "/work/ok", Branch: "cirak/ok"},
			{Name: "Bad Name", Directory: "/work/x"},
			{Name: "etc", Directory: "/etc/passwd"},
			{Name: "dots", Directory: "/work/../etc"},
			{Name: "evil", Directory: "/work/evil", Branch: `<script>alert(1)</script>`},
			{Name: "dd", Directory: "/work/dd", Branch: "a..b"},
			{Name: "lock", Directory: "/work/lock", Branch: "x.lock"},
		}},
		ProjectWorkspaceRow{Name: "../x", State: "running"},
		ProjectWorkspaceRow{Name: "B", State: "running"},
	), "/projects/api")
	if strings.Contains(body, "<script>alert") || strings.Contains(body, "/srv/clones") || strings.Contains(body, "/etc/passwd") || strings.Contains(body, "Bad Name") || strings.Contains(body, "../x") {
		t.Error("something of a source was shown that is not one of the closed shapes")
	}
	if !strings.Contains(body, `<span class="chip">unknown</span>`) {
		t.Error("a state that is not a word is not told as unknown")
	}
	if n := strings.Count(body, "<td>unknown</td>"); n != 3 { // evil, dd, lock
		t.Errorf("%d branches told as unknown, want 3", n)
	}
	if !strings.Contains(body, `<th scope="row">ok</th><td>/work/ok</td><td>cirak/ok</td>`) {
		t.Error("the good agent is not listed")
	}
}

func TestTheAgentsAndTheWorkspacesOfAPageAreCapped(t *testing.T) {
	var ags []ProjectAgentRow
	for i := 0; i < 40; i++ {
		n := fmt.Sprintf("a%d", i)
		ags = append(ags, ProjectAgentRow{Name: n, Directory: "/work/" + n, Branch: "cirak/" + n})
	}
	var wss []ProjectWorkspaceRow
	for i := 0; i < 20; i++ {
		wss = append(wss, ProjectWorkspaceRow{Name: fmt.Sprintf("w%d", i), State: "running", Agents: ags[:1]})
	}
	wss[0].Agents = ags
	_, body := getProjects(t, agentsModel(wss...), "/projects/api")
	if !strings.Contains(body, "8 more agents are not listed.") {
		t.Error("the agents are not capped at 32 with a count")
	}
	if n := len(regexp.MustCompile(`<h3>w\d+ `).FindAllString(body, -1)); n != 16 {
		t.Errorf("%d workspaces listed, want 16", n)
	}
}

// task #2079, review #2076 P2-2 (a): a source that offers the page of one project is asked for it by that page and by no other; the list is asked for the whole model, which carries no workspace.
type oneSource struct {
	fakeProjectPages
	list, one []string
}

func (o *oneSource) ProjectPages(ctx context.Context) (ProjectPagesModel, error) {
	o.list = append(o.list, "list")
	return o.fakeProjectPages.ProjectPages(ctx)
}

func (o *oneSource) ProjectPagesOf(ctx context.Context, name string) (ProjectPagesModel, error) {
	o.one = append(o.one, name)
	return o.fakeProjectPages.ProjectPages(ctx)
}

func TestTheListOfProjectsNeverAsksForAProjectsWorkspacesAndAPageAsksForItsOwn(t *testing.T) {
	src := &oneSource{fakeProjectPages: fakeProjectPages{m: agentsModel(ProjectWorkspaceRow{Name: "main", State: "running", Agents: []ProjectAgentRow{{Name: "main", Directory: "/work/main", Branch: "cirak/main"}}})}}
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: src})
	for _, path := range []string{"/projects", "/projects/api", "/projects/db"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	if len(src.list) != 1 || strings.Join(src.one, ",") != "api,db" {
		t.Errorf("the list was asked %d times, the pages for %v; want 1 and [api db]", len(src.list), src.one)
	}
}

// FIX-2270 (P2-1 of #2273): the agents card says what archiving an agent keeps and what it does not, where the person reads it before typing the agent's name.
func TestTheAgentsCardSaysWhatArchivingAnAgentDoesNotKeep(t *testing.T) {
	_, body := getProjects(t, agentsModel(ProjectWorkspaceRow{Name: "main", State: "stopped", Agents: []ProjectAgentRow{{Name: "a1", Directory: "/work/a1"}}}), "/projects/api")
	for _, want := range []string{`id="pl-archive-terms"`, "only in a stopped workspace", "files git ignores", "linked worktrees", "hooks", "the reflog", "own configuration", "A stash or a repository inside the agent's refuses the archive", "any change after the export"} {
		if !strings.Contains(body, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
}

// D166 and D169 (tasks #2337, #2338): the project's page says that Chat names a workspace after its task and an agent after a craft, and shows a craft name with its gloss once, beside the name.
func TestTheProjectPageSaysTheNamesAndGivesTheCraftsGlossOnce(t *testing.T) {
	_, body := getProjects(t, agentsModel(ProjectWorkspaceRow{Name: "main", State: "running", Agents: []ProjectAgentRow{
		{Name: "nightingale", Directory: "/work/nightingale", Branch: "cirak/nightingale"}, {Name: "cezeri-2", Directory: "/work/cezeri-2", Branch: "cirak/cezeri-2"},
		{Name: "login-keycloak", Directory: "/work/login-keycloak", Branch: "cirak/login-keycloak"}, {Name: "main", Directory: "/work/main", Branch: "cirak/main"}}}), "/projects/api")
	for _, want := range []string{"Chat names a workspace after its task", "an agent after a scientist by the kind of work", "never a letter or a number",
		`<th scope="row">nightingale <span class="label">(pages and charts)</span></th><td>/work/nightingale</td>`,
		`<th scope="row">cezeri-2 <span class="label">(infrastructure)</span></th>`,
		`<th scope="row">login-keycloak</th><td>/work/login-keycloak</td>`, `<th scope="row">main</th><td>/work/main</td>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Count(body, "(pages and charts)") != 1 {
		t.Errorf("the gloss is not said once: %d", strings.Count(body, "(pages and charts)"))
	}
}
