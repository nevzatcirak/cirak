package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// LAYOUT-1 (#3088, D248): the sheet script, run in Node against a small fake DOM: a link marked data-sheet opens the page it points to in a <dialog>; anything else is the link it always was.

const sheetHarness = `
const fs = require('fs');
const src = fs.readFileSync(process.argv[2], 'utf8'), cfg = JSON.parse(fs.readFileSync(process.argv[3], 'utf8'));
class N {
  constructor(tag) { this.tag = tag; this.kids = []; this.at = {}; this.ls = {}; this.className = ''; this.tc = ''; this.parentNode = null; this.nodeType = 1; this.id = ''; this.tagName = String(tag).toUpperCase(); }
  get firstChild() { return this.kids[0] || null; }
  get nextSibling() { if (!this.parentNode) return null; const k = this.parentNode.kids; return k[k.indexOf(this) + 1] || null; }
  get textContent() { return this.tc + this.kids.map(k => k.textContent).join(''); }
  set textContent(v) { this.kids = []; this.tc = String(v); }
  appendChild(c) { c.parentNode = this; this.kids.push(c); return c; }
  removeChild(c) { this.kids = this.kids.filter(k => k !== c); c.parentNode = null; return c; }
  setAttribute(k, v) { this.at[k] = String(v); if (k === 'id') this.id = String(v); }
  getAttribute(k) { return k in this.at ? this.at[k] : null; }
  addEventListener(t, f) { (this.ls[t] = this.ls[t] || []).push(f); }
  fire(t, e) { (this.ls[t] || []).forEach(f => f(e)); }
  walk(f) { f(this); this.kids.forEach(k => k.walk(f)); }
  querySelector(sel) { let r = null; this.walk(n => { if (!r && n !== this && n.tag === sel) r = n; }); return r; }
  querySelectorAll(sel) { const r = []; this.walk(n => { if (n !== this && n.tag === 'script' && n.at.src) r.push(n); }); return r; }
  closest() { return this.at['data-sheet'] !== undefined ? this : null; }
  focus() { out.focused = this.label || this.tag; }
}
class Dlg extends N {
  constructor() { super('dialog'); this.open = false; }
  showModal() { this.open = true; out.opened++; }
  close() { this.open = false; this.fire('close', {}); }
}
const out = { opened: 0, fetched: [], prevented: 0, assigned: [], reloaded: 0, focused: '', headTitle: null, links: [], scripts: [] };
const body = new N('body'), head = new N('head');
const doc = new N('document');
doc.body = body; doc.head = head;
doc.createElement = t => t === 'dialog' ? new Dlg() : new N(t);
doc.importNode = n => n;
let clickHandler = null;
doc.addEventListener = (t, f) => { if (t === 'click') clickHandler = f; };
const pages = cfg.pages;
function build(j) { const n = new N(j.tag); n.tc = j.text || ''; if (j.id) n.setAttribute('id', j.id); (j.at ? Object.entries(j.at) : []).forEach(([k, v]) => n.setAttribute(k, v)); (j.kids || []).forEach(k => n.appendChild(build(k))); return n; }
class DP { parseFromString(t) { const j = JSON.parse(t), main = build(j.main), r = new N('doc'); r.getElementById = id => id === main.id && id === 'content' ? main : null; r.querySelectorAll = () => (j.scripts || []).map(s => { const x = new N('script'); x.setAttribute('src', s); return x; }); return r; } }
const fetchFn = (u, o) => { out.fetched.push({ u, cred: o.credentials, redirect: o.redirect }); const p = pages[u]; if (!p) return Promise.reject(new Error('net')); if (p.status) return Promise.resolve({ ok: false, status: p.status, text: () => Promise.resolve(JSON.stringify(p)) }); return Promise.resolve({ ok: true, text: () => Promise.resolve(JSON.stringify(p)) }); };
const win = { DOMParser: cfg.noDialog ? undefined : DP, location: { reload() { out.reloaded++; }, assign(u) { out.assigned.push(u); } }, fetch: (u, o) => { out.wrote = (out.wrote || []).concat([(o && o.method) || 'GET']); return Promise.resolve({}); }, cirakDash: cfg.core ? {} : undefined };
if (cfg.noDialog) { doc.createElement = t => new N(t); }
const mkLink = (href, label) => { const a = new N('a'); a.setAttribute('href', href); a.href = href; a.setAttribute('data-sheet', 'Close'); if (cfg.back) a.setAttribute('data-back', cfg.back); a.label = label; a.tc = label; return a; };
new Function('window', 'document', 'fetch', 'DOMParser', src)(win, doc, fetchFn, win.DOMParser);
function click(a, o) { const e = Object.assign({ target: a, button: 0, defaultPrevented: false, preventDefault() { out.prevented++; } }, o || {}); clickHandler && clickHandler(e); return e; }
(async () => {
  const tick = () => new Promise(r => setTimeout(r, 5));
  const a = mkLink(cfg.href, 'Remove this project');
  if (!clickHandler) { out.noHandler = true; console.log(JSON.stringify(out)); return; }
  for (const step of cfg.steps) {
    if (step.click) { click(a, step.click === true ? {} : step.click); await tick(); }
    const d = body.kids.find(k => k.tag === 'dialog');
    if (step.snap && d) { out.snap = { open: d.open, title: d.kids[0].kids[0].kids[0].textContent, closeLabel: d.kids[0].kids[0].kids[1].at['aria-label'], bodyTags: d.kids[0].kids[1].kids.map(k => k.tag + (k.id ? '#' + k.id : '')), scripts: d.kids[0].kids[1].kids.filter(k => k.tag === 'script').map(k => k.src), css: head.kids.map(k => k.href) }; }
    if (step.write) win.fetch('/x', { method: step.write });
    if (step.read) { win.fetch('/x'); win.fetch('/x', { method: 'GET' }); win.fetch('/x', { method: 'get' }); }
    if (step.clickBackdrop && d) d.fire('click', { target: d });
    if (step.clickInside && d) d.fire('click', { target: d.kids[0] });
    if (step.esc && d) { d.close(); }
    if (step.closeButton && d) d.kids[0].kids[0].kids[1].fire('click', {});
  }
  console.log(JSON.stringify(out));
})();
`

