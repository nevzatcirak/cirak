package dashboard

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// LIVE-2 (#3002, D245): dashboard-live.js run unmodified in node with a fake DOM. It draws the answer of /api/state/live: a link on every face with its full name for a screen reader, a ring on who
// works, yellow and "!" on who waits, the shape of the step on the line in the direction of the design, the count in the middle; names that do not cover each other; the drawing kept between answers.

const liveNodeHarness = `
const fs = require('fs'); const src = fs.readFileSync(process.argv[2], 'utf8'); const cfg = JSON.parse(process.argv[3]);
let seq = 0, rafs = [], timers = [], polls = [], nowMs = Date.parse('2026-12-31T12:00:00Z');
class E {
  constructor(tag) { this.tag = tag; this.at = {}; this.kids = []; this.parent = null; this._t = ''; this.ls = {}; this.hidden = false; this.id_ = ++seq; this.className = ''; this.namespaceURI = 'ns'; }
  setAttribute(k, v) { this.at[k] = String(v); } getAttribute(k) { return k in this.at ? this.at[k] : null; }
  appendChild(c) { if (c.parent) c.parent.kids = c.parent.kids.filter(x => x !== c); c.parent = this; this.kids.push(c); return c; } removeChild(c) { this.kids = this.kids.filter(x => x !== c); c.parent = null; return c; }
  insertBefore(c, ref) { this.mv = (this.mv || 0) + 1; if (c.parent) c.parent.kids = c.parent.kids.filter(x => x !== c); c.parent = this; const i = ref ? this.kids.indexOf(ref) : -1; if (i < 0) this.kids.push(c); else this.kids.splice(i, 0, c); return c; }
  get children() { return this.kids; } get parentNode() { return this.parent; }
  get firstChild() { return this.kids[0] || null; }
  set textContent(v) { this.w = (this.w || 0) + 1; this.kids = []; this._t = String(v); } get textContent() { return this.kids.length ? this.kids.map(k => k.textContent).join('') : this._t; }
  addEventListener(t, f) { (this.ls[t] = this.ls[t] || []).push(f); }
  walk(f) { f(this); this.kids.forEach(k => k.walk(f)); }
  querySelector(sel) { const parts = sel.split(' '); const hit = (e, p) => p[0] === '.' ? e.className.split(' ').includes(p.slice(1)) : e.tag === p; let found = null; const go = (e, i) => { for (const k of e.kids) { if (found) return; if (hit(k, parts[i])) { if (i === parts.length - 1) { found = k; return; } go(k, i + 1); } else go(k, i); } }; go(this, 0); return found; }
}
const ids = {};
for (const id of ['live', 'live-svg', 'live-words', 'live-vm', 'live-vl', 'live-map', 'live-now', 'live-nowh', 'live-feed', 'live-latest', 'live-age', 'live-more']) { ids[id] = new E(id === 'live-svg' ? 'svg' : 'x'); }
ids['stale'] = new E('p'); ids['stale'].hidden = true; // the core's banner of a request that failed
const oldList = new E('section'); ids['h-working'] = new E('h2'); oldList.appendChild(ids['h-working']);
ids['live-words'].textContent = JSON.stringify(cfg.words); ids['live'].hidden = true;
const rowEls = (cfg.rows || []).map(r => { const a = new E('a'); a.setAttribute('href', r.href); a.className = 'row run'; const w = new E('span'); w.className = 'w'; const sm = new E('small'); sm.textContent = r.line; w.appendChild(sm); a.appendChild(w); return a; });
ids['hm'] = new E('div'); ids['hm'].querySelectorAll = () => rowEls;
const document = { createElement: tag => new E(tag), getElementById: id => ids[id] || null, createElementNS: (ns, tag) => { const e = new E(tag); e.ns = ns; return e; }, hidden: false, addEventListener() {} };
const D = { el(tag, text, cls) { const e = new E(tag); if (cls) e.className = cls; if (text !== undefined && text !== null) e.textContent = text; return e; }, clear(e) { e.kids = []; }, rel: iso => 'ago:' + iso.slice(11, 19), poll(c) { polls.push(c); } };
const store = Object.assign({}, cfg.stored || {}); const ls = { getItem(k) { if (cfg.noStorage) throw new Error('denied'); return Object.prototype.hasOwnProperty.call(store, k) ? store[k] : null; }, setItem(k, v) { if (cfg.noStorage) throw new Error('denied'); store[k] = String(v); }, removeItem(k) { if (cfg.noStorage) throw new Error('denied'); delete store[k]; } };
const window = { cirakDash: D, localStorage: ls, location: { hash: cfg.hash || '', pathname: '/', search: '' }, history: { replaceState(a, b, u) { throw new Error('the address is not the place for the choice (D247)'); } }, matchMedia: () => ({ matches: !!cfg.still }), requestAnimationFrame: f => { rafs.push(f); return rafs.length; } };
const RD = Date;
new Function('window', 'document', 'setTimeout', 'Date', src)(window, document, (f, ms) => { timers.push({ f, ms }); return timers.length; }, Object.assign(function (x) { return new RD(x === undefined ? nowMs : x); }, { now: () => nowMs, parse: RD.parse }));
function summary() {
  const out = { arcOn: 0, oldHidden: oldList.hidden, links: [], arcs: [], labels: [], netDev: [], pollNow: polls.length ? !!polls[polls.length - 1].now : null, names: [], jobs: [], dots: [], nets: [], num: null, cap: null, svgDisplay: ids['live-svg'].at.display || '', mapHidden: ids['live-map'].hidden, rootHidden: ids['live'].hidden, ageHidden: ids['live-age'].hidden, ageText: ids['live-age'].textContent, moreText: ids['live-more'].textContent, moreHidden: ids['live-more'].hidden, nowIds: ids['live-now'].kids.map(k => k.id_), feedIds: ids['live-feed'].kids.map(k => k.id_), nowKids: ids['live-now'].kids.length, faceIds: ids['live-now'].kids.map(k => k.kids[0].kids[0].id_), rowWrites: (() => { let n = 0; for (const u of [ids['live-now'], ids['live-feed']]) u.walk(e => { n += e.w || 0; }); return n; })(), nowHead: ids['live-nowh'].textContent, nowRows: [], nowMv: ids['live-now'].mv || 0, feedMv: ids['live-feed'].mv || 0, feed: [], pressed: [ids['live-vm'].at['aria-pressed'], ids['live-vl'].at['aria-pressed']], poll: polls.length ? polls[polls.length - 1].base : null, pollUrl: polls.length ? polls[polls.length - 1].url : null, rafs: rafs.length, stored: Object.assign({}, store) };
  ids['live-svg'].walk(e => {
    if (e.tag === 'a') { const k = {}; e.walk(c => { if (c.tag === 'circle' && c.at.r === '21' && c.at.fill) { k.stroke = c.at.stroke; k.cx = +c.at.cx; k.cy = +c.at.cy; } if (c.tag === 'circle' && (c.at.r === '25' || c.at.r === '24.5')) { k.ring = c.at.visibility; k.ringStroke = c.at.stroke; k.ringDash = c.at['stroke-dasharray']; k.ringR = c.at.r; k.ringTurn = c.at.transform || ''; } if (c.tag === 'g' && c.kids[0] && c.kids[0].tag === 'circle' && c.kids[0].at.r === '11') { const m = /translate\(([-\d.]+) ([-\d.]+)\)/.exec(c.at.transform); k.badgeX = +m[1]; k.badgeY = +m[2]; k.badgeHidden = c.at.visibility === 'hidden'; k.badgePaths = c.kids[1].kids.length; } if (c.tag === 'text' && c.at['font-size'] === '13') k.bang = c.textContent; if (c.tag === 'image') k.image = c.at.href; if (c.tag === 'text' && c.at['font-size'] === '16') k.letter = c.textContent; }); out.links.push(Object.assign({ id: e.id_, href: e.at.href, label: e.at['aria-label'], opacity: e.at.opacity }, k)); }
    if (e.tag === 'text' && e.at['font-size'] === '14.5') out.names.push({ x: +e.at.x, y: +e.at.y, text: e.textContent });
    if (e.tag === 'text' && e.at['font-size'] === '13.5') out.jobs.push({ x: +e.at.x, y: +e.at.y, text: e.textContent });
    if (e.tag === 'text' && e.at['font-size'] === '26') out.num = e.textContent;
    if (e.tag === 'text' && e.at['font-size'] === '13' && e.at.y === '190') out.cap = e.textContent;
    if (e.tag === 'g' && e.at.transform && e.at.transform.indexOf('translate') === 0 && e.at.transform.indexOf('scale(') > 0 && e.kids.length) { const m = /translate\(([-\d.]+) ([-\d.]+)\) scale\(([-\d.]+)\)/.exec(e.at.transform); out.dots.push({ x: +m[1], y: +m[2], scale: +m[3], paths: e.kids.length, bad: e.kids[0].at.fill === 'var(--error)', outline: e.kids.some(q => q.at.stroke === 'var(--bg)' || q.at.fill === 'var(--bg)') }); }
    if (e.tag === 'path' && e.at.stroke === 'var(--primary)' && e.at.d && e.at.d[0] === 'M' && e.at['stroke-width'] === '3' && e.at.fill === 'none' && e.at.d.indexOf('L') > 0) out.nets.push(e.at.d.length);
  });
  const lp = {}; ids['live-svg'].walk(e => { if (e.tag === 'path' && e.at.id) lp[e.at.id] = e.at.d; });
  ids['live-svg'].walk(e => { if (e.tag === 'textPath') out.labels.push({ text: e.textContent, d: lp[e.at.href.slice(1)], fs: +e.parent.at['font-size'] }); });
  ids['live-svg'].walk(e => { if (e.tag === 'path' && e.at.stroke === 'var(--primary)' && e.at['stroke-width'] === '3' && e.at.d && e.at.d.indexOf('L') > 0) { const q = e.at.d.split(/[ML]/).filter(Boolean).map(z => z.split(' ').map(Number)), a = q[0], b = q[q.length - 1], L = Math.hypot(b[0] - a[0], b[1] - a[1]); let dev = 0; for (const c of q) { dev = Math.max(dev, Math.abs((b[0] - a[0]) * (a[1] - c[1]) - (a[0] - c[0]) * (b[1] - a[1])) / L); } out.netDev.push(dev); } });
  ids['live-svg'].walk(e => { if (e.tag === 'path' && e.at['stroke-width'] === '2.5' && e.at.d && e.at.d.indexOf('A') > 0 && !e.at.id) { out.arcs.push(e.at.d); if (e.at.stroke === 'var(--primary)') out.arcOn++; } });
  out.rows = rowEls.map(a => { const s = a.querySelector('.strip'); return { href: a.getAttribute('href'), line: a.querySelector('.w small').textContent, strip: s ? s.kids.length : -1 }; });
  ids['live-now'].kids.forEach(li => out.nowRows.push(li.textContent));
  ids['live-feed'].kids.forEach(li => out.feed.push(li.textContent));
  return out;
}
const results = [];
for (const step of cfg.steps) {
  if (step.render !== undefined) { polls[polls.length - 1].render(step.render); }
  if (step.click) { for (const f of ids[step.click].ls.click || []) f({}); }
  if (step.failed !== undefined) { ids['stale'].hidden = !step.failed; }
  if (step.advance) { nowMs += step.advance; }
  if (step.timer) { const t = timers.shift(); if (t) t.f(); }
  if (step.frame !== undefined) { const f = rafs.shift(); if (f) f(step.frame); }
  if (step.hide !== undefined) { document.hidden = step.hide; }
  results.push(summary());
}
console.log(JSON.stringify(results));
`

