package dashboard

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// CONSOLE-S3b (#2439): the page of one project finished after the approved screen and the desk's pictures.

func s3bModel() ProjectPagesModel {
	m := projectModel()
	m.Rows[0].Workspaces = []ProjectWorkspaceRow{
		{Name: "login-keycloak", State: "running", ID: wsA, Agents: []ProjectAgentRow{
			{Name: "sinan", Directory: "/work/sinan", Branch: "cirak/sinan", LastRun: time.Date(2026, 12, 26, 1, 0, 0, 0, time.UTC)},
			{Name: "kindi", Directory: "/work/kindi", Branch: "cirak/kindi", Running: true, Title: "Testing sign-in with Keycloak"},
		}},
		{Name: "stuck-worker", State: "stopped", ID: wsB, Agents: []ProjectAgentRow{{Name: "hopper", Directory: "/work/hopper", Branch: "cirak/hopper"}}},
	}
	return m
}

func getProjectsWith(t *testing.T, m ProjectPagesModel, o Options, path string) string {
	t.Helper()
	o.Projects = fakeProjectPages{m: m}
	w := httptest.NewRecorder()
	NewHandlerOptions(NullSource{}, nil, o).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	if w.Code != 200 {
		t.Fatalf("%s: %d", path, w.Code)
	}
	return w.Body.String()
}