type sheetOut struct {
	Opened    int  `json:"opened"`
	Prevented int  `json:"prevented"`
	Reloaded  int  `json:"reloaded"`
	NoHandler bool `json:"noHandler"`
	Focused   string
	Fetched   []struct {
		U        string `json:"u"`
		Cred     string `json:"cred"`
		Redirect string `json:"redirect"`
	} `json:"fetched"`
	Assigned []string `json:"assigned"`
	Snap     *struct {
		Open       bool     `json:"open"`
		Title      string   `json:"title"`
		CloseLabel string   `json:"closeLabel"`
		BodyTags   []string `json:"bodyTags"`
		Scripts    []string `json:"scripts"`
		CSS        []string `json:"css"`
	} `json:"snap"`
}

func runSheet(t *testing.T, cfg map[string]any) sheetOut {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	c, _ := json.Marshal(cfg)
	for n, b := range map[string][]byte{"h.js": []byte(sheetHarness), "c.json": c} {
		if err := os.WriteFile(filepath.Join(dir, n), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := exec.Command(node, filepath.Join(dir, "h.js"), "assets/dashboard-sheet.js", filepath.Join(dir, "c.json")).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, raw)
	}
	var o sheetOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &o); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
	return o
}

func sheetPage() map[string]any {
	return map[string]any{
		"main": map[string]any{"tag": "main", "id": "content", "kids": []any{
			map[string]any{"tag": "p", "id": "stale"},
			map[string]any{"tag": "h1", "text": "Remove cirak"},
			map[string]any{"tag": "form", "id": "pr-form"},
			map[string]any{"tag": "script", "at": map[string]any{"src": "/x.js"}},
		}},
		"scripts": []string{"/theme.js", "/dashboard.js", "/dashboard-remove.js", "/dashboard-sheet.js", "//evil.example/x.js"},
	}
}

