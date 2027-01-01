package dashboard

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

var anyTag = regexp.MustCompile(`<[^>]*>`)

// visibleText is the page's text for a person: the tags (and so every attribute: an address, a button's data) are gone.
func visibleText(html string) string { return anyTag.ReplaceAllString(html, " ") }

const (
	wlA = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	wlB = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	wlC = "ws_cccccccccccccccccccccccccc"
	wlD = "ws_dddddddddddddddddddddddddd"
	wlE = "ws_eeeeeeeeeeeeeeeeeeeeeeeeee"
)

func wlGet(t *testing.T, ws []WorkspaceRow, pages ProjectPagesModel, projects bool) string {
	t.Helper()
	o := Options{Workspaces: &fakeWorkspaces{model: WorkspacesModel{Rows: ws, ActionsOn: true}}, Label: "box"}
	if projects {
		o.Projects = fakeProjectPages{m: pages}
	}
	rec := httptest.NewRecorder()
	NewHandlerOptions(NullSource{}, nil, o).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/workspaces", nil))
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	return rec.Body.String()
}

func wlPages() ProjectPagesModel {
	return ProjectPagesModel{Rows: []ProjectPageRow{
		{Name: "portfolio", Workspaces: []ProjectWorkspaceRow{{Name: "main", State: "running", ID: wlA, Agents: []ProjectAgentRow{
			{Name: "nightingale", Directory: "/work/nightingale", Title: "Make the first page faster"},
			{Name: "popper", Directory: "/work/popper", Title: "Write the tests of it", Running: true}}}}},
		{Name: "cirak", Workspaces: []ProjectWorkspaceRow{
			{Name: "main", State: "running", ID: wlB, Agents: []ProjectAgentRow{{Name: "kindi", Directory: "/work/kindi", Title: "Try the sign-in with a real Keycloak"}}},
			{Name: "stuck-worker", State: "stopped", ID: wlC, Agents: []ProjectAgentRow{{Name: "hopper", Directory: "/work/hopper", Title: "Find out why the upgrade stops"}}}}},
	}}
}

func wlRows() []WorkspaceRow {
	return []WorkspaceRow{
		{ID: wlA, Name: "portfolio", WorkspaceName: "redesign-home", Project: "portfolio", Record: "running", Daemon: "running", DaemonKnown: true, LastUse: wsNow.Add(-2 * time.Minute)},
		{ID: wlB, Name: "cirak", WorkspaceName: "login-keycloak", Project: "cirak", Record: "running", Daemon: "running", DaemonKnown: true, LastUse: wsNow.Add(-14 * time.Minute)},
		{ID: wlC, Name: "cirak", WorkspaceName: "stuck-worker", Project: "cirak", Record: "stopped", Daemon: "stopped", DaemonKnown: true, LastUse: wsNow.Add(-30 * time.Hour)},
		{ID: wlD, Name: "old-one", Record: "stopped", Daemon: "stopped", DaemonKnown: true, LastUse: wsNow.Add(-90 * time.Hour)},
		{ID: wlE, Name: "old-two", Record: "dormant", Daemon: "stopped", DaemonKnown: true, LastUse: wsNow.Add(-100 * time.Hour)},
	}
}