type liveSum struct {
	Links []struct {
		ID                                    int
		Href, Label, Opacity                  string
		Stroke, Ring, Bang, Image, Letter     string
		RingStroke, RingDash, RingR, RingTurn string
		Cx, Cy, BadgeX, BadgeY                float64
		BadgeHidden                           bool
		BadgePaths                            int
	}
	Labels []struct {
		Text, D string
		Fs      float64
	}
	Rows []struct {
		Href, Line string
		Strip      int
	}
	ArcOn       int
	OldHidden   bool
	Arcs        []string
	NetDev      []float64
	PollNow     *bool
	Names, Jobs []struct {
		X, Y float64
		Text string
	}
	Dots []struct {
		X, Y, Scale float64
		Paths       int
		Bad         bool
		Outline     bool
	}
	Nets                                            []int
	Num, Cap, SvgDisplay, AgeText, NowHead, PollURL string
	MapHidden, RootHidden, AgeHidden                bool
	NowRows, Feed, Pressed                          []string
	Poll, Rafs                                      int
	MoreText                                        string
	MoreHidden                                      bool
	NowIds, FeedIds                                 []int
	NowKids, RowWrites                              int
	NowMv, FeedMv                                   int // how many times the list was handed an element to place (insertBefore), counted from the start
	FaceIds                                         []int
	Stored                                          map[string]string
}