func TestALinkMarkedDataSheetOpensItsPageInTheSheetWithItsFormAndItsScript(t *testing.T) {
	const href = "/projects/cirak/remove"
	o := runSheet(t, map[string]any{"href": href, "pages": map[string]any{href: sheetPage()}, "steps": []any{map[string]any{"click": true, "snap": true}}})
	if o.Prevented != 1 || o.Opened != 1 || len(o.Fetched) != 1 || o.Fetched[0].U != href || o.Fetched[0].Cred != "same-origin" || o.Fetched[0].Redirect != "error" {
		t.Fatalf("prevented %d, opened %d, fetched %+v", o.Prevented, o.Opened, o.Fetched)
	}
	s := o.Snap
	if s == nil || !s.Open || s.Title != "Remove cirak" || s.CloseLabel != "Close" {
		t.Fatalf("snap %+v", s)
	}
	if strings.Join(s.BodyTags, ",") != "form#pr-form,script,script" && strings.Join(s.BodyTags, ",") != "form#pr-form,script" {
		t.Errorf("the page's own markup comes without its title, its stale banner and its script tags: %v", s.BodyTags)
	}
	got := strings.Join(s.Scripts, " ")
	if !strings.Contains(got, "/dashboard.js") || !strings.Contains(got, "/dashboard-remove.js") || strings.Contains(got, "theme.js") || strings.Contains(got, "dashboard-sheet.js") || strings.Contains(got, "evil") || strings.Contains(got, "/x.js") {
		t.Errorf("the page's scripts are run again, theme and the sheet itself and other hosts are not: %v", s.Scripts)
	}
	if len(s.CSS) != 1 || s.CSS[0] != "/dashboard-sheet.css" {
		t.Errorf("the sheet's rules: %v", s.CSS)
	}
}

func TestTheCoreIsNotLoadedTwiceAndAKeyClickOrAModifiedClickIsTheLinkItAlwaysWas(t *testing.T) {
	const href = "/projects/cirak/remove"
	o := runSheet(t, map[string]any{"href": href, "core": true, "pages": map[string]any{href: sheetPage()}, "steps": []any{map[string]any{"click": map[string]any{"ctrlKey": true}}, map[string]any{"click": map[string]any{"metaKey": true}}, map[string]any{"click": map[string]any{"button": 1}}, map[string]any{"click": map[string]any{"defaultPrevented": true}}}})
	if o.Prevented != 0 || o.Opened != 0 || len(o.Fetched) != 0 {
		t.Errorf("a modified click went to the sheet: %+v", o)
	}
	o = runSheet(t, map[string]any{"href": href, "core": true, "pages": map[string]any{href: sheetPage()}, "steps": []any{map[string]any{"click": true, "snap": true}}})
	if o.Snap == nil || strings.Contains(strings.Join(o.Snap.Scripts, " "), "/dashboard.js") || !strings.Contains(strings.Join(o.Snap.Scripts, " "), "/dashboard-remove.js") {
		t.Errorf("the core is there already: %+v", o.Snap)
	}
}

func TestWhenThePageCannotBeReadTheLinkGoesToItAsItAlwaysDid(t *testing.T) {
	for name, pages := range map[string]map[string]any{"a refusal": {"/r": map[string]any{"status": 403}}, "no network": {}} {
		o := runSheet(t, map[string]any{"href": "/r", "pages": pages, "steps": []any{map[string]any{"click": true}}})
		if o.Opened != 0 || len(o.Assigned) != 1 || o.Assigned[0] != "/r" {
			t.Errorf("%s: %+v", name, o)
		}
	}
	o := runSheet(t, map[string]any{"href": "/r", "pages": map[string]any{"/r": map[string]any{"main": map[string]any{"tag": "div"}}}, "steps": []any{map[string]any{"click": true}}})
	if o.Opened != 0 || len(o.Assigned) != 1 { // a page with no #content is not a page of the console
		t.Errorf("a page that is not one: %+v", o)
	}
}

func TestTheSheetClosesOnTheCloseButtonAnEscAndAClickOutsideAndTheFocusGoesBack(t *testing.T) {
	const href = "/projects/cirak/remove"
	for name, step := range map[string]map[string]any{"button": {"closeButton": true}, "esc": {"esc": true}, "outside": {"clickBackdrop": true}} {
		o := runSheet(t, map[string]any{"href": href, "pages": map[string]any{href: sheetPage()}, "steps": []any{map[string]any{"click": true}, step}})
		if o.Focused != "Remove this project" || o.Reloaded != 0 {
			t.Errorf("%s: focus %q, reloads %d", name, o.Focused, o.Reloaded)
		}
	}
	o := runSheet(t, map[string]any{"href": href, "pages": map[string]any{href: sheetPage()}, "steps": []any{map[string]any{"click": true}, map[string]any{"clickInside": true}, map[string]any{"snap": true}}})
	if o.Snap == nil || !o.Snap.Open {
		t.Error("a click inside the sheet closed it")
	}
}

