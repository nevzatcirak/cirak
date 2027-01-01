package dashboard

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/steps"
)

// STAND-IN (#3142, D254): the desk opens every page of the console-v5 layout in a browser before it is merged, and the desk has no Go. TestConsoleV5FixtureWrite is OFF unless
// CIRAK_CONSOLE_FIXTURE=<dir> is set: it renders the console on the data of docs/design/console-v5/L-Layout.html (three projects, five agents, runs on three days) and on no data at all,
// in English and Turkish, and writes every page it reaches from Home, Projects, a project, an agent, History and Settings as finished HTML, with the assets and a small serve.py. Its output
// is pushed to the branch fixture/console-v5, which is never merged.
//
//	CIRAK_CONSOLE_FIXTURE=/tmp/console-v5 go test -count=1 -run TestConsoleV5FixtureWrite ./internal/dashboard && python3 /tmp/console-v5/serve.py 8098
//
// then open http://127.0.0.1:8098/ and pick one of the four cases.
func TestConsoleV5FixtureWrite(t *testing.T) {
	dir := os.Getenv("CIRAK_CONSOLE_FIXTURE")
	if dir == "" {
		t.Skip("CIRAK_CONSOLE_FIXTURE is not set")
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
	assets := map[string]bool{}
	var index []string
	for _, lang := range []string{"en", "tr"} {
		for _, full := range []bool{true, false} {
			v := lang + "-" + map[bool]string{true: "full", false: "empty"}[full]
			h := c5Handler(lang, full)
			pages := c5Crawl(t, h, lang, full, assets)
			for _, p := range pages {
				write("pages/"+v+"/"+c5File(p.path), p.body)
			}
			for _, api := range []string{"/api/state/live", "/api/state/overview"} {
				if code, b, _ := c5Get(h, lang, api); code == 200 {
					write("pages/"+v+"/"+c5File(api), b)
				}
			}
			index = append(index, fmt.Sprintf("%s: %d pages", v, len(pages)))
		}
	}
	h := c5Handler("en", true)
	for a := range assets {
		code, b, _ := c5Get(h, "en", a)
		if code != 200 {
			t.Errorf("asset %s: %d", a, code)
			continue
		}
		write(strings.TrimPrefix(a, "/"), b)
	}
	write("serve.py", []byte(c5Serve))
	t.Logf("written to %s: %s; %d assets", dir, strings.Join(index, ", "), len(assets))
}

// c5Now is a fixed clock, so the pages say the same days each time: Friday 1 January 2027, the design's "today".
var c5Now = time.Date(2027, 1, 1, 14, 0, 0, 0, time.UTC)

// c5Agent is one agent of the design: its project, its job in both languages and what it does.
type c5Agent struct {
	name, project, jobEN, jobTR, short, harness string
	state                                       string // run, wait, idle
	last                                        time.Time
}

var c5Agents = []c5Agent{
	{"kindi", "website", "Close the security hole on the sign-in page", "Giriş sayfasındaki güvenlik açığını kapat", "Sign-in", "claudecode", "run", c5Now.Add(-time.Minute)},
	{"popper", "website", "Finish the payment tests", "Ödeme testlerini tamamla", "Payment tests", "claudecode", "wait", c5Now.Add(-2 * time.Minute)},
	{"shannon", "invoices", "An email notice for every invoice", "Her fatura için e-posta bildirimi", "Email", "claudecode", "run", c5Now.Add(-30 * time.Second)},
	{"lovelace", "mobile", "Carry the dark theme to every screen", "Koyu temayı bütün ekranlara yay", "Dark theme", "claudecode", "idle", time.Date(2026, 12, 31, 16, 20, 0, 0, time.UTC)},
	{"harezmi", "invoices", "Sort the list by date", "Listeyi tarihe göre sırala", "Sorting", "opencode", "idle", time.Date(2026, 12, 30, 11, 6, 0, 0, time.UTC)},
}

func c5WS(project string) string { return "ws_" + strings.Repeat(project[:1], 26) }

func c5Session(a c5Agent) string {
	if a.harness == "opencode" {
		return "ses_" + a.name
	}
	return fmt.Sprintf("%08x-5444-4a71-875d-cba9301bd4a9", len(a.name)*7919)
}

// c5History filters the runs of the three days by the window asked, as the store does.
type c5History struct{ all HistoryRead }

func (h c5History) ReadHistory(_ context.Context, from, to time.Time) (HistoryRead, error) {
	r := h.all
	r.Entries = nil
	for _, e := range h.all.Entries {
		if !e.T.Before(from) && e.T.Before(to) {
			r.Entries = append(r.Entries, e)
		}
	}
	return r, nil
}

// c5Handler is the whole console on the design's data (full) or on none (empty).
func c5Handler(lang string, full bool) http.Handler {
	m := ProjectPagesModel{Template: "go-worker", HostMemoryMiB: 12288, FormOn: true, ArchiveOn: true, RemoveOn: true,
		Publish: &PublishPage{OperatorOn: true, SameUser: true, TokenSet: true, TokenExpires: "2027-01-31"}, Work: &WorkPage{Steps: 300, Hours: 3}}
	var rows []Session
	var aws []AgentWorkspace
	var hist []HistoryEntry
	b := steps.NewBoard()
	if full {
		byProject := map[string][]ProjectAgentRow{}
		for _, a := range c5Agents {
			job := a.jobEN
			if lang == "tr" {
				job = a.jobTR
			}
			sess := c5Session(a)
			r := ProjectAgentRow{Name: a.name, Directory: "/work/" + a.name, Branch: "feat/cirak-main-" + a.name, Title: job, ShortJob: a.short, Session: sess, LastRun: a.last, FirstRequest: job}
			state := "idle"
			key := steps.AgentKey(c5WS(a.project), a.name)
			switch a.name {
			case "kindi": // runs its tests now
				r.Running, r.RunStarted, state = true, c5Now.Add(-18*time.Minute), "running"
				b.Begin(key, r.RunStarted)
				b.SetModel(key, "claude-opus-4-1-20250805")
				b.Add(key, "", steps.Read, "login.go", false, c5Now.Add(-16*time.Minute))
				b.Add(key, "", steps.Write, "login.go", false, c5Now.Add(-9*time.Minute))
				b.Add(key, "", steps.Test, "", false, c5Now.Add(-20*time.Second))
			case "popper": // waits for a person's yes
				r.Running, r.Waiting, r.RunStarted, state = true, true, c5Now.Add(-42*time.Minute), "waiting_for_permission"
				b.Begin(key, r.RunStarted)
				b.SetModel(key, "claude-sonnet-4-5-20250929")
				b.Add(key, "", steps.Read, "pay_test.go", false, c5Now.Add(-40*time.Minute))
				b.Add(key, "", steps.Command, "", false, c5Now.Add(-2*time.Minute))
			case "shannon": // writes files now
				r.Running, r.RunStarted, state = true, c5Now.Add(-5*time.Minute), "running"
				b.Begin(key, r.RunStarted)
				b.SetModel(key, "claude-sonnet-4-5-20250929")
				b.Add(key, "", steps.Think, "", false, c5Now.Add(-4*time.Minute))
				b.Add(key, "", steps.Write, "mail.go", false, c5Now.Add(-30*time.Second))
			}
			byProject[a.project] = append(byProject[a.project], r)
			rows = append(rows, Session{Harness: a.harness, ID: sess, Title: job, Root: "/work/" + a.name, State: state, LastActivity: a.last})
			aws = append(aws, AgentWorkspace{Path: "/work/" + a.name, Label: a.name, Project: a.project, Harness: a.harness})
		}
		for _, p := range []string{"website", "invoices", "mobile"} {
			r := projectRow(p)
			r.PublishOn = p != "mobile"
			r.Publish = &ProjectPublish{On: p != "mobile", PublicOK: true}
			state := "running"
			if p == "mobile" {
				state = "stopped"
			}
			r.Workspaces = []ProjectWorkspaceRow{{Name: "main", State: state, ID: c5WS(p), Agents: byProject[p]}}
			m.Rows = append(m.Rows, r)
		}
		// the runs of the three days, as on the design's History: today, yesterday and Wednesday 30 December
		day := func(d, h, min int) time.Time { return time.Date(2026, 12, 31, h, min, 0, 0, time.UTC).AddDate(0, 0, d) }
		run := func(a string, from, to time.Time, end string) {
			for _, x := range c5Agents {
				if x.name == a {
					k := x.harness + ":" + c5Session(x)
					title := x.jobEN
					if lang == "tr" {
						title = x.jobTR
					}
					hist = append(hist, HistoryEntry{T: from, Session: k, Title: title, State: "running"})
					if end != "" {
						hist = append(hist, HistoryEntry{T: to, Session: k, Title: title, State: end})
					}
				}
			}
		}
		run("lovelace", day(-1, 9, 50), day(-1, 12, 0), "completed")
		run("harezmi", day(-1, 11, 0), day(-1, 11, 6), "completed")
		run("shannon", day(0, 10, 0), day(0, 11, 5), "completed")
		run("shannon", day(0, 15, 0), day(0, 15, 12), "failed")
		run("lovelace", day(0, 14, 10), day(0, 16, 20), "completed")
		run("popper", day(1, 12, 18), day(1, 13, 0), "waiting_for_permission")
		run("kindi", day(1, 13, 42), time.Time{}, "")
		sort.Slice(hist, func(i, j int) bool { return hist[i].T.Before(hist[j].T) })
	}
	o := Options{
		Now: func() time.Time { return c5Now }, Projects: fakeProjectPages{m: m}, Live: &stepsSource{board: b}, LiveMachine: "fixture",
		History:  c5History{all: HistoryRead{Since: c5Now.AddDate(0, 0, -20), Entries: hist}},
		Profiles: &fakeProfiles{model: fitProfiles(c5Now)}, Signin: fakeSignin{m: LoginPageModel{Mode: "both", ReadAs: "both", State: "on", SignIn: true, Issuer: "keycloak"}},
		SettingsList:     fakeSettingsList{rows: []SettingsRow{{Key: "liveness.no_progress_s", Value: "120", Source: "default", State: "changeable"}, {Key: "liveness.tool_long_s", Value: "600", Source: "default", State: "changeable"}}},
		SettingsChangeOn: func() bool { return true }, AgentWorkspaces: aws,
	}
	health := Health{Reach: []Reachability{{Harness: "opencode", State: "reachable"}, {Harness: "claudecode", State: "reachable"}}}
	return NewHandlerOptions(&fakeSource{rows: rows, health: health}, nil, o)
}

func c5Get(h http.Handler, lang, path string) (int, []byte, string) {
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Header.Set(operatorHeader, "alice")
	r.Header.Set(langHeader, lang)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.Bytes(), w.Header().Get("Content-Type")
}

type c5Page struct {
	path string
	body []byte
}

var (
	c5Href  = regexp.MustCompile(`(?:href|src)="(/[^"/][^"]*|/)"`)
	c5URL   = regexp.MustCompile(`url\("?(/[^)"']+)"?\)`)
	c5Days  = regexp.MustCompile(`^/history\?day=(2026-12-29|2026-12-30|2026-12-31|2027-01-01)$`)
	c5Asset = regexp.MustCompile(`\.(css|js|svg|woff2|png|txt)$`)
)

// c5Starts are the pages the task names; every page they link to, and every page those link to, is written too, so a sheet or the pane opens on what the real console would answer.
var c5Starts = []string{"/", "/projects", "/projects/website", "/projects/website/main/kindi", "/history", "/settings", "/settings/work"}

func c5Crawl(t *testing.T, h http.Handler, lang string, full bool, assets map[string]bool) []c5Page {
	t.Helper()
	seen := map[string]bool{}
	queue := append([]string(nil), c5Starts...)
	var out []c5Page
	for len(queue) > 0 && len(out) < 300 {
		p := queue[0]
		queue = queue[1:]
		if seen[p] {
			continue
		}
		seen[p] = true
		code, b, ct := c5Get(h, lang, p)
		if code != 200 || !strings.HasPrefix(ct, "text/html") {
			for _, s := range c5Starts {
				if s == p && (full || !strings.HasPrefix(p, "/projects/")) {
					t.Errorf("%s %s: %d %s", lang, p, code, ct)
				}
			}
			continue
		}
		out = append(out, c5Page{p, b})
		for _, m := range c5Href.FindAllStringSubmatch(string(b), -1) {
			u := html.UnescapeString(m[1])
			if i := strings.IndexByte(u, '#'); i >= 0 {
				u = u[:i]
			}
			switch {
			case u == "":
			case c5Asset.MatchString(strings.SplitN(u, "?", 2)[0]) || strings.HasPrefix(u, "/faces/") || strings.HasPrefix(u, "/fonts/"):
				c5AddAsset(h, u, assets)
			case strings.HasPrefix(u, "/api/"), strings.HasPrefix(u, "/w/"), strings.Contains(u, "/download"):
			case strings.HasPrefix(u, "/history?") && !c5Days.MatchString(u): // only the three days that have runs, and the day before them
			case !full && strings.HasPrefix(u, "/projects/"):
			default:
				queue = append(queue, u)
			}
		}
	}
	return out
}

func c5AddAsset(h http.Handler, u string, assets map[string]bool) {
	u = strings.SplitN(u, "?", 2)[0]
	if assets[u] {
		return
	}
	assets[u] = true
	if strings.HasSuffix(u, ".css") {
		_, b, _ := c5Get(h, "en", u)
		for _, m := range c5URL.FindAllStringSubmatch(string(b), -1) {
			c5AddAsset(h, m[1], assets)
		}
	}
}

// c5File is where the page of a path is written; serve.py reads it back the same way.
func c5File(p string) string {
	if p == "/" {
		return "index.html"
	}
	return strings.ReplaceAll(strings.TrimPrefix(p, "/"), "?", "@") + ".html"
}

const c5Serve = `#!/usr/bin/env python3
# Serves the console-v5 fixture (STAND-IN, #3142): python3 serve.py 8098, then http://127.0.0.1:8098/_ to pick a case (en or tr, full or empty).
# Every page is at the address the real console gives it, so links, the sheet and the settings pane work; nothing is saved (a form answers 405).
import http.server, os, sys, urllib.parse
root = os.path.dirname(os.path.abspath(__file__))
cases = sorted(d for d in os.listdir(os.path.join(root, 'pages')))
types = {'.css': 'text/css', '.js': 'text/javascript', '.svg': 'image/svg+xml', '.woff2': 'font/woff2', '.txt': 'text/plain; charset=utf-8', '.png': 'image/png'}
class H(http.server.BaseHTTPRequestHandler):
    def case(self):
        for part in (self.headers.get('Cookie') or '').split(';'):
            k, _, v = part.strip().partition('=')
            if k == 'v' and v in cases: return v
        return None
    def send(self, code, data, ctype, extra=()):
        self.send_response(code); self.send_header('Content-Type', ctype); self.send_header('Content-Length', str(len(data))); self.send_header('Cache-Control', 'no-store')
        for k, v in extra: self.send_header(k, v)
        self.end_headers(); self.wfile.write(data)
    def chooser(self):
        li = ''.join('<li><a href="/_/%s">%s</a></li>' % (c, c) for c in cases)
        self.send(200, ('<!DOCTYPE html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>console-v5 fixture</title><body style="font:16px/1.5 system-ui;margin:2rem"><h1>console-v5 fixture</h1><p>Pick a case; /_ brings you back here.</p><ul>%s</ul></body></html>' % li).encode(), 'text/html; charset=utf-8')
    def do_POST(self): self.send(405, b'The fixture saves nothing.', 'text/plain; charset=utf-8')
    do_PUT = do_DELETE = do_PATCH = do_POST
    def do_GET(self):
        raw = self.path.split('#')[0]
        path = urllib.parse.unquote(raw.split('?')[0])
        if '..' in raw or '\\\\' in raw: return self.send(404, b'', 'text/plain')
        if path in ('/_', '/_/'): return self.chooser()
        if path.startswith('/_/') and path[3:] in cases: return self.send(303, b'', 'text/plain', [('Location', '/'), ('Set-Cookie', 'v=' + path[3:] + '; Path=/; SameSite=Lax')])
        ext = os.path.splitext(path)[1]
        if ext in types:
            f = os.path.join(root, path.lstrip('/'))
            if os.path.isfile(f): return self.send(200, open(f, 'rb').read(), types[ext])
            return self.send(404, b'', 'text/plain')
        c = self.case()
        if c is None: return self.chooser()
        key = raw if '?' in raw else path
        name = 'index.html' if key == '/' else key.lstrip('/').replace('?', '@') + '.html'
        f = os.path.join(root, 'pages', c, urllib.parse.unquote(name))
        if os.path.isfile(f):
            return self.send(200, open(f, 'rb').read(), 'application/json' if key.startswith('/api/') else 'text/html; charset=utf-8')
        if key.startswith('/api/'): return self.send(404, b'{}', 'application/json')
        self.send(404, ('<!DOCTYPE html><meta charset="utf-8"><p>The fixture has no page for %s in %s. <a href="/">Home</a> · <a href="/_">cases</a></p>' % (key.replace('<', '&lt;'), c)).encode(), 'text/html; charset=utf-8')
http.server.ThreadingHTTPServer(('127.0.0.1', int(sys.argv[1]) if len(sys.argv) > 1 else 8098), H).serve_forever()
`