var mapWords = map[string]string{
	"state.working": "Works now", "state.idle": "Idle", "state.stopped": "Asleep", "state.waiting": "Waits for you",
	"end.finished": "Finished", "end.failed": "Failed", "step.think": "thinks", "step.read": "reads files", "step.read.n": "reads {0}", "step.write": "writes files", "step.write.n": "writes {0}",
	"step.command": "runs a command", "step.test": "runs tests", "step.test.failed": "tests failed", "step.net": "uses the internet", "step.git": "works with GitHub", "step.helper": "starts a helper", "step.message": "got a message",
	"past.think": "thought", "past.read": "read files", "past.read.n": "read {0}", "past.write": "wrote files", "past.write.n": "wrote {0}", "past.command": "ran a command", "past.test": "ran tests", "past.test.failed": "tests failed", "past.net": "used the internet", "past.git": "worked with GitHub", "past.helper": "started a helper", "past.message": "got a message",
	"map.aria": "Live map", "map.work": "work now", "map.more": "{0} more not drawn", "map.more.line": "{0} more agents are not drawn on the map; choose List to see them all.", "list.all": "All agents", "list.now": "Now", "old": "Showing what was true {0}; the last refresh failed",
}

type mapAg map[string]any

func mapAgent(project, name, state string, extra mapAg) mapAg {
	a := mapAg{"project": project, "workspace": "main", "agent": name, "state": state, "href": "/projects/" + project + "/main/" + name, "short_job": "Login", "tool": "claudecode", "counts": map[string]int{}, "steps": []any{}}
	for k, v := range extra {
		a[k] = v
	}
	return a
}