func TestThePageBehindIsReadAgainOnlyWhenTheSheetMadeAWriteAndNeverForAGet(t *testing.T) {
	const href = "/projects/cirak/remove"
	pg := map[string]any{href: sheetPage()}
	run := func(steps ...any) sheetOut {
		return runSheet(t, map[string]any{"href": href, "pages": pg, "steps": append([]any{map[string]any{"click": true}}, steps...)})
	}
	if o := run(map[string]any{"write": "POST"}, map[string]any{"esc": true}); o.Reloaded != 1 {
		t.Errorf("the sheet saved something and the page behind was not read again: %d", o.Reloaded)
	}
	if o := run(map[string]any{"esc": true}); o.Reloaded != 0 {
		t.Errorf("nothing was saved and the page behind was read again: %d", o.Reloaded)
	}
	// B's P3-4 of #3096: a request the page BEHIND makes (a poll) is not the sheet's write, and a GET of the sheet's page is not a write either
	if o := run(map[string]any{"read": true}, map[string]any{"esc": true}); o.Reloaded != 0 || len(o.Assigned) != 0 {
		t.Errorf("a GET made the page behind read again: %d", o.Reloaded)
	}
	// a write made while no sheet is open is not counted for the next one
	o := runSheet(t, map[string]any{"href": href, "pages": pg, "steps": []any{map[string]any{"click": true}, map[string]any{"esc": true}, map[string]any{"write": "POST"}, map[string]any{"click": true}, map[string]any{"esc": true}}})
	if o.Reloaded != 0 {
		t.Errorf("a write outside a sheet was counted: %d", o.Reloaded)
	}
	// B's P3-5: after a write, closing goes to the link's own back address (the page it led from may be gone), and only to an address of this console
	o = runSheet(t, map[string]any{"href": href, "back": "/projects", "pages": pg, "steps": []any{map[string]any{"click": true}, map[string]any{"write": "POST"}, map[string]any{"esc": true}}})
	if o.Reloaded != 0 || len(o.Assigned) != 1 || o.Assigned[0] != "/projects" {
		t.Errorf("back: reloads %d, assigned %v", o.Reloaded, o.Assigned)
	}
	for _, bad := range []string{"//evil.example/x", "https://evil.example/", "javascript:alert(1)"} {
		o = runSheet(t, map[string]any{"href": href, "back": bad, "pages": pg, "steps": []any{map[string]any{"click": true}, map[string]any{"write": "POST"}, map[string]any{"esc": true}}})
		if o.Reloaded != 1 || len(o.Assigned) != 0 {
			t.Errorf("a back address %q was followed: reloads %d, assigned %v", bad, o.Reloaded, o.Assigned)
		}
	}
	o = runSheet(t, map[string]any{"href": href, "back": "/projects", "pages": pg, "steps": []any{map[string]any{"click": true}, map[string]any{"esc": true}}})
	if len(o.Assigned) != 0 || o.Reloaded != 0 {
		t.Errorf("closing with nothing saved went to the back address: %v", o.Assigned)
	}
}

// B's P3-2 of #3096: the console's own "cannot read" page answers 503 with a full #content. A status that is not ok is the plain link, whatever the body holds.
func TestAPageThatAnswersNotOkIsNeverShownInTheSheetEvenWithAContent(t *testing.T) {
	bad := sheetPage()
	bad["status"] = 503
	o := runSheet(t, map[string]any{"href": "/r", "pages": map[string]any{"/r": bad}, "steps": []any{map[string]any{"click": true}}})
	if o.Opened != 0 || len(o.Assigned) != 1 || o.Assigned[0] != "/r" {
		t.Errorf("%+v", o)
	}
}

// D251 (4), B's P3-3: the sheet and the pane are outside the polling scripts' count of requests, so each is pinned alone: one GET site, no timer, no other way to reach the network.
func TestTheSheetAndThePaneEachHaveOneGetAndNoTimer(t *testing.T) {
	for _, name := range []string{scriptSheet, scriptPane} {
		js := mustAsset(t, "assets/"+name)
		if n := strings.Count(js, "fetch("); n != 1 {
			t.Errorf("%s has %d fetch( calls, want 1", name, n)
		}
		for _, banned := range []string{"setTimeout", "setInterval", "requestAnimationFrame", "XMLHttpRequest", "sendBeacon", "WebSocket", "EventSource", "method:", "'POST'", "FormData"} {
			if strings.Contains(js, banned) {
				t.Errorf("%s holds %q", name, banned)
			}
		}
	}
}

func TestWithoutDialogSupportTheScriptDoesNothing(t *testing.T) {
	o := runSheet(t, map[string]any{"href": "/r", "noDialog": true, "pages": map[string]any{}, "steps": []any{}})
	if !o.NoHandler {
		t.Error("a browser with no <dialog> got a click handler")
	}
}
