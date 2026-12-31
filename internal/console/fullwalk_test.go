package console

import (
	"context"
	"html"
	"regexp"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/access"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// FIX-REMOVE-PAGE (#2949): the page that removes a project was 404 behind the gate because the dashboard served it and the gate had no GET for it; the dashboard's tests go past the gate and the
// gate's tests asked only for the POST. This walks the REAL dashboard with the FULL fake model (every switch on) behind the REAL gate, takes every same-site href, form action and script, stylesheet
// and image address of every page, and asks the gate for each: none may be 404.

type fullProjects struct{ m dashboard.ProjectPagesModel }

func (f fullProjects) ProjectPages(context.Context) (dashboard.ProjectPagesModel, error) {
	return f.m, nil
}

type fullWorkspaces struct{ m dashboard.WorkspacesModel }

func (f fullWorkspaces) Workspaces(context.Context) (dashboard.WorkspacesModel, error) {
	return f.m, nil
}

const fullWS = "ws_abcdefghijklmnopqrstuvwxyz"

func fullModel(now time.Time) (dashboard.ProjectPagesModel, dashboard.WorkspacesModel) {
	lim := [6]dashboard.ProjectLimit{{Value: 4096, Ceiling: 8192}, {Value: 2, Ceiling: 4}, {Value: 1024, Ceiling: 4096}, {Value: 20, Ceiling: 200}, {Value: 1, Ceiling: 64}, {Value: 1, Ceiling: 16}}
	agent := dashboard.ProjectAgentRow{Name: "hopper", Directory: "/work/hopper", Branch: "cirak/hopper", LastRun: now.Add(-time.Hour)}
	row := func(name string, ws []dashboard.ProjectWorkspaceRow) dashboard.ProjectPageRow {
		return dashboard.ProjectPageRow{Name: name, Remote: "acme/" + name, State: "cloned", Limits: lim, Workspaces: ws, PublishOn: true,
			Publish: &dashboard.ProjectPublish{On: true, Published: []dashboard.PublishedRow{{Workspace: "main", Agent: "hopper", Commit: "0123456789abcdef", At: now.Add(-time.Hour).Format(time.RFC3339), Branch: "feat/cirak-main-hopper"}}}}
	}
	pm := dashboard.ProjectPagesModel{Template: "go-worker", HostMemoryMiB: 12288, FormOn: true, ArchiveOn: true, RemoveOn: true,
		Publish: &dashboard.PublishPage{OperatorOn: true, SameUser: true, TokenSet: true, TokenExpires: "2027-01-31"},
		ReadKey: &dashboard.ReadKeyPage{Set: true, Expires: "2027-01-31", FormOn: true},
		Rows:    []dashboard.ProjectPageRow{row("api", []dashboard.ProjectWorkspaceRow{{Name: "main", ID: fullWS, State: "running", Agents: []dashboard.ProjectAgentRow{agent}}}), row("db", nil)}}
	wm := dashboard.WorkspacesModel{Now: now, ActionsOn: true, Rows: []dashboard.WorkspaceRow{{ID: fullWS, Name: "main", Template: "go-worker", Project: "api", WorkspaceName: "main", Record: "running", Daemon: "running", DaemonKnown: true, LastUse: now}}}
	return pm, wm
}

var siteAttr = regexp.MustCompile(`<(?:a|link|script|img)\b[^>]*?\b(?:href|src)="([^"]*)"`)

// formAction is a form's action: it is a write, so the gate must know it as a write template (a GET of it is no page).
var formTag = regexp.MustCompile(`<form\b[^>]*>`)
var formAttr = regexp.MustCompile(`\b(method|action)="([^"]*)"`)

// siteAddresses are the same-site addresses a page names: hrefs, form actions, scripts, stylesheets and images, fragments dropped.
func siteAddresses(body string) []string {
	var out []string
	for _, m := range siteAttr.FindAllStringSubmatch(body, -1) {
		h := html.UnescapeString(m[1])
		if !strings.HasPrefix(h, "/") || strings.HasPrefix(h, "//") {
			continue
		}
		if i := strings.IndexByte(h, '#'); i >= 0 {
			h = h[:i]
		}
		if h != "" {
			out = append(out, h)
		}
	}
	return out
}

func fullGate(t *testing.T) (*Gate, *atomic.Int64) {
	t.Helper()
	now := time.Now()
	pm, wm := fullModel(now)
	dash := dashboard.NewHandlerOptions(walkSource{now: now}, nil, dashboard.Options{Projects: fullProjects{pm}, Workspaces: fullWorkspaces{wm}, Now: func() time.Time { return now },
		Profiles: fullProfiles{now}, Archives: fullArchives{now}, Machines: fullMachines{}, SettingsList: fullSettings{}, WorkerAdd: fullWorkerAdd{}, Extensions: fullExtensions{}})
	passed := new(atomic.Int64)
	g, err := NewGate(Options{Hosts: []string{testHost}, Secret: []byte(testSecret), Identity: Identity{User: testUser, Email: testEmail}, Transport: spyTransport{dash, passed}, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	return g, passed
}

// fullSample is a name in the shape a template asks for, that the fixture knows (or at least that the gate must let through).
var fullSample = map[string]string{"name": "api", "workspace": "main", "agent": "hopper", "id": fullWS, "n": "1", "harness": "claudecode", "message": "m1", "item": "e1:1", "part": "input", "path": "x", "account": "github", "secret": "tok"}

// seedsFromTheGatesTables is one address for every GET template of the access table (the gate's own list of what it forwards), with a sample for each name: the walk starts from them as well as from
// the pages' links, so a page nobody links to in the fixture is still asked of the gate.
func seedsFromTheGatesTables() []string {
	var out []string
	for tmpl := range access.RouteRows {
		a := tmpl
		switch {
		case strings.HasPrefix(a, "/archived/{id}"):
			a = strings.Replace(a, "{id}", fullArchiveID, 1)
		case strings.HasPrefix(a, "/machines/{id}"):
			a = strings.Replace(a, "{id}", "m1", 1)
		case strings.Contains(a, "{harness}"): // a session of the walk's source
			a = strings.ReplaceAll(a, "{id}", walkClaudeID)
		case a == codeRouteTemplate:
			continue // the code server's own route (codegate.go): it does not go to the dashboard, and is tested there
		}
		for k, v := range fullSample {
			a = strings.ReplaceAll(a, "{"+k+"}", v)
		}
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}

const maxWalkPages = 400

func TestNoAddressOfAnyPageOfTheFullDashboardIsNotFoundBehindTheGate(t *testing.T) {
	g, passed := fullGate(t)
	pages := map[string]bool{}
	seeds := map[string]bool{}
	queue := []string{"/", "/projects", "/workspaces", "/sessions", "/history", "/health"}
	for _, a := range seedsFromTheGatesTables() {
		seeds[a] = true
		queue = append(queue, a)
	}
	days := 0
	for len(queue) > 0 && len(pages) < maxWalkPages {
		target := queue[0]
		queue = queue[1:]
		if pages[target] {
			continue
		}
		if strings.HasPrefix(target, "/history?") { // the day pages of the history are one page, ninety times
			if days++; days > 2 {
				continue
			}
		}
		pages[target] = true
		before := passed.Load()
		code, body := get(t, g, target)
		if code == 404 {
			if passed.Load() == before {
				t.Errorf("GET %s: the gate answers 404, it does not forward it", target) // no route in the gate
			} else if !seeds[target] {
				t.Errorf("GET %s, a link of a page: 404 (a dead link)", target)
			}
			continue
		}
		if code != 200 || !strings.Contains(body, "<") {
			continue // a script or a stylesheet: it is there; a page that answers otherwise is not this test's
		}
		queue = append(queue, siteAddresses(body)...)
		for _, tag := range formTag.FindAllString(body, -1) {
			f := map[string]string{"method": "get"}
			for _, a := range formAttr.FindAllStringSubmatch(tag, -1) {
				f[a[1]] = html.UnescapeString(a[2])
			}
			a := f["action"]
			if !strings.HasPrefix(a, "/") || strings.HasPrefix(a, "//") {
				continue
			}
			switch {
			case strings.EqualFold(f["method"], "get"):
				queue = append(queue, a) // a filter: a page like any other
			case a == LangPath:
			case a == "/profiles": // pf-create: its script posts to /profiles/<name> (the name is typed in the form); the action is the fallback without the script, which the gate has no template for
			default:
				if _, ok := matchWrite(a); !ok {
					t.Errorf("%s: the form posts to %s, which the gate has no write template for", target, a)
				}
			}
		}
	}
	if len(queue) > 0 && len(pages) >= maxWalkPages {
		t.Errorf("the walk stopped at %d pages with %d addresses still to ask: raise maxWalkPages or skip what repeats", maxWalkPages, len(queue))
	}
	var seen []string
	for p := range pages {
		seen = append(seen, p)
	}
	sort.Strings(seen)
	for _, must := range []string{"/projects/api", "/projects/api/remove", "/workspaces/" + fullWS, "/projects/api/main/hopper", "/profiles/p1", "/archived/" + fullArchiveID, "/machines/m1", "/settings/keys", "/settings/publishing/readkey", "/catalog", "/workers/add"} {
		if !pages[must] {
			t.Errorf("the walk never reached %s (reached %v)", must, seen)
		}
	}
}

// The page that removes a project: GET /projects/<name>/remove, the name in its closed shape and nothing after it; its row is the removal's own, and a person who may not remove a project does not
// reach it.
func TestTheGateLetsThePageThatRemovesAProjectThroughAndOnlyItsClosedShape(t *testing.T) {
	for _, ok := range []string{"api", "login-keycloak", "a"} {
		up, tmpl, _, got := matchProjectPath(ok + "/remove")
		if !got || up != "/projects/"+ok+"/remove" || tmpl != tmplProjectRemove {
			t.Errorf("%q: %q %q %v", ok, up, tmpl, got)
		}
	}
	for _, bad := range []string{"/remove", "API/remove", "a b/remove", "../x/remove", "api/remove/", "api/remove/x/y/z", "api/%2e%2e/remove", "api//remove", "remove"} {
		if up, tmpl, _, got := matchProjectPath(bad); got && tmpl == tmplProjectRemove {
			t.Errorf("%q accepted as %q %q", bad, up, tmpl)
		}
	}
	g, _ := fullGate(t)
	if code, body := get(t, g, "/projects/db/remove"); code != 200 || !strings.Contains(body, "pr-form") {
		t.Errorf("the page: %d %.200s", code, body)
	}
	if code, _ := get(t, g, "/projects/api/remove?x=1"); code == 500 {
		t.Errorf("a query: %d", code)
	}
	if code, _ := get(t, g, "/projects/Bad%20Name/remove"); code != 404 {
		t.Errorf("a bad name: %d", code)
	}
}

// SEVERAL-USERS (D's note in #2971, a comment only): the page is the removal's own row, so where people hold different rows the project page's "Remove this project" link must be shown only to a person for whom
// access.RouteAllowed says yes, as sidemenu.go does for its entries; today the one owner sees it.
// FIX-2979 (D's P3-1 of #2971): the removal of a project is one act, the owner's: its page (a read) and its POST (a write) have the same row, and a person who may only see state reaches neither.
func TestTheRemovePageAndTheRemovalHaveTheRowOfRemovingAProject(t *testing.T) {
	if r, ok := access.RouteRows[tmplProjectRemove]; !ok || r != access.RowActRemoveProject {
		t.Errorf("the page %s: row %v (%v)", tmplProjectRemove, r, ok)
	}
	if r, ok := access.WriteRows[tmplRemove]; !ok || r != access.RowActRemoveProject {
		t.Errorf("the POST %s: row %v (%v)", tmplRemove, r, ok)
	}
	if access.RowActRemoveProject == access.RowSeeState {
		t.Error("removing is not seeing")
	}
}