func runLive(t *testing.T, cfg map[string]any) []liveSum {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	cfg["words"] = mapWords
	b := withKinds(cfg)
	dir := t.TempDir()
	h := dir + "/h.js"
	if err := os.WriteFile(h, []byte(liveNodeHarness), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("node", h, "assets/dashboard-live.js", string(b)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r []liveSum
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return r
}

func liveModel(agents ...mapAg) map[string]any { return map[string]any{"agents": agents} }

var mapLiveRead = mapAg{"current": mapAg{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z"}, "since": "2026-12-31T11:58:00Z",
	"steps": []any{mapAg{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z", "thread": "main"}, mapAg{"kind": "test", "failed": true, "at": "2026-12-31T11:59:30Z", "thread": "main"}}, "model": "Sonnet 4.5", "face": "/faces/hopper.svg"}

func TestTheMapDrawsEveryAgentAsALinkWithAFullNameAndWhoWaitsInYellow(t *testing.T) {
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(
		mapAgent("api", "hopper", "working", mapLiveRead),
		mapAgent("api", "kindi", "idle", mapAg{"waiting": true, "face": "/faces/kindi.svg"}),
		mapAgent("web", "my-helper", "idle", mapAg{"letter": "M", "short_job": ""}))}}})
	s := r[0]
	if s.RootHidden || s.MapHidden || s.SvgDisplay != "inline" {
		t.Fatalf("the map is not shown: %+v", s)
	}
	if len(s.Links) != 3 {
		t.Fatalf("%d links", len(s.Links))
	}
	byHref := map[string]int{}
	for i, l := range s.Links {
		byHref[l.Href] = i
	}
	h, k, m := s.Links[byHref["/projects/api/main/hopper"]], s.Links[byHref["/projects/api/main/kindi"]], s.Links[byHref["/projects/web/main/my-helper"]]
	if h.Label != "Hopper, api, reads main.go" || k.Label != "Kindi, api, Waits for you" || m.Label != "My-helper, web, Idle" {
		t.Errorf("the names for a screen reader: %q %q %q", h.Label, k.Label, m.Label)
	}
	if h.Ring != "visible" || k.Ring != "visible" || m.Ring != "hidden" {
		t.Errorf("a ring stands on who works and on who waits, on nobody else: %q %q %q", h.Ring, k.Ring, m.Ring)
	}
	if h.RingStroke != "var(--primary)" || h.RingDash == "none" || k.RingStroke != "var(--attention)" || k.RingDash != "none" || k.RingTurn != "" {
		t.Errorf("who works has the turning arc, who waits a whole yellow ring that does not turn: %+v %+v", h, k)
	}
	if k.Bang != "!" || h.Bang != "" {
		t.Errorf("who waits has a !: %+v %+v", k, h)
	}
	if h.Image != "/faces/hopper.svg" || m.Letter != "M" || m.Image != "" {
		t.Errorf("faces: %q %q %q", h.Image, m.Letter, m.Image)
	}
	if h.Opacity != "1" || m.Opacity == "1" {
		t.Errorf("who is still is quieter: %s %s", h.Opacity, m.Opacity)
	}
	if s.Num != "1" || s.Cap != "work now" {
		t.Errorf("the middle says %q %q", s.Num, s.Cap)
	}
	var job string
	for _, j := range s.Jobs {
		job += j.Text + "|"
	}
	if job != "Login|Login||" && job != "Login||Login|" && job != "||Login|Login|" {
		t.Errorf("the job stands under each name, and is absent for none: %q", job)
	}
}

func TestWhileAnAgentWorksTheAnswerIsAskedEveryTwoSecondsAndEveryThirtyWhenNoneDoes(t *testing.T) {
	work := liveModel(mapAgent("api", "hopper", "working", mapLiveRead))
	calm := liveModel(mapAgent("api", "hopper", "idle", nil))
	r := runLive(t, map[string]any{"steps": []any{map[string]any{}, map[string]any{"render": work}, map[string]any{"render": calm}, map[string]any{"render": work}}})
	if r[0].PollURL != "/api/state/live" {
		t.Errorf("the address: %q", r[0].PollURL)
	}
	if r[1].Poll != 2000 || r[2].Poll != 30000 || r[3].Poll != 2000 {
		t.Errorf("the intervals while working, idle, working: %d %d %d", r[1].Poll, r[2].Poll, r[3].Poll)
	}
}

// V6-1: the map is drawn with every agent (the idle ones dim); the list is the server's, so the script writes no list of its own.
func TestWhenNobodyWorksTheMapStillShowsEveryAgentAndTheScriptWritesNoList(t *testing.T) {
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(mapAgent("api", "hopper", "idle", nil), mapAgent("api", "kindi", "stopped", nil))}}})
	s := r[0]
	if s.SvgDisplay != "inline" || s.MapHidden || len(s.NowRows) != 0 || len(s.Links) != 2 {
		t.Errorf("%+v", s)
	}
	e := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel()}}})
	if !e[0].RootHidden {
		t.Error("no agent at all: the section stays hidden")
	}
}

