package console

import (
	"context"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// The rc.6 hotfix (D68): the console as the maintainer meets it is the REAL dashboard handler behind the REAL gate. These tests
// walk every same-origin link a page renders and fetch it through the gate with the forward-auth headers, so a link that the
// gate (or the dashboard) answers with "not found" fails here, never on the live console.

// walkSource is a small, fixed Source: two repositories, an OpenCode and a Claude session, executions in several states.
type walkSource struct{ now time.Time }

const walkClaudeID = "0a1b2c3d-0000-4000-8000-000000000000"

func (s walkSource) Sessions(context.Context) ([]dashboard.Session, error) {
	t := s.now.Add(-5 * time.Minute)
	return []dashboard.Session{
		{Harness: "opencode", ID: "ses_a1", Title: "alpha idle", Root: "/srv/work/alpha", State: "idle", LastActivity: t},
		{Harness: "opencode", ID: "ses_a2", Title: "alpha running", Root: "/srv/work/alpha", State: "running", CurrentExecution: "exec_run1", LastActivity: t},
		{Harness: "opencode", ID: "ses_b1", Title: "beta waiting", Root: "/srv/work/beta", State: "waiting_for_permission", LastActivity: t},
		{Harness: "claudecode", ID: walkClaudeID, Title: "beta docs", Root: "/srv/work/beta/docs", State: "unknown", LastActivity: t},
	}, nil
}

func (s walkSource) SessionDetail(ctx context.Context, harness, id string) (dashboard.SessionDetail, error) {
	rows, _ := s.Sessions(ctx)
	for _, r := range rows {
		if r.Harness == harness && r.ID == id {
			return dashboard.SessionDetail{Session: r, Executions: nil}, nil
		}
	}
	return dashboard.SessionDetail{}, dashboard.ErrNotFound
}

func (walkSource) SessionTurns(context.Context, string, string) ([]dashboard.Turn, error) {
	return nil, nil
}
func (walkSource) TurnDiff(context.Context, string, string, string) (dashboard.DiffResult, error) {
	return dashboard.DiffResult{}, dashboard.ErrNotFound
}
func (walkSource) WorkingTreeDiff(context.Context, string, string) (dashboard.DiffResult, error) {
	return dashboard.DiffResult{}, nil
}

func (s walkSource) Executions(context.Context) ([]dashboard.Execution, error) {
	t := s.now.Add(-10 * time.Minute)
	end := s.now.Add(-9 * time.Minute)
	return []dashboard.Execution{
		{ID: "exec_run1", State: "running", Started: t, Updated: s.now.Add(-time.Minute), Current: true, SessionID: "opencode:ses_a2"},
		{ID: "exec_wait1", State: "waiting_for_permission", Started: t, Updated: s.now.Add(-time.Minute), Current: true, SessionID: "opencode:ses_b1"},
		{ID: "exec_done1", State: "completed", Started: t, Updated: end, Ended: &end, SessionID: "opencode:ses_a1"},
		{ID: "exec_fail1", State: "failed", Started: t, Updated: end, Ended: &end, SessionID: "claudecode:" + walkClaudeID},
	}, nil
}

func (walkSource) Health(context.Context) (dashboard.Health, error) {
	return dashboard.Health{Version: "test"}, nil
}

func (walkSource) SessionTimeline(context.Context, string, string, dashboard.TimelinePage) (dashboard.Timeline, error) {
	return dashboard.Timeline{}, nil
}

// handlerTransport serves the gate's upstream request from the dashboard handler in process (the dashboard socket's behaviour).
type handlerTransport struct{ h http.Handler }

func (t handlerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	rr := r.Clone(r.Context())
	rr.RequestURI = r.URL.RequestURI()
	rec := httptest.NewRecorder()
	t.h.ServeHTTP(rec, rr)
	return rec.Result(), nil
}

func realGate(t *testing.T) *Gate {
	t.Helper()
	src := walkSource{now: time.Now()}
	dash := dashboard.NewHandlerOptions(src, nil, dashboard.Options{})
	g, err := NewGate(Options{Hosts: []string{testHost}, Secret: []byte(testSecret), Identity: Identity{User: testUser, Email: testEmail},
		Transport: handlerTransport{dash}, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	return g
}

var hrefRe = regexp.MustCompile(`<a\b[^>]*\bhref="([^"]*)"`)

// links returns the same-origin hrefs of an HTML page (fragments dropped, entities decoded), in document order.
func links(body string) []string {
	var out []string
	for _, m := range hrefRe.FindAllStringSubmatch(body, -1) {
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

func get(t *testing.T, g *Gate, target string) (int, string) {
	t.Helper()
	w := serve(g, req("GET", target))
	b, _ := io.ReadAll(w.Result().Body)
	return w.Code, string(b)
}

// walk fetches every page reachable by same-origin links from the start pages, through the gate, and returns the pages by target.
func walk(t *testing.T, g *Gate, start ...string) map[string]string {
	t.Helper()
	pages := map[string]string{}
	queue := append([]string(nil), start...)
	for len(queue) > 0 && len(pages) < 80 {
		target := queue[0]
		queue = queue[1:]
		if _, seen := pages[target]; seen {
			continue
		}
		code, body := get(t, g, target)
		if code != 200 {
			t.Errorf("GET %s through the gate: %d %q", target, code, strings.TrimSpace(body))
			pages[target] = ""
			continue
		}
		pages[target] = body
		for _, l := range links(body) {
			if !strings.HasSuffix(l, ".css") && !strings.HasSuffix(l, ".js") {
				queue = append(queue, l)
			}
		}
	}
	return pages
}

func TestEveryLinkOfTheRenderedPagesIsServedThroughTheGate(t *testing.T) {
	g := realGate(t)
	pages := walk(t, g, "/", "/sessions", "/executions", "/catalog", "/health", "/sessions?archived=1", "/?archived=1")
	var seen []string
	for p := range pages {
		seen = append(seen, p)
	}
	sort.Strings(seen)
	t.Logf("%d pages walked: %v", len(seen), seen)
	for _, must := range []string{"/", "/sessions", "/session/opencode/ses_a1", "/session/claudecode/" + walkClaudeID} {
		if _, ok := pages[must]; !ok {
			t.Errorf("the walk never reached %s", must)
		}
	}
}

// The Overview is navigable (D68): the repository name, each state chip, the hero figure and the state-bar legend are links, and
// every one of them is a plain GET link that the gate serves.
// CONSOLE-FIT-4: the Overview body is on History now (it was Home).
func TestTheOverviewLinksEveryNumberAndName(t *testing.T) {
	g := realGate(t)
	code, body := get(t, g, "/history")
	if code != 200 {
		t.Fatalf("/: %d", code)
	}
	have := map[string]bool{}
	for _, l := range links(body) {
		have[l] = true
	}
	for _, want := range []string{
		"/sessions?state=running",                // the hero figure and the legend item "running"
		"/sessions?state=waiting_for_permission", // the legend item "waiting"
		"/executions",                            // completed and failed are execution outcomes, not session states
	} {
		if !have[want] {
			t.Errorf("the Overview has no link to %s; links: %v", want, links(body))
		}
	}
	repos := 0
	for l := range have {
		if strings.HasPrefix(l, "/sessions?repo=") {
			repos++
			if c, b := get(t, g, l); c != 200 || !strings.Contains(b, "Clear filter") {
				t.Errorf("%s: %d, no filter banner", l, c)
			}
		}
	}
	if repos < 2 {
		t.Errorf("the Overview links %d repository filters (want one per repository, plus one per state chip)", repos)
	}
}

// A repository link shows exactly that repository's sessions, the state link narrows it, and the page says it is filtered.
func TestTheRepositoryAndStateLinksFilterTheSessionsPage(t *testing.T) {
	g := realGate(t)
	alpha := dashboard.RepoKey("/srv/work/alpha")
	beta := dashboard.RepoKey("/srv/work/beta")
	for _, tc := range []struct {
		target        string
		present, gone []string
	}{
		{"/sessions?repo=" + alpha, []string{"alpha idle", "alpha running"}, []string{"beta waiting", "beta docs"}},
		{"/sessions?repo=" + alpha + "&state=running", []string{"alpha running"}, []string{"alpha idle", "beta waiting"}},
		{"/sessions?repo=" + beta + "&state=waiting_for_permission", []string{"beta waiting"}, []string{"alpha idle", "beta docs"}},
		{"/sessions?state=running", []string{"alpha running"}, []string{"alpha idle", "beta waiting"}},
		{"/sessions?state=idle", []string{"alpha idle"}, []string{"alpha running", "beta waiting"}},
	} {
		code, body := get(t, g, tc.target)
		if code != 200 || !strings.Contains(body, "Clear filter") {
			t.Errorf("%s: %d, filter note missing", tc.target, code)
			continue
		}
		for _, w := range tc.present {
			if !strings.Contains(body, w) {
				t.Errorf("%s: %q is missing", tc.target, w)
			}
		}
		for _, w := range tc.gone {
			if strings.Contains(body, w) {
				t.Errorf("%s: %q is shown although it is filtered out", tc.target, w)
			}
		}
		if strings.Contains(body, `data-poll=`) {
			t.Errorf("%s: a filtered page polls the unfiltered list", tc.target)
		}
	}
	// the unfiltered page still polls and has no filter note
	if _, body := get(t, g, "/sessions"); !strings.Contains(body, `data-poll="list"`) || strings.Contains(body, "Clear filter") {
		t.Error("the unfiltered Sessions page lost its poll or shows a filter note")
	}
}
