package dashboard

import (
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
	pages := map[string]string{"home": "/", "projects": "/projects", "project": "/projects/web", "agent": "/projects/web/main/shannon", "history": "/history", "settings": "/settings", "broken": "/projects/web/main/nobody"}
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
			src = &fakeSource{rows: rows}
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
	write("README.txt", []byte("Fixture of #3179 (V6-1, the new look, the head and Home; never merged): python3 serve.py 8099, then http://127.0.0.1:8099/p/en-filled (en|tr, filled|empty). Pages: Home /, /projects, /projects/web, an agent /projects/web/main/shannon, /history, /settings and a broken link /projects/web/main/nobody. Light and dark follow the browser; open it at 390, 820 and 1440 px beside docs/design/console-v6/pictures. The live map needs the Bridge's answer (/api/state/live), which the fixture does not give: the map section stays hidden and the list is the page.\n"))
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
        if p.startswith('/api/') or p.startswith('/session'):
            self.send_response(404); self.end_headers(); return
        return super().do_GET()
http.server.ThreadingHTTPServer(('127.0.0.1', int(sys.argv[1]) if len(sys.argv) > 1 else 8099), H).serve_forever()
`