// D247 (FIX-3041, #3050): the choice of Map or List is kept in the browser: localStorage, ONE key (`cirak-live-view`), TWO words (`map`, `list`), every use in try/catch; no address, no cookie.
func TestTheSwitchChoosesMapOrListAndTheChoiceIsKeptInTheBrowser(t *testing.T) {
	m := liveModel(mapAgent("api", "hopper", "working", mapLiveRead), mapAgent("api", "kindi", "idle", nil))
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": m}, map[string]any{"click": "live-vl"}, map[string]any{"click": "live-vm"}}})
	if r[0].Pressed[0] != "true" || r[1].Pressed[1] != "true" || r[1].SvgDisplay != "none" || r[2].SvgDisplay != "inline" {
		t.Errorf("map, list, map: %+v %+v %+v", r[0], r[1], r[2])
	}
	if r[1].Stored["cirak-live-view"] != "list" || r[2].Stored["cirak-live-view"] != "map" || len(r[2].Stored) != 1 {
		t.Errorf("the choice is kept under one key as one of two words: %v then %v", r[1].Stored, r[2].Stored)
	}
	l := runLive(t, map[string]any{"stored": map[string]string{"cirak-live-view": "list"}, "steps": []any{map[string]any{"render": m}}})
	if l[0].SvgDisplay != "none" || l[0].Pressed[1] != "true" {
		t.Error("a page opened by a browser that kept list starts as the list")
	}
	for _, odd := range []string{"", "table", "LIST", "<b>", "x"} {
		o := runLive(t, map[string]any{"stored": map[string]string{"cirak-live-view": odd}, "steps": []any{map[string]any{"render": m}}})
		if o[0].SvgDisplay != "inline" || o[0].Pressed[0] != "true" {
			t.Errorf("a kept word %q that is not one of the two starts as the map", odd)
		}
		if _, there := o[0].Stored["cirak-live-view"]; there {
			t.Errorf("a kept word %q that is not one of the two is put away", odd)
		}
	}
	// a browser that refuses storage (private mode, blocked): the switch still works for the page's life and nothing throws
	d := runLive(t, map[string]any{"noStorage": true, "steps": []any{map[string]any{"render": m}, map[string]any{"click": "live-vl"}, map[string]any{"click": "live-vm"}}})
	if d[1].SvgDisplay != "none" || d[2].SvgDisplay != "inline" {
		t.Errorf("without storage the switch must still work: %v %v", d[1].SvgDisplay, d[2].SvgDisplay)
	}
}

func TestOnlyWhatChangedIsChangedSoATapNeverLandsOnAReplacedElement(t *testing.T) {
	a := mapAgent("api", "hopper", "working", mapLiveRead)
	b := mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": "test", "at": "2026-12-31T12:00:00Z"}, "face": "/faces/hopper.svg"})
	k := mapAgent("api", "kindi", "idle", nil)
	k2 := mapAgent("api", "kindi", "idle", mapAg{"waiting": true})
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a, k)}, map[string]any{"render": liveModel(b, k)}, map[string]any{"render": liveModel(b, k2)}, map[string]any{"render": liveModel(b)}}})
	id := func(s liveSum, href string) int {
		for _, l := range s.Links {
			if l.Href == href {
				return l.ID
			}
		}
		return -1
	}
	if id(r[0], "/projects/api/main/hopper") != id(r[1], "/projects/api/main/hopper") || id(r[1], "/projects/api/main/kindi") != id(r[2], "/projects/api/main/kindi") || id(r[0], "/projects/api/main/hopper") < 0 {
		t.Errorf("the links were replaced between answers of the same agents: %v %v %v", r[0].Links, r[1].Links, r[2].Links)
	}
	if r[1].Links[0].Label == r[0].Links[0].Label {
		t.Errorf("the label did not follow the step: %q", r[1].Links[0].Label)
	}
	if r[2].Links[1].Bang != "!" && r[2].Links[0].Bang != "!" {
		t.Error("who began to wait shows it without a rebuild")
	}
	if len(r[3].Links) != 1 {
		t.Errorf("an agent that left is gone: %d links", len(r[3].Links))
	}
}

