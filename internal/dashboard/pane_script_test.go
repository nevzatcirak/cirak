package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// FIX-3091 (#3105, B's P2-1 of #3096): the pane script run in Node against a small fake DOM. On a wide screen a link with data-pane shows its page in #pane; on a phone, when the page cannot be read, or
// when the page is not one of the console's, the link is the link it always was.

const paneHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8'), cfg = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
class N {
  constructor(tag) { this.tag = tag; this.kids = []; this.at = {}; this.ls = {}; this.parentNode = null; this.nodeType = 1; this.id = ''; this.tagName = String(tag).toUpperCase(); this.hidden = true; this.async = true; }
  get firstChild() { return this.kids[0] || null; }
  get nextSibling() { if (!this.parentNode) return null; const k = this.parentNode.kids; return k[k.indexOf(this) + 1] || null; }
  appendChild(c) { c.parentNode = this; this.kids.push(c); return c; }
  removeChild(c) { this.kids = this.kids.filter(k => k !== c); c.parentNode = null; return c; }
  setAttribute(k, v) { this.at[k] = String(v); if (k === 'id') this.id = String(v); if (k === 'src') this.src = String(v); }
  getAttribute(k) { return k in this.at ? this.at[k] : null; }
  removeAttribute(k) { delete this.at[k]; }
  closest() { return this; }
}
const out = { prevented: 0, fetched: [], assigned: [], paneKids: [], paneHidden: true, current: [], scripts: [], matchMediaQuery: '' };
const pane = new N('div'); pane.setAttribute('id', 'pane');
const doc = new N('document');
doc.getElementById = id => id === 'pane' && !cfg.noPane ? pane : null;
doc.importNode = n => { const c = new N(n.tag); c.id = n.id; c.hidden = false; if (n.id) c.setAttribute('id', n.id); return c; };
doc.createElement = t => new N(t);
let click = null;
const links = {};
const mk = href => { const a = new N('a'); a.setAttribute('href', href); a.href = href; return a; };
doc.querySelector = () => cfg.first ? (links[cfg.first] = links[cfg.first] || mk(cfg.first)) : null;
doc.addEventListener = (t, f) => { if (t === 'click') click = f; };
function build(j) { const n = new N(j.tag); n.hidden = false; if (j.id) n.setAttribute('id', j.id); (j.kids || []).forEach(k => n.appendChild(build(k))); return n; }
class DP { parseFromString(t) { const j = JSON.parse(t), r = new N('doc'); r.getElementById = id => id === 'content' && j.main ? build(j.main) : null; r.querySelectorAll = () => (j.scripts || []).map(s => { const x = new N('script'); x.setAttribute('src', s); return x; }); return r; } }
const fetchFn = (u, o) => { out.fetched.push({ u, redirect: o.redirect, cred: o.credentials }); const p = cfg.pages[u]; if (!p) return Promise.reject(new Error('net')); return Promise.resolve({ ok: !p.status, status: p.status, text: () => Promise.resolve(JSON.stringify(p)) }); };
const win = { DOMParser: DP, location: { assign(u) { out.assigned.push(u); } }, cirakDash: cfg.core ? {} : undefined, matchMedia: q => { out.matchMediaQuery = q; return { matches: !!cfg.wide }; } };
if (cfg.noMatchMedia) delete win.matchMedia;
new Function('window', 'document', 'fetch', 'DOMParser', src)(win, doc, fetchFn, DP);
(async () => {
  if (!click) { out.noHandler = true; console.log(JSON.stringify(out)); return; }
  await new Promise(r => setTimeout(r, 5));
  out.current = Object.values(links).filter(l => l.at['aria-current']).map(l => l.href);
  for (const step of cfg.steps) {
    const a = links[step.href] = links[step.href] || mk(step.href);
    click({ target: a, button: 0, defaultPrevented: false, preventDefault() { out.prevented++; } , ...(step.ev || {}) });
    await new Promise(r => setTimeout(r, 5));
    out.current = Object.values(links).filter(l => l.at['aria-current']).map(l => l.href);
  }
  out.paneKids = pane.kids.filter(k => k.tag !== 'script').map(k => k.tag + (k.id ? '#' + k.id : ''));
  out.scripts = pane.kids.filter(k => k.tag === 'script').map(k => k.src);
  out.paneHidden = pane.hidden;
  console.log(JSON.stringify(out));
})();
`

type paneOut struct {
	Prevented int `json:"prevented"`
	Fetched   []struct {
		U        string `json:"u"`
		Redirect string `json:"redirect"`
		Cred     string `json:"cred"`
	} `json:"fetched"`
	Assigned   []string `json:"assigned"`
	PaneKids   []string `json:"paneKids"`
	PaneHidden bool     `json:"paneHidden"`
	Current    []string `json:"current"`
	Scripts    []string `json:"scripts"`
	MediaQuery string   `json:"matchMediaQuery"`
	NoHandler  bool     `json:"noHandler"`
}

func runPane(t *testing.T, cfg map[string]any) paneOut {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	c, _ := json.Marshal(cfg)
	for n, b := range map[string][]byte{"h.js": []byte(paneHarness), "c.json": c} {
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := exec.Command(node, filepath.Join(dir, "h.js"), "assets/dashboard-pane.js", filepath.Join(dir, "c.json")).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, raw)
	}
	var o paneOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &o); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return o
}

func panePage() map[string]any {
	return map[string]any{
		"main": map[string]any{"tag": "main", "id": "content", "kids": []any{
			map[string]any{"tag": "p", "id": "stale"},
			map[string]any{"tag": "h1"},
			map[string]any{"tag": "form", "id": "si-form"},
			map[string]any{"tag": "script"},
		}},
		"scripts": []string{"/theme.js", "/dashboard.js", "/dashboard-signin.js", "/dashboard-pane.js", "//evil.example/x.js", "https://evil.example/y.js"},
	}
}

func paneClick(href string, ev map[string]any) map[string]any {
	return map[string]any{"href": href, "ev": ev}
}

func TestOnAWideScreenALinkMarkedDataPaneShowsItsPageInThePaneAndMarksTheRow(t *testing.T) {
	o := runPane(t, map[string]any{"wide": true, "pages": map[string]any{"/signin": panePage(), "/health": panePage()}, "steps": []any{paneClick("/signin", nil), paneClick("/health", nil)}})
	if o.MediaQuery != "(min-width: 64rem)" {
		t.Errorf("the width rule is %q", o.MediaQuery)
	}
	if o.Prevented != 2 || len(o.Fetched) != 2 || o.Fetched[0].U != "/signin" || o.Fetched[0].Redirect != "error" || o.Fetched[0].Cred != "same-origin" || len(o.Assigned) != 0 {
		t.Fatalf("%+v", o)
	}
	if o.PaneHidden || strings.Join(o.PaneKids, ",") != "h1,form#si-form" {
		t.Errorf("the pane holds the page's own markup without its banner and its script tags: hidden %v, %v", o.PaneHidden, o.PaneKids)
	}
	if len(o.Current) != 1 || o.Current[0] != "/health" {
		t.Errorf("the open row is the only one marked: %v", o.Current)
	}
	got := strings.Join(o.Scripts, " ")
	if !strings.Contains(got, "/dashboard.js") || !strings.Contains(got, "/dashboard-signin.js") || strings.Contains(got, "theme.js") || strings.Contains(got, "evil") {
		t.Errorf("the page's scripts run again, theme and other hosts do not: %v", o.Scripts)
	}
	if strings.Contains(got, "dashboard-pane.js") {
		t.Errorf("the pane script loads itself again: %v", o.Scripts)
	}
}

func TestOnAPhoneOrWithoutAPaneOrWithoutMatchMediaTheLinkIsTheLinkItAlwaysWas(t *testing.T) {
	steps := []any{paneClick("/signin", nil)}
	pages := map[string]any{"/signin": panePage()}
	for name, cfg := range map[string]map[string]any{
		"phone":         {"wide": false, "pages": pages, "steps": steps},
		"no pane":       {"wide": true, "noPane": true, "pages": pages, "steps": steps},
		"no matchMedia": {"wide": true, "noMatchMedia": true, "pages": pages, "steps": steps},
	} {
		o := runPane(t, cfg)
		if o.Prevented != 0 || len(o.Fetched) != 0 || len(o.PaneKids) != 0 || !o.PaneHidden {
			t.Errorf("%s: the page took the click: %+v", name, o)
		}
	}
	o := runPane(t, map[string]any{"wide": true, "pages": pages, "steps": []any{paneClick("/signin", map[string]any{"ctrlKey": true}), paneClick("/signin", map[string]any{"metaKey": true}), paneClick("/signin", map[string]any{"button": 1}), paneClick("/signin", map[string]any{"defaultPrevented": true})}})
	if o.Prevented != 0 || len(o.Fetched) != 0 {
		t.Errorf("a modified click went to the pane: %+v", o)
	}
}

func TestWhenThePageCannotBeReadOrIsNotOneOfTheConsolesTheLinkGoesToItAsItAlwaysDid(t *testing.T) {
	bad := panePage()
	bad["status"] = 503 // the console's own "cannot read" page has #content: a status that is not ok still is the plain link
	for name, pages := range map[string]map[string]any{"a refusal with a page": {"/r": bad}, "no network": {}, "not a page of the console": {"/r": map[string]any{}}} {
		o := runPane(t, map[string]any{"wide": true, "pages": pages, "steps": []any{paneClick("/r", nil)}})
		if len(o.Assigned) != 1 || o.Assigned[0] != "/r" || len(o.PaneKids) != 0 || !o.PaneHidden || len(o.Current) != 0 {
			t.Errorf("%s: %+v", name, o)
		}
	}
}

func TestTheCoreIsNotLoadedTwiceInThePane(t *testing.T) {
	o := runPane(t, map[string]any{"wide": true, "core": true, "pages": map[string]any{"/signin": panePage()}, "steps": []any{paneClick("/signin", nil)}})
	if strings.Contains(strings.Join(o.Scripts, " "), "/dashboard.js") || !strings.Contains(strings.Join(o.Scripts, " "), "/dashboard-signin.js") {
		t.Errorf("%v", o.Scripts)
	}
}

// LAYOUT-5 (#3145, D254): on a wide screen, when nobody has chosen, the first setting is open beside the list; on a phone nothing is fetched; a page that cannot be read leaves the page as it is (no jump away).
func TestOnAWideScreenTheFirstSettingOpensByItselfAndOnAPhoneOrAFailureNothingHappens(t *testing.T) {
	o := runPane(t, map[string]any{"wide": true, "first": "/signin", "pages": map[string]any{"/signin": panePage(), "/health": panePage()}, "steps": []any{}})
	if len(o.Fetched) != 1 || o.Fetched[0].U != "/signin" || o.Prevented != 0 || len(o.Assigned) != 0 || o.PaneHidden || len(o.Current) != 1 || o.Current[0] != "/signin" {
		t.Fatalf("the first setting is not open and marked: %+v", o)
	}
	o = runPane(t, map[string]any{"wide": true, "first": "/signin", "pages": map[string]any{"/signin": panePage(), "/health": panePage()}, "steps": []any{paneClick("/health", nil)}})
	if len(o.Current) != 1 || o.Current[0] != "/health" {
		t.Errorf("the chosen row is the only one marked: %v", o.Current)
	}
	if o = runPane(t, map[string]any{"wide": false, "first": "/signin", "pages": map[string]any{"/signin": panePage()}, "steps": []any{}}); len(o.Fetched) != 0 {
		t.Errorf("a phone fetched %v", o.Fetched)
	}
	if o = runPane(t, map[string]any{"wide": true, "first": "/signin", "pages": map[string]any{}, "steps": []any{}}); len(o.Assigned) != 0 || !o.PaneHidden {
		t.Errorf("a page that cannot be read moved the person: %+v", o)
	}
}