// D212 (G-Workspaces-Desktop): the list is grouped by project, the one used last first; each agent has its face, name, kind of work and job on its own line; the states are Working, Ready and Asleep.
func TestTheWorkspacesPageIsGroupedByProjectWithEachAgentOnItsOwnLine(t *testing.T) {
	b := wlGet(t, wlRows(), wlPages(), true)
	iP, iC := strings.Index(b, `class="home-h">portfolio `), strings.Index(b, `class="home-h">cirak `)
	if iP < 0 || iC < 0 || iP > iC {
		t.Errorf("the project used last (portfolio, 2 min) is not first: %d %d", iP, iC)
	}
	for _, want := range []string{
		`<span class="label">1 workspace</span>`, `<span class="label">2 workspaces</span>`,
		`<a href="/workspaces/` + wlA + `"><strong>redesign-home</strong></a>`,
		`<span class="hrow-name">Nightingale</span><span class="hrow-quiet">pages and charts</span>`, `<span class="hrow-name">Popper</span><span class="hrow-quiet">tests</span>`,
		`<td>Make the first page faster</td>`, `<td>Write the tests of it</td>`,
		`<img class="face" src="/faces/nightingale.svg"`,
		`<span class="wst-st wst-st--work">Working</span>`, `<span class="wst-st wst-st--ready">Ready</span>`, `<span class="wst-st wst-st--asleep">Asleep</span>`,
		`<th scope="col">Workspace</th><th scope="col">Agents</th><th scope="col">Working on</th><th scope="col">State</th>`,
		`<details class="wsg"><summary>2 old workspaces without a project</summary>`,
		`<td rowspan="2"><a href="/workspaces/` + wlA + `">`, // two agents: the workspace's own cells cover both lines
	} {
		if !strings.Contains(b, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// the job is on the line of ITS agent: Nightingale's before Popper's, each in its own <tr>
	rows := strings.Split(b, "<tr>")
	var nl, pl string
	for _, r := range rows {
		if strings.Contains(r, ">Nightingale<") {
			nl = r
		}
		if strings.Contains(r, ">Popper<") {
			pl = r
		}
	}
	if nl == "" || nl == pl || !strings.Contains(nl, "Make the first page faster") || strings.Contains(nl, "Write the tests") || !strings.Contains(pl, "Write the tests of it") {
		t.Errorf("a job is not on its agent's line:\n%s\n%s", nl, pl)
	}
	if strings.Contains(visibleText(b), "ws_") || strings.Contains(b, "<code>ws_") {
		t.Error("a workspace ID is shown")
	}
	if strings.Contains(b, "chip chip--secondary") || strings.Contains(b, ">Stopped<") || strings.Contains(b, ">Running<") {
		t.Error("a stopped workspace still has the yellow-ish chip words (Stopped, Running)")
	}
	// the workspaces of no project stand after the projects, behind the closed line
	if i, j := strings.Index(b, "2 old workspaces"), strings.LastIndex(b, `class="home-h">cirak `); i < j {
		t.Error("the workspaces of no project are not last")
	}
	if strings.Contains(b, "<details class=\"wsg\" open") {
		t.Error("the line of the old workspaces is open")
	}
}

func TestAWorkspaceWithoutAgentsOrWithoutTheProjectSourceStillHasItsRowAndButtons(t *testing.T) {
	// FIX-2738 (E's P3-3): "No agent has worked here yet." is told only when the source was read and holds none; an unreadable source says so, and no source says nothing.
	for _, c := range []struct {
		name        string
		source      bool
		err         error
		say, notSay string
	}{
		{"read, no agent", true, nil, "No agent has worked here yet.", "could not be read"},
		{"unreadable", true, errors.New("down"), "The agents could not be read just now.", "No agent has worked here yet."},
		{"no source", false, nil, "", "No agent has worked here yet."},
	} {
		o := Options{Workspaces: &fakeWorkspaces{model: WorkspacesModel{Rows: wlRows()[:1], ActionsOn: true}}, Label: "box"}
		if c.source {
			o.Projects = fakeProjectPages{m: ProjectPagesModel{}, err: c.err}
		}
		rec := httptest.NewRecorder()
		NewHandlerOptions(NullSource{}, nil, o).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/workspaces", nil))
		b := rec.Body.String()
		wants := []string{`<strong>redesign-home</strong>`, `data-act="stop"`, `data-ws="` + wlA + `"`}
		if c.say != "" {
			wants = append(wants, `colspan="2">`+c.say+`</td>`)
		}
		for _, want := range wants {
			if !strings.Contains(b, want) {
				t.Errorf("%s: lacks %q", c.name, want)
			}
		}
		if strings.Contains(b, c.notSay) {
			t.Errorf("%s: says %q", c.name, c.notSay)
		}
	}
}

// FIX-2738 (E's P3-4): one running agent anywhere makes the workspace Working, whatever the agents after it do (the mutant "the last agent decides" read Ready here).
func TestAWorkspaceWhoseFirstAgentWorksAndWhoseLastIsIdleStaysWorking(t *testing.T) {
	pages := ProjectPagesModel{Rows: []ProjectPageRow{{Name: "portfolio", Workspaces: []ProjectWorkspaceRow{{Name: "main", State: "running", ID: wlA, Agents: []ProjectAgentRow{
		{Name: "kindi", Directory: "/work/kindi", Title: "Try the sign-in", Running: true},
		{Name: "sinan", Directory: "/work/sinan", Title: "Draw the page"}}}}}}}
	b := wlGet(t, wlRows()[:1], pages, true)
	if !strings.Contains(b, `wst-st--work">Working</span>`) || strings.Contains(b, `wst-st--ready">Ready</span>`) {
		t.Errorf("a workspace with a running agent first and an idle one last is not Working:\n%s", b)
	}
}

func TestAWorkspaceThatFailedIsNotMadeQuiet(t *testing.T) {
	rows := []WorkspaceRow{{ID: wlA, Name: "x", Project: "p", Record: "failed", Daemon: "unknown", Reason: "workspace_image"}}
	b := wlGet(t, rows, ProjectPagesModel{}, false)
	if !strings.Contains(b, `<span class="chip chip--error">Failed</span>`) || strings.Contains(b, "wst-st") {
		t.Errorf("a failure is quiet:\n%s", b)
	}
}

func TestTheWordOfAWorkspaceInTheList(t *testing.T) {
	for _, c := range []struct {
		label   string
		working bool
		want    string
	}{{"Running", true, "Working"}, {"Running", false, "Ready"}, {"Stopped", false, "Asleep"}, {"Dormant", true, "Asleep"}, {"Failed", false, "Failed"}, {"Creating", false, "Creating"}} {
		if w, _ := wsWord(wsState{Label: c.label, Class: "chip x"}, c.working); w != c.want {
			t.Errorf("%s working=%v: %q, want %q", c.label, c.working, w, c.want)
		}
	}
	if _, cl := wsWord(wsState{Label: "Failed", Class: "chip chip--error"}, false); cl != "chip chip--error" {
		t.Errorf("a failure's class is %q", cl)
	}
}

func TestThePageOfOneWorkspaceHasItsProjectItsQuietStateAndItsAgentsWithTheirJobs(t *testing.T) {
	o := Options{Workspaces: &fakeWorkspaces{model: WorkspacesModel{Rows: wlRows()}}, Projects: fakeProjectPages{m: wlPages()}, Label: "box"}
	rec := httptest.NewRecorder()
	NewHandlerOptions(NullSource{}, nil, o).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/workspaces/"+wlA, nil))
	b := rec.Body.String()
	for _, want := range []string{`<a href="/workspaces">All workspaces</a> · portfolio`, `<span class="wst-st wst-st--work">Working</span>`, `<h2>Agents</h2>`,
		`<span class="hrow-name">Nightingale</span><span class="hrow-quiet">Make the first page faster</span>`, `<span class="hrow-name">Popper</span><span class="hrow-quiet">Write the tests of it</span>`} {
		if !strings.Contains(b, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(visibleText(b), "ws_") {
		t.Error("the ID is shown")
	}
	rec = httptest.NewRecorder()
	NewHandlerOptions(NullSource{}, nil, o).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/workspaces/"+wlC, nil))
	if b := rec.Body.String(); !strings.Contains(b, `wst-st--asleep">Asleep</span>`) || !strings.Contains(b, "Find out why the upgrade stops") {
		t.Errorf("a stopped workspace's page:\n%s", b)
	}
}

// A workspace whose agents are all quiet but whose session runs (a run of Chat's own) is Working; the agent's name leads to its own page.
func TestARunningSessionMakesTheWorkspaceWorkingAndAnAgentLinksToItsPage(t *testing.T) {
	rows := wlRows()[:1]
	rows[0].SessionsKnown, rows[0].Sessions, rows[0].SessionsRunning = true, 1, 1
	pages := wlPages()
	pages.Rows[0].Workspaces[0].Agents[1].Running = false // nobody of the agents is running
	b := wlGet(t, rows, pages, true)
	if !strings.Contains(b, `wst-st--work">Working</span>`) {
		t.Error("a running session does not make the workspace Working")
	}
	if !strings.Contains(b, `<a class="wst-ag" href="/projects/portfolio/main/nightingale">`) {
		t.Errorf("the agent's link is not its page:\n%s", b)
	}
	rows[0].SessionsRunning = 0
	if b := wlGet(t, rows, pages, true); !strings.Contains(b, `wst-st--ready">Ready</span>`) {
		t.Error("a workspace with no work is not Ready")
	}
}

// LIVE-EYES-31 item 3 (#3040): "Decide first" sends the person to a workspace: from there is a way back to the removal of the project, and only from there.
func TestAWorkspaceOpenedFromTheRemovalOfItsProjectHasAWayBack(t *testing.T) {
	o := Options{Workspaces: &fakeWorkspaces{model: WorkspacesModel{Rows: wlRows()}}, Projects: fakeProjectPages{m: wlPages()}, Label: "box"}
	get := func(target string) string {
		rec := httptest.NewRecorder()
		NewHandlerOptions(NullSource{}, nil, o).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec.Body.String()
	}
	if b := get("/workspaces/" + wlA + "?from=remove"); !strings.Contains(b, `<a href="/projects/portfolio/remove">Back to removing portfolio</a>`) {
		t.Error("the way back is missing")
	}
	if b := get("/workspaces/" + wlA); strings.Contains(b, "Back to removing") {
		t.Error("a workspace opened any other way shows a way back to a removal")
	}
	if b := get("/workspaces/" + wlA + "?from=%3Cscript%3E"); strings.Contains(b, "Back to removing") || strings.Contains(b, "<script>") {
		t.Error("only from=remove opens the way back")
	}
}