func TestTwentyAgentsInEightProjectsFitAndTheRestIsCounted(t *testing.T) {
	var ags []mapAg
	for i := 0; i < 20; i++ {
		st := "idle"
		if i%7 == 0 {
			st = "working"
		}
		ags = append(ags, mapAgent(fmt.Sprintf("project%d", i%8), fmt.Sprintf("agent%02d", i), st, mapAg{"current": mapAg{"kind": "think", "at": "2026-12-31T11:59:58Z"}, "letter": "A"}))
	}
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(ags...)}}})
	s := r[0]
	if len(s.Links) != 3 || s.Cap != "work now" || !strings.Contains(s.MoreText, "17 more agents") {
		t.Fatalf("above what fits the map shows those who work; the middle says only what it counts and the line above the map says how many more: %d links, %q, %q", len(s.Links), s.Cap, s.MoreText)
	}
	// 12 and more who work: the 12 first are drawn, no name covers another
	var many []mapAg
	for i := 0; i < 20; i++ {
		many = append(many, mapAgent(fmt.Sprintf("project%d", i%8), fmt.Sprintf("agent%02d", i), "working", mapAg{"letter": "A", "current": mapAg{"kind": "think", "at": "2026-12-31T11:59:58Z"}}))
	}
	m := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(many...)}}})[0]
	if n := len(m.Links); n < 6 || n > 12 || m.Cap != "work now" || !strings.Contains(m.MoreText, fmt.Sprintf("%d more agents", 20-n)) {
		t.Fatalf("%d links, %q, %q", len(m.Links), m.Cap, m.MoreText)
	}
	for i := range m.Names {
		for j := i + 1; j < len(m.Names); j++ {
			a, b := m.Names[i], m.Names[j]
			wa, wb := 7.6*float64(len(a.Text)), 7.6*float64(len(b.Text))
			if math.Abs(a.X-b.X) < (wa+wb)/2 && math.Abs(a.Y-b.Y) < 15 {
				t.Errorf("the names %q and %q cover each other: %v %v", a.Text, b.Text, a, b)
			}
		}
	}
	for _, n := range m.Names {
		if n.X < -30 || n.X > 390 || n.Y < -36 || n.Y > 382 {
			t.Errorf("the name %q is outside the map: %v", n.Text, n)
		}
	}
}

// the direction of each shape on its line, as the table of the design says: towards the agent (reading, tests, the internet, a message from the person) runs from the middle of the map out to its face,
// away from the agent (thinking, writing, commands, GitHub, a helper) runs back to the middle (the centre of the map is at 180, 172)
func TestEachShapeMovesInTheDirectionOfTheDesign(t *testing.T) {
	for kind, towards := range map[string]bool{"think": false, "read": true, "write": false, "command": false, "test": true, "git": false, "helper": false, "message": true} {
		a := mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": kind, "at": "2026-12-31T11:59:58Z"}})
		r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a)}, map[string]any{"frame": 20.0}, map[string]any{"frame": 330.0}}})
		d := func(s liveSum) float64 {
			if len(s.Dots) == 0 {
				t.Fatalf("%s: no shape on the line", kind)
			}
			return math.Hypot(s.Dots[0].X-180, s.Dots[0].Y-172)
		}
		d1, d2 := d(r[1]), d(r[2])
		if towards && !(d2 > d1) || !towards && !(d2 < d1) {
			t.Errorf("%s: %.1f from the middle, then %.1f; towards the agent = %v", kind, d1, d2, towards)
		}
	}
}

func TestAFailedRequestKeepsThePictureAndSaysInWordsHowOldItIs(t *testing.T) {
	m := liveModel(mapAgent("api", "hopper", "working", mapLiveRead))
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": m}, map[string]any{"advance": 5000, "timer": true}, map[string]any{"advance": 9000, "failed": true, "timer": true}, map[string]any{"render": m, "failed": false}}})
	if !r[1].AgeHidden || r[2].AgeHidden || !strings.Contains(r[2].AgeText, "Showing what was true ago:12:00:05; the last refresh failed") || len(r[2].Links) != 1 {
		t.Errorf("fresh %v, old %v %q, the picture stays %d", r[1].AgeHidden, r[2].AgeHidden, r[2].AgeText, len(r[2].Links))
	}
	if !r[3].AgeHidden {
		t.Error("a new answer takes the notice away")
	}
}

func TestReducedMotionHasOneStillShapeInTheMiddleOfTheLineAndNoRingTurning(t *testing.T) {
	m := liveModel(mapAgent("api", "hopper", "working", mapLiveRead))
	r := runLive(t, map[string]any{"still": true, "steps": []any{map[string]any{"render": m}, map[string]any{"render": m}}})
	s := r[1]
	if s.Rafs != 0 || len(s.Dots) != 1 || s.Links[0].Ring != "hidden" {
		t.Fatalf("frames asked %d, shapes %d, ring %q", s.Rafs, len(s.Dots), s.Links[0].Ring)
	}
	if r[0].Dots[0].X != s.Dots[0].X || r[0].Dots[0].Y != s.Dots[0].Y {
		t.Error("the still shape moves between answers")
	}
}

func TestNothingIsDrawnWhileTheTabIsHiddenAndTheFramesStopWhenNobodyWorks(t *testing.T) {
	work := liveModel(mapAgent("api", "hopper", "working", mapLiveRead))
	calm := liveModel(mapAgent("api", "hopper", "idle", nil))
	h := runLive(t, map[string]any{"steps": []any{map[string]any{"hide": true}, map[string]any{"render": work}}})
	if h[1].Rafs != 0 {
		t.Errorf("a hidden page asked for %d frames", h[1].Rafs)
	}
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": work}, map[string]any{"frame": 100.0}, map[string]any{"render": calm}, map[string]any{"frame": 200.0}}})
	if r[1].Rafs != 1 || r[3].Rafs != 0 {
		t.Errorf("frames asked while working %d, after nobody works %d", r[1].Rafs, r[3].Rafs)
	}
}

