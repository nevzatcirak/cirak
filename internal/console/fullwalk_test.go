package console

import (
	"context"
	"html"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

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

func fullGate(t *testing.T) *Gate {
	t.Helper()
	now := time.Now()
	pm, wm := fullModel(now)
	dash := dashboard.NewHandlerOptions(walkSource{now: now}, nil, dashboard.Options{Projects: fullProjects{pm}, Workspaces: fullWorkspaces{wm}, Now: func() time.Time { return now }})
	g, err := NewGate(Options{Hosts: []string{testHost}, Secret: []byte(testSecret), Identity: Identity{User: testUser, Email: testEmail}, Transport: handlerTransport{dash}, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestNoAddressOfAnyPageOfTheFullDashboardIsNotFoundBehindTheGate(t *testing.T) {
	g := fullGate(t)
	pages := map[string]bool{}
	queue := []string{"/", "/projects", "/workspaces", "/sessions", "/history", "/health"}
	for len(queue) > 0 && len(pages) < 200 {
		target := queue[0]
		queue = queue[1:]
		if pages[target] {
			continue
		}
		pages[target] = true
		code, body := get(t, g, target)
		if code == 404 {
			t.Errorf("GET %s through the gate: 404", target)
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
			default:
				if _, ok := matchWrite(a); !ok {
					t.Errorf("%s: the form posts to %s, which the gate has no write template for", target, a)
				}
			}
		}
	}
	var seen []string
	for p := range pages {
		seen = append(seen, p)
	}
	sort.Strings(seen)
	for _, must := range []string{"/projects/api", "/projects/api/remove", "/workspaces/" + fullWS, "/projects/api/main/hopper"} {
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
	g := fullGate(t)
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
