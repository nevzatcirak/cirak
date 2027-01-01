package dashboard

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/steps"
)

// FIX-3041 (#3050): the desk has a browser and no Go. TestLiveFixtureWrite is OFF unless CIRAK_LIVE_FIXTURE=<dir> is set (as TestFit2Serve is off): it writes Home as finished HTML with its assets, and the JSON
// of /api/state/live for 0, 1, 5 and 20 agents (8 projects), in English and Turkish, into that directory, with a small serve.py. Its output is committed nowhere; it is pushed to a branch that is never merged.
//
//	CIRAK_LIVE_FIXTURE=/tmp/live-fixture go test -count=1 -run TestLiveFixtureWrite ./internal/dashboard && python3 /tmp/live-fixture/serve.py 8099
//
// then open http://127.0.0.1:8099/p/en-5 (en or tr; 0, 1, 5 or 20).
func TestLiveFixtureWrite(t *testing.T) {
	dir := os.Getenv("CIRAK_LIVE_FIXTURE")
	if dir == "" {
		t.Skip("CIRAK_LIVE_FIXTURE is not set")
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
	projects := []string{"nevzatcirak-portfolio", "openwhoami", "shop", "api", "docs-site", "mobile", "billing", "tools"}
	names := []string{"hopper", "kindi", "popper", "nightingale", "lovelace", "turing", "curie", "euler", "gauss", "noether", "shannon", "sinan", "amdahl", "arf", "biruni", "cezeri", "harezmi", "katipcelebi", "my-helper", "tesla"}
	jobs := []string{"Login", "Faster first page", "Fix the stuck worker", "Write the tests", "Billing export", "Dark theme", "Docs for the API", "Cleanup"}
	kinds := []steps.Kind{steps.Think, steps.Read, steps.Write, steps.Command, steps.Test, steps.Net, steps.Git, steps.Helper, steps.Message}
	now := time.Now()
	ws := func(i int) string { return "ws_" + strings.Repeat(string(rune('a'+i%26)), 26) }
	for _, lang := range []string{"en", "tr"} {
		for _, n := range []int{0, 1, 5, 20} {
			b := steps.NewBoard()
			byProject := map[int][]ProjectAgentRow{}
			var rows []Session
			for i := 0; i < n; i++ {
				p := i % len(projects)
				key := steps.AgentKey(ws(p), names[i])
				sess := fmt.Sprintf("%08x-4333-4a71-875d-cba9301bd4a9", i+1)
				a := ProjectAgentRow{Name: names[i], Directory: "/work/" + names[i], Session: sess, ShortJob: jobs[i%len(jobs)], Title: jobs[i%len(jobs)]}
				if i%3 == 0 { // works now: a run with a few steps, the last of every kind in turn
					a.Running = true
					b.Begin(key, now.Add(-3*time.Minute))
					b.SetModel(key, "claude-sonnet-4-5-20250929")
					b.Add(key, "", steps.Read, "main.go", false, now.Add(-2*time.Minute))
					b.Add(key, "", kinds[(i/3)%len(kinds)], "", false, now.Add(-4*time.Second))
				} else {
					a.LastRun = now.Add(-time.Duration(i) * time.Hour)
				}
				state := "idle"
				if i%7 == 2 { // waits for the person
					state = "waiting_for_input"
				}
				rows = append(rows, Session{Harness: "claudecode", ID: sess, Title: a.Title, Root: a.Directory, State: state, LastActivity: now})
				byProject[p] = append(byProject[p], a)
			}
			var pr []ProjectPageRow
			for p, name := range projects {
				if len(byProject[p]) == 0 {
					continue
				}
				pr = append(pr, ProjectPageRow{Name: name, Workspaces: []ProjectWorkspaceRow{{Name: "main", State: "running", ID: ws(p), Agents: byProject[p]}}})
			}
			h := NewHandlerOptions(&fakeSource{rows: rows}, nil, Options{Projects: stepsProjects{byPerson: map[string][]ProjectPageRow{"alice": pr}}, Live: &stepsSource{board: b}, LiveMachine: "fixture", Now: func() time.Time { return now }})
			get := func(path string) []byte {
				r := httptest.NewRequest(http.MethodGet, path, nil)
				r.Header.Set(operatorHeader, "alice")
				r.Header.Set(langHeader, lang)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, r)
				if w.Code != 200 {
					t.Fatalf("GET %s: %d", path, w.Code)
				}
				return w.Body.Bytes()
			}
			write(fmt.Sprintf("pages/%s-%d.html", lang, n), get("/"))
			write(fmt.Sprintf("api/live-%s-%d.json", lang, n), get("/api/state/live"))
			if lang == "en" && n == 20 { // the assets are the same for every page: written once, at their served paths
				for _, p := range []string{"/dashboard.css", "/dashboard-live.css", "/dashboard.js", "/dashboard-live.js", "/theme.js", "/fonts/schibsted-grotesk-latin.woff2", "/fonts/schibsted-grotesk-latin-ext.woff2"} {
					write(strings.TrimPrefix(p, "/"), get(p))
				}
				for _, nm := range names {
					if src, _ := agentFace(nm); src == "" { // an agent with no face of its own shows its letter: nothing to fetch
						continue
					}
					write("faces/"+nm+".svg", get("/faces/"+nm+".svg"))
				}
			}
		}
	}
	liveFixtureAgentPages(t, write, now)
	write("serve.py", []byte(liveFixtureServe))
	t.Logf("written to %s", dir)
}