func TestAFailedTestShowsAsARedCrossOnTheLine(t *testing.T) {
	a := mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": "test", "failed": true, "at": "2026-12-31T11:59:58Z"}})
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a)}, map[string]any{"frame": 100.0}}})
	if len(r[1].Dots) != 1 || !r[1].Dots[0].Bad || !strings.Contains(r[1].Links[0].Label, "tests failed") {
		t.Errorf("%+v %q", r[1].Dots, r[1].Links[0].Label)
	}
}

func TestTheNetShapeIsAWaveAlongTheWholeLine(t *testing.T) {
	a := mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": "net", "at": "2026-12-31T11:59:58Z"}})
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a)}, map[string]any{"frame": 100.0}}})
	if len(r[1].Nets) != 1 || r[1].Nets[0] < 200 {
		t.Errorf("a wave of %v points", r[1].Nets)
	}
}

// the script draws with DOM calls only: no markup from data, no inline style or script, no storage, no second request site, no timer that repeats by itself
func TestTheLiveScriptKeepsTheRulesOfTheScripts(t *testing.T) {
	b, err := os.ReadFile("assets/" + scriptLive)
	if err != nil {
		t.Fatal(err)
	}
	js := string(b)
	for _, banned := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", ".style", "'style'", "onclick", "onload", "http://", "https://", "setInterval", "sessionStorage", "document.cookie", "fetch(", "'POST'", "eval(", "new Function", "<script", "javascript:"} {
		if strings.Contains(js, banned) {
			t.Errorf("%s contains %q", scriptLive, banned)
		}
	}
	// every word it reads is a word the page carries, in both languages
	keys := map[string]bool{}
	for _, k := range liveWordKeys {
		keys[strings.TrimPrefix(k, "live.")] = true
	}
	keys["state.waiting"] = true // LIVE-NITS (#3100 item 4): the page's own word for who waits, added by liveWordsOf
	for _, m := range regexp.MustCompile(`\bt\('([a-z.]+)'`).FindAllStringSubmatch(js, -1) {
		if strings.HasSuffix(m[1], ".") { // a prefix: the kind is added by the script, checked below
			continue
		}
		if !keys[m[1]] {
			t.Errorf("the script reads the word %q and the page does not carry it", m[1])
		}
	}
	for _, kind := range []string{"think", "read", "write", "command", "test", "net", "git", "helper", "message"} {
		if !keys["step."+kind] {
			t.Errorf("no word for the step %q", kind)
		}
	}
	for _, l := range []i18n.Lang{i18n.EN, i18n.TR} {
		for k, v := range liveWordsOf(l) {
			if v == "" || v == "live."+k {
				t.Errorf("%s: the word %q is missing", l, k)
			}
		}
	}
	if liveWordsOf(i18n.TR)["state.waiting"] == liveWordsOf(i18n.EN)["state.waiting"] {
		t.Error("the Turkish page has the English word")
	}
}

// FIX-3041-2 (#3058, B's P2-1): a file name may carry "$" (SafeName lets it through): "$'", "$&" and "$`" in it are text, not replacement patterns of String.replace.
func TestADollarInAFileNameIsTextInTheSentence(t *testing.T) {
	for _, name := range []string{"a$'b.go", "x$&.go", "c$`d.go", "$$e.go", "$1f.go"} {
		a := mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": "read", "name": name, "at": "2026-12-31T11:59:58Z"}})
		r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a)}}})
		if want := "Hopper, api, reads " + name; r[0].Links[0].Label != want {
			t.Errorf("the sentence for %q: %q, want %q", name, r[0].Links[0].Label, want)
		}
	}
}

// FIX-3041-2 (#3058, B's P3-1): "N more agents not drawn" is said in words in the page too, not only in the SVG's text that a screen reader skips.
func TestTheAgentsNotDrawnAreCountedInWordsBesideTheMap(t *testing.T) {
	var many []mapAg
	for i := 0; i < 20; i++ {
		many = append(many, mapAgent(fmt.Sprintf("project%d", i%8), fmt.Sprintf("agent%02d", i), "working", mapAg{"letter": "A", "current": mapAg{"kind": "think", "at": "2026-12-31T11:59:58Z"}}))
	}
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(many...)}, map[string]any{"render": liveModel(many[0])}}})
	if r[0].MoreHidden || !strings.Contains(r[0].MoreText, "agents are not drawn") || strings.Contains(r[0].MoreText, "{0}") {
		t.Errorf("the line: hidden=%v %q", r[0].MoreHidden, r[0].MoreText)
	}
	if !r[1].MoreHidden || r[1].MoreText != "" {
		t.Errorf("nothing is left out: the line is hidden and empty (%v %q)", r[1].MoreHidden, r[1].MoreText)
	}
}

