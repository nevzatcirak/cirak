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
	for _, want := range []string{"Workspaces", `<h2>main</h2>`, `<h2>b</h2>`, "Nothing is lost; it starts again",
		`<span class="sname">A2</span><span class="akind">Agent</span><span class="label">No job yet</span></span><span class="sval">Working</span>`, // PROJECT-PAGE: an old name's kind, the job or "No job yet"
		`<span class="sname">Main</span><span class="akind">Agent</span><span class="label">No job yet</span></span><span class="sval">No run yet</span>`, "No agent yet."} {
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
	if strings.Contains(body, "branch ") { // CONSOLE-FIT-4: the facts behind "Details" are not on the row any more, so a branch of a source is never on the page
		t.Error("a branch is on the page")
	}
	if !strings.Contains(body, `<span class="sname">Ok</span>`) {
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
	if n := len(regexp.MustCompile(`<h2>w\d+</h2>`).FindAllString(body, -1)); n != 16 {
		t.Errorf("%d workspaces listed, want 16", n)
	}
}

// task #2079, review #2076 P2-2 (a): a source that offers the page of one project is asked for it by that page and by no other; the list is asked for the whole model, which carries no workspace.
type oneSource struct {
	fakeProjectPages
	list, one []string
}

func (o *oneSource) ProjectPages(ctx context.Context) (ProjectPagesModel, error) {
	if ctx.Value(waitsRefreshKey{}) == nil { // the bar's own background read of the requests to merge (FIX-2921) is not a page's
		o.list = append(o.list, "list")
	}
	return o.fakeProjectPages.ProjectPages(ctx)
}

func (o *oneSource) ProjectPagesOf(ctx context.Context, name string) (ProjectPagesModel, error) {
	o.one = append(o.one, name)
	return o.fakeProjectPages.ProjectPages(ctx)
}

func TestTheListOfProjectsNeverAsksForAProjectsWorkspacesAndAPageAsksForItsOwn(t *testing.T) {
	// AGENT-WIDE item 5 (D234): Projects stands in the frame of the agents by project, which reads the rows the way Home does (the batch, else a project at a time, the first few only). Each page
	// asks for its own project once and the others only for the frame's list; a project the page has read is not asked again.
	for path, want := range map[string]string{"/projects": "db", "/projects/api": "api,db", "/projects/db": "db"} {
		src := &oneSource{fakeProjectPages: fakeProjectPages{m: agentsModel(ProjectWorkspaceRow{Name: "main", State: "running", Agents: []ProjectAgentRow{{Name: "main", Directory: "/work/main"}}})}}
		h := NewHandlerOptions(NullSource{}, nil, Options{Projects: src})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
		if len(src.list) != 1 || strings.Join(src.one, ",") != want {
			t.Errorf("%s: the list was asked %d times, the projects %v; want 1 and [%s]", path, len(src.list), src.one, want)
		}
	}
}

// FIX-2270 (P2-1 of #2273): the agents card says what archiving an agent keeps and what it does not, where the person reads it before typing the agent's name.
func TestTheAgentsCardSaysWhatArchivingAnAgentDoesNotKeep(t *testing.T) {
	// ARCHIVE-PAGES (#2722 item 3): the terms stand on the archive's own page (G-Archive), the words checked against what AGENT-ARCHIVE keeps; the facts are the same
	_, body := getProjects(t, archModel(true, ProjectWorkspaceRow{Name: "main", State: "stopped", ID: archWS, Agents: []ProjectAgentRow{{Name: "a1", Directory: "/work/a1"}}}), "/projects/api/main/a1/archive")
	for _, want := range []string{`id="arch-rules"`, "Only in a stopped workspace", "Files that git ignores", "linked worktrees", "hooks", "the reflog", "own settings", "A stash, a repository inside its folder", "a change after the export", "what it said (its transcripts)"} {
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
	for _, want := range []string{
		`<span class="sname">Nightingale</span><span class="akind" lang="en">Pages and charts</span>`,
		`<span class="sname">Cezeri-2</span><span class="akind" lang="en">Infrastructure</span>`,
		`<span class="sname">Login-keycloak</span><span class="akind">Agent</span>`, `<span class="sname">Main</span><span class="akind">Agent</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if n := strings.Count(body, ">Pages and charts<") + strings.Count(body, ">pages and charts<"); n != 1 { // AGENT-PAGE item 4: beside the name, not again under it
		t.Errorf("the gloss is not said once: %d", n)
	}
}
