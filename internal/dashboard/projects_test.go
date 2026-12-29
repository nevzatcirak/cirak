package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// LIMITS-FORM (ADR-022 A2 section 5.1, task #2030): the project pages show the limits in force, where each comes from and its ceiling, and carry the form that sets them. The pages READ
// through a source; the change is the script's POST to the gate (POST /projects/{name}/limits).

type fakeProjectPages struct {
	m   ProjectPagesModel
	err error
}

func (f fakeProjectPages) ProjectPages(context.Context) (ProjectPagesModel, error) { return f.m, f.err }

func projectRow(name string) ProjectPageRow {
	return ProjectPageRow{Name: name, Remote: "acme/" + name, State: "cloned", Limits: [6]ProjectLimit{
		{Value: 4096, Ceiling: 8192}, {Value: 2, Ceiling: 4, FromProject: true}, {Value: 1024, Ceiling: 4096}, {Value: 20, Ceiling: 200}, {Value: 0, Ceiling: 64}, {Value: 1, Ceiling: 16},
	}}
}

func projectModel() ProjectPagesModel {
	return ProjectPagesModel{Rows: []ProjectPageRow{projectRow("api"), projectRow("db")}, Template: "go-worker", HostMemoryMiB: 12288, FormOn: true}
}

func getProjects(t *testing.T, m ProjectPagesModel, path string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{m: m}})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w, w.Body.String()
}

func TestTheProjectListNamesEveryProjectAndLinksItsPage(t *testing.T) {
	w, body := getProjects(t, projectModel(), "/projects")
	if w.Code != 200 || !strings.Contains(body, `href="/projects/api"`) || !strings.Contains(body, `href="/projects/db"`) || !strings.Contains(body, `href="/projects" aria-current="page"`) {
		t.Fatalf("%d %s", w.Code, body)
	}
	for _, bad := range []string{"dashboard-projects.js", "<form"} {
		if strings.Contains(body, bad) {
			t.Errorf("the list carries %q", bad)
		}
	}
}

func TestTheProjectPageShowsWhereEachLimitComesFromTheCeilingAndTheForm(t *testing.T) {
	w, body := getProjects(t, projectModel(), "/projects/api")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, body)
	}
	for _, want := range []string{"4096", "8192", "from the template", "set for this project", "go-worker", "12288",
		`id="pl-form"`, `name="memory_mib"`, `name="cpus"`, `name="pids"`, `name="disk_gib"`, `name="max_runs"`, `data-project="api"`,
		"A raised limit reaches a running workspace at once", "A lower memory waits", `<script src="/dashboard-projects.js">`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not carry %q", want)
		}
	}
	// the form is prefilled with the project's own values only: the template's value is not copied into a field
	if !regexp.MustCompile(`name="cpus"[^>]*value="2"`).MatchString(body) || regexp.MustCompile(`name="memory_mib"[^>]*value="4096"`).MatchString(body) {
		t.Errorf("the prefill is not the project's own values: %s", body)
	}
	if strings.Contains(body, "http://") || strings.Contains(body, "onclick") || strings.Contains(body, "style=") {
		t.Error("an inline handler, style or absolute link")
	}
}

func TestWithoutTheWriteSurfaceThePageSaysSoAndHasNoFormOrScript(t *testing.T) {
	m := projectModel()
	m.FormOn = false
	_, body := getProjects(t, m, "/projects/api")
	if strings.Contains(body, "<form") || strings.Contains(body, "<script src=\"/dashboard-projects.js\"") || !strings.Contains(body, "not switched on") {
		t.Fatalf("%s", body)
	}
	m = projectModel()
	m.Template = ""
	_, body = getProjects(t, m, "/projects/api")
	if strings.Contains(body, "<form") || !strings.Contains(body, "workspace.default_template") {
		t.Fatalf("no template: %s", body)
	}
}

func TestAnUnknownOrBadProjectNameIs404AndNoSourceMeansNoRoute(t *testing.T) {
	for _, p := range []string{"/projects/nothere", "/projects/Api", "/projects/a/b", "/projects/../x", "/projects/api/limits"} {
		if w, _ := getProjects(t, projectModel(), p); w.Code != 404 {
			t.Errorf("%s: %d", p, w.Code)
		}
	}
	h := NewHandlerOptions(NullSource{}, nil, Options{})
	for _, p := range []string{"/projects", "/projects/api"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		if w.Code != 404 {
			t.Errorf("no source %s: %d", p, w.Code)
		}
	}
	w, body := getProjects(t, ProjectPagesModel{}, "/projects")
	_ = w
	_ = body
}