func TestS3bAnAgentSaysItsLastJobTitleCleanedAndCappedNeverMore(t *testing.T) {
	long := strings.Repeat("word ", 30) // 150 characters
	for _, c := range []struct{ in, want string }{
		{"", ""}, {"  Fix   the\tlogin \n page ", "Fix the login page"}, {"a\x00b\x1b[31mc", "a b [31mc"},
		{"\xff\xfe", ""}, {long, strings.TrimSpace(strings.Repeat("word ", 16))}, {strings.Repeat("é", 100), strings.Repeat("é", 80)},
	} {
		if got := cleanJobTitle(c.in); got != c.want {
			t.Errorf("cleanJobTitle(%q) = %q, want %q", c.in, got, c.want)
		}
		if n := len([]rune(cleanJobTitle(c.in))); n > 80 {
			t.Errorf("%d characters", n)
		}
	}
	body := getProjectsWith(t, s3bModel(), Options{}, "/projects/api")
	for _, want := range []string{`<span class="sname">Kindi</span><span class="akind" lang="en">Security</span><span class="label">Testing sign-in with Keycloak</span>`, `<span class="sname">Sinan</span><span class="akind" lang="en">Architecture</span>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	m := s3bModel()
	m.Rows[0].Workspaces[0].Agents[1].Title = "<script>alert(1)</script>"
	if b := getProjectsWith(t, m, Options{}, "/projects/api"); strings.Contains(b, "<script>alert") {
		t.Error("a title is not escaped")
	}
}

func TestS3bNamesHaveACapitalAndTheOneThatWorksStandsFirstInGreen(t *testing.T) {
	for in, want := range map[string]string{"kindi": "Kindi", "cezeri-2": "Cezeri-2", "élan": "Élan", "": ""} {
		if got := displayName(in); got != want {
			t.Errorf("displayName(%q) = %q", in, got)
		}
	}
	body := getProjectsWith(t, s3bModel(), Options{}, "/projects/api")
	k, s := strings.Index(body, `>Kindi</span>`), strings.Index(body, `>Sinan</span>`)
	if k < 0 || s < 0 || k > s {
		t.Errorf("the agent that works (Kindi, %d) does not stand before the idle one (Sinan, %d)", k, s)
	}
	if !strings.Contains(body, `<a class="arow arow--on" href="/projects/api/login-keycloak/kindi">`) || !strings.Contains(body, `<span class="sval">No run yet</span>`) || strings.Contains(body, "Running</") {
		t.Error("the working agent is not marked and the idle one is not quiet")
	}
	if strings.Count(body, `arow--on`) != 1 {
		t.Error("more than one agent is marked as working")
	}
}

// CONSOLE-FIT-4: the row of an agent is the whole row (a link), with one quiet line and one word or time at the right; there is no "Details" and no directory, branch or last-run text on it.
func TestS3bTheAgentRowIsOneLinkWithOneQuietLineAndNoDetails(t *testing.T) {
	body := getProjectsWith(t, s3bModel(), Options{}, "/projects/api")
	if !strings.Contains(body, `<a class="arow arow--on" href="/projects/api/login-keycloak/kindi">`) {
		t.Error("the whole row does not open the agent")
	}
	for _, gone := range []string{"<summary>Details</summary>", `class="ameta"`, "· branch ", "last run ", `class="sval sval--on"`} {
		if strings.Contains(body, gone) {
			t.Errorf("the row still carries %q", gone)
		}
	}
}

func TestS3bTheLongOldParagraphsAreGoneAndTheArchiveTermsStandBesideTheButton(t *testing.T) {
	body := getProjectsWith(t, s3bModel(), Options{}, "/projects/api")
	for _, gone := range []string{"Chat names a workspace after its task", "Each agent works in its own copy of the repository", "Workspaces and agents"} {
		if strings.Contains(body, gone) {
			t.Errorf("the page still says %q", gone)
		}
	}
	if strings.Contains(body, `id="pl-archive-terms"`) {
		t.Error("the archive terms are on a page with no archive button")
	}
	m := archModel(true, ProjectWorkspaceRow{Name: "main", State: "stopped", ID: archWS, Agents: []ProjectAgentRow{{Name: "a1", Directory: "/work/a1"}}})
	b := getProjectsWith(t, m, Options{}, "/projects/api")
	if strings.Count(b, `id="pl-archive-terms"`) != 1 || !strings.Contains(b, `<details class="aterms">`) || strings.Contains(b, `<details class="aterms" open`) {
		t.Error("the archive terms are not once, closed, beside the archive buttons")
	}
	if strings.Index(b, `id="pl-archive-terms"`) < strings.Index(b, "data-arch ") {
		t.Error("the terms stand before the button they are about")
	}
}

func TestS3bLimitsAreClosedAndSaidInWords(t *testing.T) {
	for _, c := range []struct {
		i    int
		l    ProjectLimit
		want string
	}{
		{limMemory, ProjectLimit{Value: 4096, Ceiling: 8192}, "4 GB of 8 GB"}, {limMemory, ProjectLimit{Value: 1536, Ceiling: 8192}, "1.5 GB of 8 GB"},
		{limMemory, ProjectLimit{Value: 512}, "0.5 GB"}, {3, ProjectLimit{Value: 20, Ceiling: 200}, "20 GB of 200 GB"}, {limCPUs, ProjectLimit{Value: 2, Ceiling: 4}, "2 of 4"},
		{2, ProjectLimit{Value: 1024, Ceiling: 4096}, "1024 of 4096"}, {limMemory, ProjectLimit{Value: -5, Ceiling: 1 << 40}, "0 GB of 1048576 GB"},
	} {
		if got := limitPair(i18n.EN, c.i, c.l); got != c.want {
			t.Errorf("limitPair(%d, %+v) = %q, want %q", c.i, c.l, got, c.want)
		}
	}
	body := getProjectsWith(t, s3bModel(), Options{}, "/projects/api")
	if !strings.Contains(body, `<details class="drow limits"><summary><span class="sname">Limits</span><span class="sval">`) || strings.Contains(body, `<details class="drow limits" open`) {
		t.Error("the limits are not closed under their name")
	}
	rows := body[strings.Index(body, `id="pl-limits"`):]
	rows = rows[:strings.Index(rows, "</ul>")]
	if strings.Contains(rows, "ceiling") || strings.Contains(rows, " MiB") || !strings.Contains(rows, "4 GB of 8 GB") {
		t.Errorf("the limit rows still speak of ceilings and MiB: %s", rows)
	}
}

func TestS3bStopAndStartAreTheButtonsOfTheWorkspacesPageOnTheProjectPage(t *testing.T) {
	ws := &fakeWorkspaces{model: WorkspacesModel{ActionsOn: true, Rows: []WorkspaceRow{
		{ID: wsA, Name: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true, SessionsKnown: true},
		{ID: wsB, Name: "stuck-worker", Record: "stopped", Daemon: "stopped", DaemonKnown: true},
	}}}
	body := getProjectsWith(t, s3bModel(), Options{Workspaces: ws}, "/projects/api")
	for _, want := range []string{`data-act="stop" data-ws="` + wsA + `"`, `data-act="start" data-ws="` + wsB + `"`, `<script src="/dashboard-wsactions.js"></script>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(body, `data-act="start" data-ws="`+wsA) || strings.Contains(body, `data-act="stop" data-ws="`+wsB) {
		t.Error("a button for the wrong state")
	}
	for name, o := range map[string]Options{
		"no workspace pages": {},
		"unreadable":         {Workspaces: &fakeWorkspaces{err: os.ErrPermission}},
		"socket off":         {Workspaces: &fakeWorkspaces{model: WorkspacesModel{Rows: ws.model.Rows}}},
	} {
		b := getProjectsWith(t, s3bModel(), o, "/projects/api")
		if strings.Contains(b, "data-act=") || strings.Contains(b, "dashboard-wsactions.js") {
			t.Errorf("%s: a button or its script", name)
		}
	}
}

func TestS3bTheEditorLinkIsDrawnOnlyWhereItIsOnAndTheWorkspaceRuns(t *testing.T) {
	ws := &fakeWorkspaces{model: WorkspacesModel{Rows: []WorkspaceRow{
		{ID: wsA, Name: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true, Editor: true},
		{ID: wsB, Name: "stuck-worker", Record: "stopped", Daemon: "stopped", DaemonKnown: true, Editor: true},
	}}}
	link := func(id string) (string, bool) { return "https://code.example/w/" + id + "/?folder=%2Fwork", true }
	body := getProjectsWith(t, s3bModel(), Options{Workspaces: ws, WorkspaceCodeLink: link}, "/projects/api")
	// PROJECT-PAGE (#2722, G-Project): a workspace's head has one button, its Start or Stop; the editor is on the agent's page
	if strings.Contains(body, "Open in VS Code") || strings.Contains(body, "/w/"+wsA) {
		t.Error("the project page draws the editor beside the workspace's button")
	}
	if b := getProjectsWith(t, s3bModel(), Options{Workspaces: ws}, "/projects/api"); strings.Contains(b, "Open in VS Code") {
		t.Error("the link is drawn where the editor is not switched on")
	}
	no := func(string) (string, bool) { return "", false }
	if b := getProjectsWith(t, s3bModel(), Options{Workspaces: ws, WorkspaceCodeLink: no}, "/projects/api"); strings.Contains(b, "Open in VS Code") {
		t.Error("the link is drawn where the gate does not admit it")
	}
}

func TestS3bTheCatalogTabIsGoneItsRepositoriesStandOnProjectsAndTheOldAddressAnswersWithThatPage(t *testing.T) {
	src := &fakeSource{rows: []Session{
		{Harness: "claudecode", ID: "s1", Title: "t", Root: "/srv/clones/api", LifecycleRoot: "/srv/clones/api", State: "idle"},
		{Harness: "claudecode", ID: "s2", Title: "t", Root: "/srv/clones/scratch", LifecycleRoot: "/srv/clones/scratch", State: "idle"},
		{Harness: "claudecode", ID: "s3", Title: "t", Root: "/srv/clones/scratch", LifecycleRoot: "/srv/clones/scratch", State: "idle"},
		{Harness: "claudecode", ID: "s4", Title: "t", Root: "/tmp/x", State: "idle"},
	}}
	for _, path := range []string{"/projects", "/catalog"} {
		w := httptest.NewRecorder()
		NewHandlerOptions(src, nil, Options{Projects: fakeProjectPages{m: projectModel()}}).ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		body := w.Body.String()
		if w.Code != 200 || !strings.Contains(body, `<h2 id="h-notyet">Not a project yet</h2>`) || !strings.Contains(body, `<span class="sname">scratch</span><span class="sval">2 sessions</span>`) {
			t.Errorf("%s: %d, no Not a project yet with scratch", path, w.Code)
		}
		if strings.Contains(body, `<span class="sname">api</span><span class="sval">`) && strings.Contains(body[strings.Index(body, "Not a project yet"):], `sname">api<`) {
			t.Errorf("%s: a registered project is listed as not a project", path)
		}
		if strings.Contains(body, ">Catalog<") {
			t.Errorf("%s: a Catalog tab", path)
		}
	}
	// a Bridge without the project pages keeps the old page at the old address
	w := httptest.NewRecorder()
	NewHandlerOptions(src, nil, Options{}).ServeHTTP(w, httptest.NewRequest("GET", "/catalog", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Catalog and archived") {
		t.Errorf("without project pages /catalog = %d", w.Code)
	}
	// no source, or an unreadable one: no part, no error
	for name, s := range map[string]Source{"none": NullSource{}, "unreadable": &fakeSource{rowsErr: os.ErrPermission}} {
		w := httptest.NewRecorder()
		NewHandlerOptions(s, nil, Options{Projects: fakeProjectPages{m: projectModel()}}).ServeHTTP(w, httptest.NewRequest("GET", "/projects", nil))
		if w.Code != 200 || strings.Contains(w.Body.String(), "Not a project yet") {
			t.Errorf("%s: %d or a part", name, w.Code)
		}
	}
}

func TestS3bTheCircleBehindAFaceIsThePaleGreenOfTheApprovedScreens(t *testing.T) {
	b, err := os.ReadFile("assets/dashboard.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{"background: color-mix(in srgb, var(--primary) 20%, var(--bg))", ".drow { border-bottom:", ".aterms { margin-top:"} {
		if !strings.Contains(css, want) {
			t.Errorf("the stylesheet lacks %q", want)
		}
	}
	if strings.Contains(css, "var(--surface-high); object-fit") || strings.Contains(css, "background: var(--surface-high); object-fit") {
		t.Error("the circle is white on white again in light")
	}
}

// CONSOLE-FIT-7: the list says what a project holds ("2 workspaces, 4 agents"), not its limits (those are the Limits row of its page, in GB).
func TestS3bTheListSaysWhatAProjectHoldsNotItsLimits(t *testing.T) {
	body := getProjectsWith(t, projectModel(), Options{}, "/projects")
	if !strings.Contains(body, `<span class="sval">No workspace yet</span>`) || strings.Contains(body, "MiB") || strings.Contains(body, "4 GB, 2 cores") {
		t.Error("the project list still says the limits")
	}
	if b := fitGet(fitHandler(), "/projects"); !strings.Contains(b, `<span class="sval">2 workspaces, 4 agents</span>`) {
		t.Error("the list does not say what the project holds")
	}
}

// D212: a running workspace whose editor cannot open (the Bridge's relay is off, or its template has no apps.code_server) has no "Open in VS Code", on the project page and on the agent's.
func TestTheEditorButtonIsDrawnOnlyForAWorkspaceWhoseEditorCanOpen(t *testing.T) {
	link := func(id string) (string, bool) { return "https://code.example/w/" + id + "/?folder=%2Fwork", true }
	for _, editor := range []bool{true, false} {
		ws := &fakeWorkspaces{model: WorkspacesModel{Rows: []WorkspaceRow{{ID: wsA, Name: "login-keycloak", Record: "running", Daemon: "running", DaemonKnown: true, Editor: editor}}}}
		b := getProjectsWith(t, s3bModel(), Options{Workspaces: ws, WorkspaceCodeLink: link}, "/projects/api")
		// PROJECT-PAGE (#2722, G-Project; CHAIN-31b): the project page's workspace head has one button, so it never draws the editor, whether the editor can open or not; the agent's page draws it (D212's gate is read there)
		if strings.Contains(b, "Open in VS Code") {
			t.Errorf("editor %v: the project page draws the editor beside the workspace's button", editor)
		}
	}
}
