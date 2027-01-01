package dashboard

import (
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// CONSOLE-S3 (#2413): the agents' faces, the Projects page and the page of one project as rows.

var deskFaces = []string{"amdahl", "cezeri", "curie", "harezmi", "hopper", "katipcelebi", "kindi", "nightingale", "popper", "shannon", "sinan"}

// the other seven crafts of internal/crafts, drawn after the desk's eleven in the way of console-v4/faces (own drawings)
var moreFaces = []string{"arf", "biruni", "euler", "gauss", "lovelace", "noether", "turing"}

func TestS3TheFacesOfTheCraftsAreServedAsImagesAndNamedByCraft(t *testing.T) {
	if got := faceFiles(); strings.Join(got, " ") != "amdahl.svg arf.svg biruni.svg cezeri.svg curie.svg euler.svg gauss.svg harezmi.svg hopper.svg katipcelebi.svg kindi.svg lovelace.svg nightingale.svg noether.svg popper.svg shannon.svg sinan.svg turing.svg" {
		t.Fatalf("faces = %v", got)
	}
	h := NewHandlerOptions(NullSource{}, nil, Options{})
	for _, f := range append(append([]string{}, deskFaces...), moreFaces...) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/faces/"+f+".svg", nil))
		if w.Code != 200 || w.Header().Get("Content-Type") != "image/svg+xml" || !strings.HasPrefix(w.Body.String(), "<svg ") {
			t.Errorf("%s: %d %q", f, w.Code, w.Header().Get("Content-Type"))
		}
		for _, bad := range []string{"<script", "onload", "href=", "<image", "<foreignObject"} {
			if strings.Contains(w.Body.String(), bad) {
				t.Errorf("%s carries %q", f, bad)
			}
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/faces/main.svg", nil))
	if w.Code != 404 {
		t.Errorf("a craft without a face: %d", w.Code)
	}
}

func TestS3TheFilesAreTheDesksOwnBytes(t *testing.T) {
	for _, f := range deskFaces {
		mine, err1 := os.ReadFile("assets/faces/" + f + ".svg")
		desk, err2 := os.ReadFile("../../docs/design/console-v4/faces/" + f + ".svg")
		if err1 != nil || err2 != nil || string(mine) != string(desk) {
			t.Errorf("%s differs from the design's face (%v %v)", f, err1, err2)
		}
	}
}

func TestS3AFaceIsThatOfTheCraftAndAnUnknownNameGetsItsFirstLetter(t *testing.T) {
	for _, c := range []struct{ name, src, letter string }{
		{"sinan", "/faces/sinan.svg", ""}, {"hopper-2", "/faces/hopper.svg", ""}, {"nightingale", "/faces/nightingale.svg", ""},
		{"login-keycloak", "", "L"}, {"main", "", "M"}, {"turing", "/faces/turing.svg", ""}, {"turing-3", "/faces/turing.svg", ""}, {"arf", "/faces/arf.svg", ""}, {"x-1y", "", "X"}, {"sinan-x", "", "S"}, {"", "", "?"},
	} {
		if src, l := agentFace(c.name); src != c.src || l != c.letter {
			t.Errorf("agentFace(%q) = %q %q, want %q %q", c.name, src, l, c.src, c.letter)
		}
	}
}

func s3Model() ProjectPagesModel {
	when := time.Date(2026, 12, 26, 21, 5, 0, 0, time.UTC)
	m := projectModel()
	m.Rows[0].Workspaces = []ProjectWorkspaceRow{
		{Name: "login-keycloak", State: "running", Agents: []ProjectAgentRow{
			{Name: "kindi", Directory: "/work/kindi", Branch: "cirak/kindi", Running: true, LastRun: when},
			{Name: "sinan", Directory: "/work/sinan", Branch: "cirak/sinan"},
		}},
		{Name: "stuck-worker", State: "stopped", Agents: []ProjectAgentRow{{Name: "tester", Directory: "/work/tester", Branch: "cirak/tester"}}},
	}
	return m
}

func TestS3TheProjectPageShowsAFaceANameAndAStatePerAgentAndTheCounts(t *testing.T) {
	_, body := getProjects(t, s3Model(), "/projects/api")
	for _, want := range []string{
		"2 workspaces, 3 agents",
		`<img class="face" src="/faces/kindi.svg" alt="" width="40" height="40">`, `<img class="face" src="/faces/sinan.svg" alt="" width="40" height="40">`,
		`<span class="face face--letter" aria-hidden="true">T</span>`,
		`<a class="arow arow--on" href="/projects/api/login-keycloak/kindi">`, `<span class="sname">Kindi</span><span class="akind" lang="en">Security</span><span class="label">No job yet</span></span><span class="sval">Working</span></a>`,
		`<span class="sname">Sinan</span><span class="akind" lang="en">Architecture</span><span class="label">No job yet</span></span><span class="sval">No run yet</span></a>`,
		`<h2>login-keycloak</h2>`, `<h2>stuck-worker</h2>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(body, "<table") {
		t.Error("the workspaces and the limits are still a table")
	}
	if strings.Contains(body, `src="/faces/turing.svg"`) {
		t.Error("a face for a craft the desk never drew")
	}
}

func TestS3TheCountsAreOfWhatThePageShows(t *testing.T) {
	for _, c := range []struct {
		ws   []projWSView
		want string
	}{
		{nil, "0 workspaces, 0 agents"},
		{[]projWSView{{Agents: []projAgentView{{State: "Idle"}}}}, "1 workspace, 1 agent"},
		{[]projWSView{{Agents: []projAgentView{{State: "Running"}, {State: "Running"}}}, {}}, "2 workspaces, 2 agents"}, // CONSOLE-FIT-7: the line does not say how many run
	} {
		if got := projectCounts(i18n.EN, c.ws); got != c.want {
			t.Errorf("projectCounts = %q, want %q", got, c.want)
		}
	}
}

func TestS3NoProjectListsTheWorkspacesOfNoProject(t *testing.T) {
	m := wsModel()
	m.Rows[0].Project = "api"
	m.Rows[1].Project = ""
	m.Rows = append(m.Rows, WorkspaceRow{ID: "not an id", Name: "bad", Record: "running"}, WorkspaceRow{ID: wsB, Name: "gone", Record: "deleted"})
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{m: projectModel()}, Workspaces: &fakeWorkspaces{model: m}})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/projects", nil))
	body := w.Body.String()
	for _, want := range []string{`<h2 id="h-noproject">No project</h2>`, `<a class="srow" href="/workspaces/` + wsB + `"><span class="sname">notes</span><span class="sval">stopped</span></a>`,
		`<a class="srow" href="/workspaces/` + wsC + `"><span class="sname">broken</span><span class="sval">failed</span></a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, bad := range []string{"acme-api", "not an id", "gone"} {
		if strings.Contains(body[strings.Index(body, "No project"):], bad) {
			t.Errorf("No project lists %q", bad)
		}
	}
	if n := strings.Count(body, `class="srow" href="/workspaces/`); n != 2 {
		t.Errorf("%d rows under No project, want 2", n)
	}
}

func TestS3NoProjectIsAbsentWithoutWorkspacesOrWhenTheyCannotBeRead(t *testing.T) {
	for name, o := range map[string]Options{
		"no workspace pages": {Projects: fakeProjectPages{m: projectModel()}},
		"unreadable":         {Projects: fakeProjectPages{m: projectModel()}, Workspaces: &fakeWorkspaces{err: os.ErrPermission}},
		"all in a project":   {Projects: fakeProjectPages{m: projectModel()}, Workspaces: &fakeWorkspaces{model: WorkspacesModel{Rows: []WorkspaceRow{{ID: wsA, Name: "x", Record: "running", Project: "api"}}}}},
	} {
		w := httptest.NewRecorder()
		NewHandlerOptions(NullSource{}, nil, o).ServeHTTP(w, httptest.NewRequest("GET", "/projects", nil))
		if w.Code != 200 || strings.Contains(w.Body.String(), "No project") {
			t.Errorf("%s: %d, a No project part", name, w.Code)
		}
	}
}

func TestS3TheProjectListIsRowsNotATable(t *testing.T) {
	_, body := getProjects(t, projectModel(), "/projects")
	for _, want := range []string{`<ul class="prj-rows" id="pj-list">`, `<a class="prj-row" href="/projects/api"><span class="prj-text"><span class="prj-name">api</span><span class="prj-state">`} {
		if !strings.Contains(body, want) {
			t.Errorf("the list lacks %q", want)
		}
	}
	if strings.Contains(body, "<table") {
		t.Error("the project list is a table")
	}
}

func TestS3TheLimitsOfOneProjectAreRowsWithTheirWordsNotLooseCells(t *testing.T) {
	_, body := getProjects(t, projectModel(), "/projects/api")
	if !regexp.MustCompile(`<li><div class="srow"><span class="sname">Memory</span><span class="sval">4 GB of 8 GB<span class="label"> · from the template</span></span></div></li>`).MatchString(body) {
		t.Error("the Memory limit is not one row of words")
	}
	if strings.Contains(body, "<table") {
		t.Error("the page of one project holds a table")
	}
}

func TestS3TheFaceAndRowCSSKeepTheHitSizeAndTheCircle(t *testing.T) {
	b, err := os.ReadFile("assets/dashboard.css")
	if err != nil {
		t.Fatal(err)
	}
	css := string(b)
	for _, want := range []string{".arow { display: flex; align-items: center;", "min-height: 70px", ".face { flex: 0 0 auto; width: 44px; height: 44px; border-radius: 50%;", ".drow > summary {", "overflow-wrap: anywhere"} {
		if !strings.Contains(css, want) {
			t.Errorf("the stylesheet lacks %q", want)
		}
	}
}

func TestS3TheWorkspaceRowCarriesItsProjectFromTheRecord(t *testing.T) {
	src, err := os.ReadFile("../../cmd/cirak/workspacepages.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "Project: v.Project,") {
		t.Error("the adapter drops the project of a workspace: every workspace would be under No project")
	}
	v, err := os.ReadFile("../workspace/wslife/view.go")
	if err != nil || !strings.Contains(string(v), "Project: r.Binding.Project") {
		t.Error("the view does not take the project from the record's binding")
	}
}
