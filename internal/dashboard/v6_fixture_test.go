package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// V6-1 (#3179): the desk has a browser and no Go. TestV6FixtureWrite is OFF unless CIRAK_V6_FIXTURE=<dir> is set: it writes Home, Projects, a project, an agent, History, Settings and a broken link as
// files with their assets, filled and empty, in English and Turkish, with a small serve.py; the output is committed only to the branch fixture/v6, never to main.
//
//	CIRAK_V6_FIXTURE=/tmp/v6-fixture go test -count=1 -run TestV6FixtureWrite ./internal/dashboard && python3 /tmp/v6-fixture/serve.py 8099
func TestV6FixtureWrite(t *testing.T) {
	dir := os.Getenv("CIRAK_V6_FIXTURE")
	if dir == "" {
		t.Skip("CIRAK_V6_FIXTURE is not set")
	}
	old := personOf
	t.Cleanup(func() { personOf = old })
	personOf = func(op string) string { return op }
	write := func(rel string, b []byte) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := v6Model()
	for _, n := range []string{"kindi", "nightingale"} { // two more who work, so the list, the strip and the map have something to show
		m.Rows[0].Workspaces[0].Agents = append(m.Rows[0].Workspaces[0].Agents, ProjectAgentRow{Name: n, Directory: "/work/" + n, Title: "Mend the " + n + " tests", Running: true, RunStarted: v6Clock.Add(-6 * time.Minute), LastRun: v6Clock})
	}
	m.Rows[0].Workspaces[0].ID = fit2WS
	pages := map[string]string{"home": "/", "projects": "/projects", "project": "/projects/web", "agent": "/projects/web/main/shannon", "history": "/history", "settings": "/settings", "broken": "/projects/web/main/nobody", "oc-works": "/session/opencode/ses_a", "oc-sleeps": "/session/opencode/ses_z"}
	asset := regexp.MustCompile(`(?:href|src)="(/[^"#?]+\.(?:css|js|svg|woff2|png))"`)
	fetched := map[string]bool{}
	rows := []Session{
		{Harness: "opencode", ID: "ses_w", Title: "Tidy the release notes", Root: "/srv/a/five", State: "waiting_for_permission", LastActivity: v6Clock},
		{Harness: "opencode", ID: "ses_a", Title: "Fix the build", Root: "/srv/a/one", State: "running", LastActivity: v6Clock},
		{Harness: "claudecode", ID: "abcd", Title: "Write the docs", Root: "/srv/a/two", State: "active", LastActivity: v6Clock},
	}
	for _, state := range []string{"filled", "empty"} {
		o := Options{Now: func() time.Time { return v6Clock }, AgentWorkspaces: []AgentWorkspace{{Path: "/work/shannon", Label: "shannon", Project: "web"}}}
		var src Source = NullSource{}
		if state == "filled" {
			o.Projects, o.History = quietPages{list: m, one: m}, &fakeHistory{read: multiDay()}
			// the agent's page (V6-2) has its steps: a made-up session of the agent, read from a made-up record
			rows = append(rows, fit2Session("11111111-1111-4111-8111-111111111111", "/srv/state/"+fit2WS+"/work/shannon", v6Clock))
			tm := fit2Model()
			for ri := range tm.Runs {
				tm.Runs[ri].ExecutionID = "ex" + string(rune('a'+ri))
				for i := range tm.Runs[ri].Items {
					tm.Runs[ri].Items[i].Seq = int64(i + 1)
				}
			}
			// ONE-AGENT-2: two OpenCode agents with a page of their own, one that works and one that sleeps
			oc := ocAgentFixture()
			rows = append(rows, Session{Harness: "opencode", ID: "ses_z", Title: "Tidy the logs", Root: "/srv/a/one", State: "idle", LastActivity: v6Clock.Add(-72 * time.Hour)})
			fs := &fakeSource{rows: rows, details: map[string]SessionDetail{}}
			for _, r := range rows {
				fs.details[r.Harness+"/"+r.ID] = SessionDetail{Session: r}
			}
			oc.tl["ses_a"], oc.tl["ses_z"] = oc.tl["ses_w"], oc.tl["ses_s"]
			src = &v6OpenCodeTimeline{trSource: &trSource{fakeSource: fs, model: tm}, tl: oc.tl}
		} else {
			o.Projects, o.History = quietPages{}, &fakeHistory{}
		}
		h := NewHandlerOptions(src, nil, o)
		get := func(path, lang string) (int, []byte) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set(langHeader, lang)
			req.Header.Set(operatorHeader, "ada")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			return w.Code, w.Body.Bytes()
		}
		if state == "filled" { // the answer of /api/state/live with made-up steps: the Bridge of this fixture has none
			_, raw := get(liveRoute, "en")
			write("live-filled.json", v6MadeUpSteps(t, raw))
		} else {
			write("live-empty.json", []byte(`{"agents":[]}`))
		}
		for _, lang := range []string{"en", "tr"} {
			for _, f := range []string{"/fonts/schibsted-grotesk-latin.woff2", "/fonts/schibsted-grotesk-latin-ext.woff2"} {
				if code, data := get(f, "en"); code == 200 {
					write(strings.TrimPrefix(f, "/"), data)
				}
			}
			for name, path := range pages {
				_, b := get(path, lang)
				write("pages/"+name+"-"+lang+"-"+state+".html", b)
				for _, a := range asset.FindAllStringSubmatch(string(b), -1) {
					if fetched[a[1]] {
						continue
					}
					fetched[a[1]] = true
					if code, data := get(a[1], "en"); code == 200 {
						write(strings.TrimPrefix(a[1], "/"), data)
					}
				}
			}
		}
	}
	write("serve.py", []byte(v6FixtureServe))
	write("README.txt", []byte("Fixture of #3179 (V6-1, the new look, the head and Home; never merged): python3 serve.py 8099, then http://127.0.0.1:8099/p/en-filled (en|tr, filled|empty). Pages: Home /, /projects, /projects/web, an agent /projects/web/main/shannon, /history, /settings and a broken link /projects/web/main/nobody. Light and dark follow the browser; open it at 390, 820 and 1440 px beside docs/design/console-v6/pictures. /api/state/live answers with a made-up answer (live-filled.json, steps invented; live-empty.json for the empty variant): the map, the strip of steps in a row and the step in its second line can be seen.\n"))
	t.Logf("written to %s", dir)
}