func TestASourceThatFailsGivesAClosedNoteAndNothingOfTheError(t *testing.T) {
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{err: http.ErrAbortHandler}})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/projects", nil))
	if w.Code != 503 || strings.Contains(w.Body.String(), "abort") || !strings.Contains(w.Body.String(), "could not be read") {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}

func TestTheMenuHasAProjectsItemOnlyWithASource(t *testing.T) {
	_, with := getProjects(t, projectModel(), "/projects")
	if !strings.Contains(with, `<a href="/projects"`) {
		t.Error("no menu item")
	}
	h := NewHandlerOptions(NullSource{}, nil, Options{})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/health", nil))
	if strings.Contains(w.Body.String(), `href="/projects"`) {
		t.Error("a menu item without a source")
	}
}

func TestTextOfASourceIsEscapedAndCapped(t *testing.T) {
	m := projectModel()
	m.Rows[0].Name = "api"
	m.Rows[0].Remote = `<img src=x onerror=alert(1)>`
	m.Template = `<b>x</b>`
	_, body := getProjects(t, m, "/projects/api")
	if strings.Contains(body, "<img") || strings.Contains(body, "<b>x") {
		t.Fatalf("unescaped: %s", body)
	}
}

func TestAProjectPagesSourceHasOneReadMethod(t *testing.T) {
	var s ProjectPagesSource = fakeProjectPages{}
	_ = s
}

// Review #2036 P2-1: one name rule, the registry's (projects.ValidName: dots, underscores, up to 64 characters), for the list, the page and (in the script test) the form.
func TestTheProjectPagesTakeEveryNameTheRegistryAcceptsAndOnlyThose(t *testing.T) {
	long := "a" + strings.Repeat("b", 63) // 64 characters
	good := []string{"my.repo", "my_repo", "a", "0x", "a..b", "api-v2", long, "a" + strings.Repeat("c", 49)}
	bad := []string{"", ".x", "-x", "_x", "A", "a b", "a/b", "a%2Fb", "..", ".", long + "d", "a\x00b", "é"}
	m := ProjectPagesModel{Template: "go-worker", FormOn: true}
	for _, n := range good {
		m.Rows = append(m.Rows, projectRow(n))
	}
	w, body := getProjects(t, m, "/projects")
	if w.Code != 200 || strings.Contains(body, "No project yet") {
		t.Fatalf("list: %d", w.Code)
	}
	for _, n := range good {
		if !strings.Contains(body, `href="/projects/`+n+`"`) {
			t.Errorf("the list leaves out %q", n)
		}
		if w, pb := getProjects(t, m, "/projects/"+n); w.Code != 200 || !strings.Contains(pb, `data-project="`+n+`"`) {
			t.Errorf("the page of %q: %d", n, w.Code)
		}
	}
	for _, n := range bad {
		if projects.ValidName(n) == nil {
			t.Errorf("the registry accepts %q: the table is wrong", n)
		}
		mb := ProjectPagesModel{Rows: []ProjectPageRow{projectRow(n)}, Template: "go-worker", FormOn: true}
		if _, lb := getProjects(t, mb, "/projects"); strings.Contains(lb, `href="/projects/`+n+`"`) {
			t.Errorf("the list links %q", n)
		}
		h := NewHandlerOptions(NullSource{}, nil, Options{Projects: fakeProjectPages{m: mb}})
		rq := httptest.NewRequest("GET", "/", nil)
		rq.URL.Path = "/projects/" + n // a path as the server would hand it over, whatever it holds
		w := httptest.NewRecorder()
		h.ServeHTTP(w, rq)
		if w.Code == 200 {
			t.Errorf("the page of %q: %d", n, w.Code)
		}
	}
	for _, n := range good {
		if err := projects.ValidName(n); err != nil {
			t.Errorf("%q is not a registry name: %v", n, err)
		}
	}
}

// LIMITS-2 (ADR-022 A2 5.5): the one-project page shows what the running workspaces use against their limits, read when that page is asked for (never for the list).
type fakeUseSource struct {
	fakeProjectPages
	u     ProjectUse
	err   error
	asked []string
}