// withKinds writes the answer of the server's one state source into a hand-made agent of a script test: the scripts decide on `kind` (FIX-3184), and the server derives it from agentStateOf; a test that
// writes only state and waiting gets the kind those two mean (waiting, then working, else asleep). An agent that names its kind keeps it.
func withKinds(v any) []byte {
	b, _ := json.Marshal(v)
	var x any
	_ = json.Unmarshal(b, &x)
	var walk func(any)
	walk = func(n any) {
		switch t := n.(type) {
		case map[string]any:
			if st, ok := t["state"].(string); ok && t["kind"] == nil {
				switch {
				case t["waiting"] == true:
					t["kind"] = "waits"
				case st == "working":
					t["kind"] = "works"
				default:
					t["kind"] = "sleeps"
				}
			}
			for _, c := range t {
				walk(c)
			}
		case []any:
			for _, c := range t {
				walk(c)
			}
		}
	}
	walk(x)
	out, _ := json.Marshal(x)
	return out
}

// FIX-3184 (#3192): the map keeps no rule of its own: it decides on `kind`. An agent whose `state` says idle and `waiting` says nothing, but whose kind is "waits", is drawn yellow with a !; one whose state
// says working and waiting is true, but whose kind is "finished", is drawn still (B's probe: lovelace read "finished" on the map and "waits" on Home).
func TestTheMapDecidesOnTheKindAndNotOnStateOrWaiting(t *testing.T) {
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(
		mapAgent("api", "lovelace", "idle", mapAg{"kind": "waits"}),
		mapAgent("web", "curie", "working", mapAg{"kind": "finished", "waiting": true}))}}})
	s := r[0]
	by := map[string]int{}
	for i, l := range s.Links {
		by[l.Href] = i
	}
	l, c := s.Links[by["/projects/api/main/lovelace"]], s.Links[by["/projects/web/main/curie"]]
	if l.Ring != "visible" || l.RingStroke != "var(--attention)" || l.Bang != "!" {
		t.Errorf("kind waits is not drawn yellow with a !: %+v", l)
	}
	if c.Ring != "hidden" || c.Bang != "" {
		t.Errorf("kind finished is drawn as if it worked or waited: %+v", c)
	}
	// B's P3-2 of #3196: on() also chooses the face's opacity and the colour of the project's arc: who waits is in full colour and its project's arc is on; who is finished is quiet and its arc is not
	if l.Opacity != "1" || c.Opacity != "0.6" || s.ArcOn != 1 {
		t.Errorf("the opacity and the arc follow the kind: waits %s, finished %s, arcs on %d (want 1, 0.6, 1)", l.Opacity, c.Opacity, s.ArcOn)
	}
}

// V6-1b (#3200 item 2): the answer adds to the server's row of who works the step it does (second line) and the strip of its steps (one mark per step, at most twelve); a row of somebody who does not
// work, or with no steps, keeps what the server wrote and has no strip.
func TestTheRowOfWhoWorksGetsItsStepAndItsStripAndNothingWhereThereAreNoSteps(t *testing.T) {
	with := mapAgent("api", "hopper", "working", mapLiveRead)
	with["steps"] = []mapAg{{"kind": "read", "name": "a.go", "at": "2026-12-31T11:59:50Z", "thread": "t"}, {"kind": "test", "at": "2026-12-31T11:59:40Z", "thread": "t"}, {"kind": "think", "at": "2026-12-31T11:59:30Z", "thread": "t"}}
	none := mapAgent("api", "kindi", "working", mapAg{"current": mapAg{"kind": "test", "at": "2026-12-31T11:59:58Z"}, "since": "2026-12-31T11:58:00Z"})
	still := mapAgent("api", "popper", "idle", nil)
	still["steps"] = with["steps"]
	r := runLive(t, map[string]any{"rows": []map[string]string{{"href": "/projects/api/main/hopper", "line": "Working"}, {"href": "/projects/api/main/kindi", "line": "Working"}, {"href": "/projects/api/main/popper", "line": "Waiting"}},
		"steps": []any{map[string]any{"render": liveModel(with, none, still)}}})
	by := map[string]int{}
	for i, x := range r[0].Rows {
		by[x.Href] = i
	}
	h, k, p := r[0].Rows[by["/projects/api/main/hopper"]], r[0].Rows[by["/projects/api/main/kindi"]], r[0].Rows[by["/projects/api/main/popper"]]
	if h.Line != "Reads main.go" || h.Strip != 3 {
		t.Errorf("who works with steps: %+v, want the step in words and three marks", h)
	}
	if k.Line != "Runs tests" || k.Strip != -1 {
		t.Errorf("who works with no steps: %+v, want the step and no strip", k)
	}
	if p.Line != "Waiting" || p.Strip != -1 {
		t.Errorf("who does not work keeps the server's words and has no strip: %+v", p)
	}
}
