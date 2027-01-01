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

// LAYOUT-4 (#3131): the desk has a browser and no Go. TestLayoutFixtureWrite is OFF unless CIRAK_LAYOUT_FIXTURE=<dir> is set: it writes Home, Projects, a project, an agent, History and Settings as finished
// HTML with their assets, filled and empty, in English and Turkish, into that directory, with a small serve.py; its output is committed nowhere.
//
//	CIRAK_LAYOUT_FIXTURE=/tmp/layout-fixture go test -count=1 -run TestLayoutFixtureWrite ./internal/dashboard && python3 /tmp/layout-fixture/serve.py 8098
//
// then open http://127.0.0.1:8098/p/en-filled (en or tr; filled or empty); the links between the pages go on working. Open it beside docs/design/console-v5/phone/*.png at 390 px.
func TestLayoutFixtureWrite(t *testing.T) {
	dir := os.Getenv("CIRAK_LAYOUT_FIXTURE")
	if dir == "" {
		t.Skip("CIRAK_LAYOUT_FIXTURE is not set")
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
	m := hlModel()
	hist := multiDay()
	pages := map[string]string{"home": "/", "projects": "/projects", "project": "/projects/shop", "agent": "/projects/shop/main/kindi", "history": "/history", "settings": "/settings"}
	asset := regexp.MustCompile(`(?:href|src)="(/[^"#?]+\.(?:css|js|svg|woff2|png))"`)
	fetched := map[string]bool{}
	for _, state := range []string{"filled", "empty"} {
		o := Options{Now: func() time.Time { return histNow }, AgentWorkspaces: []AgentWorkspace{{Path: "/work/kindi", Label: "kindi", Project: "shop"}}}
		var src Source = NullSource{}
		if state == "filled" {
			o.Projects, o.History = quietPages{list: m, one: m}, &fakeHistory{read: hist}
			src = &fakeSource{rows: histRows}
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
			for _, f := range []string{"/fonts/schibsted-grotesk-latin.woff2", "/fonts/schibsted-grotesk-latin-ext.woff2"} { // named by the style sheet, not by a page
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
	// LAYOUT-5b (#3160 item 5): the agent as it is in life: a few finished jobs, a model, a machine, the words of its work and a Changes row (a request to merge waits), filled, en and tr
	pm := fit3Model(fit3Ask("pending"))
	pm.Rows[0].Workspaces[0].Agents[0].Work = &AgentWork{Files: 3, Unpublished: 1}
	rich := NewHandlerOptions(fit2Source(wideModel()), nil, Options{Projects: fakeProjectPages{m: pm}, Now: func() time.Time { return v2Now }, Live: agentLiveBoard("claude-sonnet-4-5-20250929"), LiveMachine: "box-1"})
	for _, lang := range []string{"en", "tr"} {
		for name, path := range map[string]string{"agentrich": "/projects/login-keycloak/main/kindi", "agentrichchanges": "/projects/login-keycloak/main/kindi?tab=changes"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set(langHeader, lang)
			req.Header.Set(operatorHeader, "ada")
			w := httptest.NewRecorder()
			rich.ServeHTTP(w, req)
			write("pages/"+name+"-"+lang+"-filled.html", w.Body.Bytes())
			for _, a := range asset.FindAllStringSubmatch(w.Body.String(), -1) {
				if fetched[a[1]] {
					continue
				}
				fetched[a[1]] = true
				r2 := httptest.NewRecorder()
				rich.ServeHTTP(r2, httptest.NewRequest(http.MethodGet, a[1], nil))
				if r2.Code == 200 {
					write(strings.TrimPrefix(a[1], "/"), r2.Body.Bytes())
				}
			}
		}
	}
	write("serve.py", []byte(layoutFixtureServe))
	t.Logf("written to %s", dir)
}

const layoutFixtureServe = `#!/usr/bin/env python3
# Serves the layout fixture: python3 serve.py 8098, then http://127.0.0.1:8098/p/en-filled (en|tr, filled|empty). The links between the pages go on working: a path is answered with the page of the variant last opened.
import http.server, os, sys
root = os.path.dirname(os.path.abspath(__file__))
PAGES = {'/': 'home', '/projects': 'projects', '/projects/shop': 'project', '/projects/shop/main/kindi': 'agent', '/projects/login-keycloak/main/kindi': 'agentrich', '/history': 'history', '/settings': 'settings'}
class H(http.server.SimpleHTTPRequestHandler):
    def __init__(self, *a, **k): super().__init__(*a, directory=root, **k)
    def variant(self):
        for part in (self.headers.get('Cookie') or '').split(';'):
            k, _, v = part.strip().partition('=')
            if k == 'v' and v.replace('-', '').isalnum(): return v
        return 'en-filled'
    def send_page(self, name, v):
        try: data = open(os.path.join(root, 'pages', name + '-' + v + '.html'), 'rb').read()
        except OSError:
            self.send_error(404); return
        self.send_response(200); self.send_header('Content-Type', 'text/html; charset=utf-8'); self.send_header('Content-Length', str(len(data))); self.send_header('Cache-Control', 'no-store')
        self.send_header('Set-Cookie', 'v=' + v + '; Path=/')
        self.end_headers(); self.wfile.write(data)
    def do_GET(self):
        p = self.path.split('?')[0]
        if p.startswith('/p/'):
            v = p[3:]
            if not v.replace('-', '').isalnum(): self.send_error(404); return
            return self.send_page('home', v)
        if p in PAGES:
            name, v = PAGES[p], self.variant()
            if name == 'agentrich':
                if 'tab=changes' in self.path: name = 'agentrichchanges'
                if not os.path.exists(os.path.join(root, 'pages', name + '-' + v + '.html')): name = 'agent'
            return self.send_page(name, v)
        if p.startswith('/api/') or p.startswith('/session'):
            self.send_response(404); self.end_headers(); return
        return super().do_GET()
http.server.ThreadingHTTPServer(('127.0.0.1', int(sys.argv[1]) if len(sys.argv) > 1 else 8098), H).serve_forever()
`