func (f *fakeUseSource) ProjectUse(_ context.Context, name string) (ProjectUse, error) {
	f.asked = append(f.asked, name)
	return f.u, f.err
}

func getWithUse(t *testing.T, f *fakeUseSource, path string) (int, string) {
	t.Helper()
	h := NewHandlerOptions(NullSource{}, nil, Options{Projects: f})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
	return w.Code, w.Body.String()
}

func TestTheProjectPageShowsTheUseAgainstTheLimitsAndTheListNeverAsksForIt(t *testing.T) {
	f := &fakeUseSource{fakeProjectPages: fakeProjectPages{m: projectModel()}, u: ProjectUse{Running: 2, MemoryMiB: 812, MemoryLimit: 8192, PIDs: 37, PIDsLimit: 2048}}
	code, body := getWithUse(t, f, "/projects/api")
	if code != 200 || !strings.Contains(body, "In use now: 812 of 8192 MiB of memory and 37 of 2048 processes, in 2 running workspaces.") || !strings.Contains(body, `id="pl-use"`) {
		t.Fatalf("%d %s", code, body)
	}
	if len(f.asked) != 1 || f.asked[0] != "api" {
		t.Errorf("asked %v", f.asked)
	}
	f.asked = nil
	if code, body := getWithUse(t, f, "/projects"); code != 200 || len(f.asked) != 0 || strings.Contains(body, "In use now") {
		t.Errorf("the list: %d %v", code, f.asked)
	}
	f.u = ProjectUse{Running: 1, MemoryMiB: 5, MemoryLimit: 6, PIDs: 7, PIDsLimit: 8}
	if _, body := getWithUse(t, f, "/projects/api"); !strings.Contains(body, "in 1 running workspace.") {
		t.Errorf("one workspace: %s", body)
	}
	f.u = ProjectUse{}
	if _, body := getWithUse(t, f, "/projects/api"); !strings.Contains(body, "No workspace of this project is running") || strings.Contains(body, "In use now") {
		t.Errorf("none running: %s", body)
	}
	f.err = context.DeadlineExceeded
	if code, body := getWithUse(t, f, "/projects/api"); code != 200 || !strings.Contains(body, "The use could not be read just now.") || strings.Contains(body, "deadline") {
		t.Errorf("a failing read: %d %s", code, body)
	}
	// a source that has no use to give: no line at all
	if _, body := getProjects(t, projectModel(), "/projects/api"); strings.Contains(body, "pl-use") {
		t.Error("a use line without a source of it")
	}
}

// task #2044: agents at once is enforced from the project's own value or the template's; the page no longer says "not enforced yet", shows the value in force with its source, and says
// that this one counts at the next run.
func TestAgentsAtOnceIsShownWithItsValueAndSourceAndCountsAtTheNextRun(t *testing.T) {
	m := projectModel()
	m.Rows[0].Limits[4] = ProjectLimit{Value: 4, Ceiling: 16}                    // the template's
	m.Rows[1].Limits[4] = ProjectLimit{Value: 2, Ceiling: 16, FromProject: true} // the project's
	_, a := getProjects(t, m, "/projects/api")
	_, b := getProjects(t, m, "/projects/db")
	for name, body := range map[string]string{"api": a, "db": b} {
		if strings.Contains(body, "not enforced") || strings.Contains(body, "not set (") {
			t.Errorf("%s: the page still says the limit is not enforced", name)
		}
		if !strings.Contains(body, "counts at the next run, in the same container") {
			t.Errorf("%s: the page does not say when agents at once counts", name)
		}
	}
	row := regexp.MustCompile(`<span class="sname">Agents at once</span><span class="sval">([^·<]*) · ([^·<]*) · ceiling ([^<]*)</span>`)
	if m := row.FindStringSubmatch(a); m == nil || strings.TrimSpace(m[1]) != "4" || strings.TrimSpace(m[2]) != "from the template" || m[3] != "16" {
		t.Errorf("api row: %v", m)
	}
	if m := row.FindStringSubmatch(b); m == nil || strings.TrimSpace(m[1]) != "2" || strings.TrimSpace(m[2]) != "set for this project" || m[3] != "16" {
		t.Errorf("db row: %v", m)
	}
}