// liveFixtureAgentCases (R-FIXTURE, #3095): the agent's OWN page (LIVE-3, #3003) for the desk's browser, six cases, each an agent of its own in one workspace: what it does, what the page shows.
var liveFixtureAgentCases = []struct{ Case, Agent string }{
	{"tests", "popper"},    // runs tests now
	{"testfail", "curie"},  // the newest test failed (red ring on the tests station)
	{"writes", "lovelace"}, // writes files now
	{"waits", "kindi"},     // waits for a permission
	{"finished", "hopper"}, // the run ended
	{"neverran", "turing"}, // never ran
}

// liveFixtureAgentPages writes /projects/<project>/<workspace>/<agent> as finished HTML for each case in English and Turkish (pages/agent-<lang>-<case>.html), the live answer of all six agents
// (api/live-agent-<lang>.json) and the assets the agent page needs beyond Home's.
func liveFixtureAgentPages(t *testing.T, write func(string, []byte), now time.Time) {
	t.Helper()
	const project, wsName = "shop", "main"
	wsID := "ws_" + strings.Repeat("s", 26)
	b := steps.NewBoard()
	var agents []ProjectAgentRow
	var rows []Session
	for i, c := range liveFixtureAgentCases {
		key := steps.AgentKey(wsID, c.Agent)
		sess := fmt.Sprintf("%08x-5444-4a71-875d-cba9301bd4a9", i+100)
		a := ProjectAgentRow{Name: c.Agent, Directory: "/work/" + c.Agent, Branch: "agent/" + c.Agent, Session: sess, ShortJob: "Checkout", Title: "Checkout page"}
		state := "idle"
		switch c.Case {
		case "tests":
			a.Running, a.LastRun = true, now
			b.Begin(key, now.Add(-6*time.Minute))
			b.SetModel(key, "claude-sonnet-4-5-20250929")
			b.Add(key, "", steps.Read, "cart.go", false, now.Add(-5*time.Minute))
			b.Add(key, "", steps.Write, "cart.go", false, now.Add(-4*time.Minute))
			b.Add(key, "", steps.Git, "", false, now.Add(-3*time.Minute))
			b.Add(key, "", steps.Test, "", false, now.Add(-5*time.Second))
		case "testfail":
			a.LastRun = now.Add(-20 * time.Minute)
			b.Begin(key, now.Add(-30*time.Minute))
			b.SetModel(key, "claude-opus-4-1-20250805")
			b.Add(key, "", steps.Read, "pay_test.go", false, now.Add(-28*time.Minute))
			b.Add(key, "t1", steps.Test, "", false, now.Add(-26*time.Minute))
			b.Fail(key, "t1")
			b.Add(key, "", steps.Write, "pay.go", false, now.Add(-24*time.Minute))
			b.Finish(key, steps.End{Kind: "finished"}, now.Add(-20*time.Minute))
		case "writes":
			a.Running, a.LastRun = true, now
			b.Begin(key, now.Add(-4*time.Minute))
			b.SetModel(key, "claude-sonnet-4-5-20250929")
			b.Add(key, "", steps.Think, "", false, now.Add(-3*time.Minute))
			b.Add(key, "", steps.Read, "checkout.html", false, now.Add(-2*time.Minute))
			b.Add(key, "", steps.Write, "checkout.css", false, now.Add(-30*time.Second))
			b.Add(key, "", steps.Write, "checkout.html", false, now.Add(-3*time.Second))
		case "waits":
			a.Running, a.LastRun = true, now
			state = "waiting_for_permission"
			b.Begin(key, now.Add(-9*time.Minute))
			b.SetModel(key, "claude-sonnet-4-5-20250929")
			b.Add(key, "", steps.Read, "README.md", false, now.Add(-8*time.Minute))
			b.Add(key, "", steps.Command, "", false, now.Add(-40*time.Second))
		case "finished":
			a.LastRun = now.Add(-2 * time.Hour)
			b.Begin(key, now.Add(-3*time.Hour))
			b.SetModel(key, "claude-sonnet-4-5-20250929")
			b.Add(key, "", steps.Read, "main.go", false, now.Add(-170*time.Minute))
			b.Add(key, "", steps.Write, "main.go", false, now.Add(-150*time.Minute))
			b.Add(key, "", steps.Test, "", false, now.Add(-130*time.Minute))
			b.Add(key, "", steps.Message, "", false, now.Add(-121*time.Minute))
			b.Finish(key, steps.End{Kind: "finished"}, now.Add(-120*time.Minute))
		case "neverran": // no run, no steps: the page says nothing moves
		}
		rows = append(rows, Session{Harness: "claudecode", ID: sess, Title: a.Title, Root: a.Directory, State: state, LastActivity: now})
		agents = append(agents, a)
	}
	pr := []ProjectPageRow{{Name: project, Workspaces: []ProjectWorkspaceRow{{Name: wsName, State: "running", ID: wsID, Agents: agents}}}}
	h := NewHandlerOptions(&fakeSource{rows: rows}, nil, Options{Projects: stepsProjects{byPerson: map[string][]ProjectPageRow{"alice": pr}}, Live: &stepsSource{board: b}, LiveMachine: "fixture", Now: func() time.Time { return now }})
	for _, lang := range []string{"en", "tr"} {
		get := func(path string) []byte {
			r := httptest.NewRequest(http.MethodGet, path, nil)
			r.Header.Set(operatorHeader, "alice")
			r.Header.Set(langHeader, lang)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("GET %s: %d", path, w.Code)
			}
			return w.Body.Bytes()
		}
		for _, c := range liveFixtureAgentCases {
			write(fmt.Sprintf("pages/agent-%s-%s.html", lang, c.Case), get("/projects/"+project+"/"+wsName+"/"+c.Agent))
		}
		write("api/live-agent-"+lang+".json", get("/api/state/live"))
		if lang == "en" {
			for _, p := range []string{"/dashboard-agent-live.js"} {
				write(strings.TrimPrefix(p, "/"), get(p))
			}
		}
	}
}

