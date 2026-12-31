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
	write("serve.py", []byte(liveFixtureServe))
	t.Logf("written to %s", dir)
}

const liveFixtureServe = `#!/usr/bin/env python3
# Serves the live-map fixture: python3 serve.py 8099, then http://127.0.0.1:8099/p/en-5 (en|tr, 0|1|5|20). Static files come from this directory; /api/state/live answers the JSON of the page last opened.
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
        if p == '/api/state/live': return self.send_file('api/live-' + self.variant() + '.json', 'application/json')
        if p.startswith('/api/'):
            self.send_response(404); self.end_headers(); return
        return super().do_GET()
http.server.ThreadingHTTPServer(('127.0.0.1', int(sys.argv[1]) if len(sys.argv) > 1 else 8099), H).serve_forever()
`