const v6FixtureServe = `#!/usr/bin/env python3
# Serves the V6 fixture: python3 serve.py 8099, then http://127.0.0.1:8099/p/en-filled (en|tr, filled|empty). A path is answered with the page of the variant last opened.
import http.server, os, sys, re
root = os.path.dirname(os.path.abspath(__file__))
PAGES = {'/': 'home', '/projects': 'projects', '/projects/web': 'project', '/history': 'history', '/settings': 'settings'}
class H(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **k): super().__init__(*a, directory=root, **k)
    def variant(self):
        for part in (self.headers.get('Cookie') or '').split(';'):
            k, _, v = part.strip().partition('=')
            if k == 'v' and v.replace('-', '').isalnum(): return v
        return 'en-filled'
    def send_page(self, name, v, code=200):
        try: data = open(os.path.join(root, 'pages', name + '-' + v + '.html'), 'rb').read()
        except OSError:
            self.send_error(404); return
        self.send_response(code); self.send_header('Content-Type', 'text/html; charset=utf-8'); self.send_header('Content-Length', str(len(data))); self.send_header('Cache-Control', 'no-store')
        self.send_header('Set-Cookie', 'v=' + v + '; Path=/')
        self.end_headers(); self.wfile.write(data)
    def do_GET(self):
        p = self.path.split('?')[0]
        if p.startswith('/p/'):
            v = p[3:]
            if not v.replace('-', '').isalnum(): self.send_error(404); return
            return self.send_page('home', v)
        if p in PAGES:
            return self.send_page(PAGES[p], self.variant())
        if re.fullmatch(r'/projects/web/main/nobody', p):
            return self.send_page('broken', self.variant(), 404)
        if re.fullmatch(r'/projects/[^/]+/[^/]+/[^/]+', p):
            return self.send_page('agent', self.variant())
        if p == '/api/state/live':
            v = self.variant()
            try: data = open(os.path.join(root, 'live-' + v.split('-')[-1] + '.json'), 'rb').read()
            except OSError:
                self.send_error(404); return
            self.send_response(200); self.send_header('Content-Type', 'application/json'); self.send_header('Content-Length', str(len(data))); self.send_header('Cache-Control', 'no-store'); self.end_headers(); self.wfile.write(data); return
        if p.startswith('/api/') or p.startswith('/session'):
            self.send_response(404); self.end_headers(); return
        return super().do_GET()
http.server.ThreadingHTTPServer(('127.0.0.1', int(sys.argv[1]) if len(sys.argv) > 1 else 8099), H).serve_forever()
`

// v6MadeUpSteps gives every agent that works a current step and a few steps before it, so that the map, the strip of steps in the row and the words can be seen without a Bridge.
func v6MadeUpSteps(t *testing.T, raw []byte) []byte {
	t.Helper()
	var out struct {
		Agents []map[string]any `json:"agents"`
		More   int              `json:"more,omitempty"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	kinds := [][]string{{"read", "think", "test", "read", "command", "write", "read"}, {"test", "read", "write", "think", "read"}, {"command", "net", "read"}}
	n := 0
	for _, a := range out.Agents {
		if a["kind"] != "works" {
			continue
		}
		ks := kinds[n%len(kinds)]
		n++
		counts := map[string]int{}
		var list []map[string]any
		for i, k := range ks { // the newest first
			at := v6Clock.Add(-time.Duration(i+1) * 40 * time.Second).Format(time.RFC3339)
			s := map[string]any{"kind": k, "at": at, "thread": "main"}
			if k == "read" || k == "write" {
				s["name"] = []string{"main.go", "schema.sql", "README.md"}[i%3]
			}
			list = append(list, s)
			counts[k]++
		}
		a["steps"], a["counts"] = list, counts
		a["current"] = list[0]
		a["since"] = v6Clock.Add(-6 * time.Minute).Format(time.RFC3339)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// v6OpenCodeTimeline gives the OpenCode agents of the fixture the steps the fixture's Bridge does not have.
type v6OpenCodeTimeline struct {
	*trSource
	tl map[string]Timeline
}

func (s *v6OpenCodeTimeline) SessionTimeline(ctx context.Context, harness, id string, p TimelinePage) (Timeline, error) {
	return s.tl[id], nil
}