const liveFixtureServe = `#!/usr/bin/env python3
# Serves the live-map fixture: python3 serve.py 8099, then http://127.0.0.1:8099/p/en-5 (en|tr, 0|1|5|20), and an agent's own page at /a/en/tests (en|tr; tests, testfail, writes, waits, finished, neverran). Static files come from this directory; /api/state/live answers the JSON of the page last opened.
import http.server, os, sys
root = os.path.dirname(os.path.abspath(__file__))
class H(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **k): super().__init__(*a, directory=root, **k)
    def variant(self):
        for part in (self.headers.get('Cookie') or '').split(';'):
            k, _, v = part.strip().partition('=')
            if k == 'v' and v.replace('-', '').isalnum(): return v
        return 'en-5'
    def send_file(self, path, ctype, cookie=None):
        try: data = open(os.path.join(root, path), 'rb').read()
        except OSError:
            self.send_error(404); return
        self.send_response(200); self.send_header('Content-Type', ctype); self.send_header('Content-Length', str(len(data))); self.send_header('Cache-Control', 'no-store')
        if cookie: self.send_header('Set-Cookie', 'v=' + cookie + '; Path=/')
        self.end_headers(); self.wfile.write(data)
    def do_GET(self):
        p = self.path.split('?')[0]
        if p == '/' or p.startswith('/p/'):
            v = p[3:] if p.startswith('/p/') else 'en-5'
            if not v.replace('-', '').isalnum(): self.send_error(404); return
            return self.send_file('pages/' + v + '.html', 'text/html; charset=utf-8', v)
        if p.startswith('/a/'):
            lang, _, case = p[3:].partition('/')
            if lang not in ('en', 'tr') or not case.isalnum(): self.send_error(404); return
            return self.send_file('pages/agent-' + lang + '-' + case + '.html', 'text/html; charset=utf-8', 'agent-' + lang)
        if p == '/api/state/live': return self.send_file('api/live-' + self.variant() + '.json', 'application/json')
        if p.startswith('/api/'):
            self.send_response(404); self.end_headers(); return
        return super().do_GET()
http.server.ThreadingHTTPServer(('127.0.0.1', int(sys.argv[1]) if len(sys.argv) > 1 else 8099), H).serve_forever()
`
