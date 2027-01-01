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
}
const ids = {};
for (const id of ['live', 'live-svg', 'live-words', 'live-vm', 'live-vl', 'live-map', 'live-now', 'live-nowh', 'live-feed', 'live-latest', 'live-age', 'live-more']) { ids[id] = new E(id === 'live-svg' ? 'svg' : 'x'); }
const oldList = new E('section'); ids['h-working'] = new E('h2'); oldList.appendChild(ids['h-working']);
ids['live-words'].textContent = JSON.stringify(cfg.words); ids['live'].hidden = true;
const document = { getElementById: id => ids[id] || null, createElementNS: (ns, tag) => { const e = new E(tag); e.ns = ns; return e; }, hidden: false, addEventListener() {} };
const D = { el(tag, text, cls) { const e = new E(tag); if (cls) e.className = cls; if (text !== undefined && text !== null) e.textContent = text; return e; }, clear(e) { e.kids = []; }, rel: iso => 'ago:' + iso.slice(11, 19), poll(c) { polls.push(c); } };
const store = Object.assign({}, cfg.stored || {}); const ls = { getItem(k) { if (cfg.noStorage) throw new Error('denied'); return Object.prototype.hasOwnProperty.call(store, k) ? store[k] : null; }, setItem(k, v) { if (cfg.noStorage) throw new Error('denied'); store[k] = String(v); }, removeItem(k) { if (cfg.noStorage) throw new Error('denied'); delete store[k]; } };
const window = { cirakDash: D, localStorage: ls, location: { hash: cfg.hash || '', pathname: '/', search: '' }, history: { replaceState(a, b, u) { throw new Error('the address is not the place for the choice (D247)'); } }, matchMedia: () => ({ matches: !!cfg.still }), requestAnimationFrame: f => { rafs.push(f); return rafs.length; } };
const RD = Date;
new Function('window', 'document', 'setTimeout', 'Date', src)(window, document, (f, ms) => { timers.push({ f, ms }); return timers.length; }, Object.assign(function (x) { return new RD(x === undefined ? nowMs : x); }, { now: () => nowMs, parse: RD.parse }));
function summary() {
  const out = { oldHidden: oldList.hidden, links: [], arcs: [], labels: [], netDev: [], pollNow: polls.length ? !!polls[polls.length - 1].now : null, names: [], jobs: [], dots: [], nets: [], num: null, cap: null, svgDisplay: ids['live-svg'].at.display || '', mapHidden: ids['live-map'].hidden, rootHidden: ids['live'].hidden, ageHidden: ids['live-age'].hidden, ageText: ids['live-age'].textContent, moreText: ids['live-more'].textContent, moreHidden: ids['live-more'].hidden, nowIds: ids['live-now'].kids.map(k => k.id_), feedIds: ids['live-feed'].kids.map(k => k.id_), nowKids: ids['live-now'].kids.length, faceIds: ids['live-now'].kids.map(k => k.kids[0].kids[0].id_), rowWrites: (() => { let n = 0; for (const u of [ids['live-now'], ids['live-feed']]) u.walk(e => { n += e.w || 0; }); return n; })(), nowHead: ids['live-nowh'].textContent, nowRows: [], nowMv: ids['live-now'].mv || 0, feedMv: ids['live-feed'].mv || 0, feed: [], pressed: [ids['live-vm'].at['aria-pressed'], ids['live-vl'].at['aria-pressed']], poll: polls.length ? polls[polls.length - 1].base : null, pollUrl: polls.length ? polls[polls.length - 1].url : null, rafs: rafs.length, stored: Object.assign({}, store) };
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
  ids['live-svg'].walk(e => { if (e.tag === 'path' && e.at['stroke-width'] === '2.5' && e.at.d && e.at.d.indexOf('A') > 0 && !e.at.id) out.arcs.push(e.at.d); });
  ids['live-now'].kids.forEach(li => out.nowRows.push(li.textContent));
  ids['live-feed'].kids.forEach(li => out.feed.push(li.textContent));
  return out;
}
const results = [];
for (const step of cfg.steps) {
  if (step.render !== undefined) { polls[polls.length - 1].render(step.render); }
  if (step.click) { for (const f of ids[step.click].ls.click || []) f({}); }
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
	b, _ := json.Marshal(cfg)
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
	if len(s.NowRows) != 2 || !strings.Contains(s.NowRows[0]+s.NowRows[1], "reads main.go") || !strings.Contains(s.NowRows[0]+s.NowRows[1], "Waits for you") || s.NowHead != "Now" {
		t.Errorf("Now carries the same facts in words: %v %q", s.NowRows, s.NowHead)
	}
	if !strings.HasSuffix(s.NowRows[0], "Sonnet 4.5Claude Code") || strings.Contains(s.NowRows[0], "\u00b7 Sonnet") || strings.Contains(s.NowRows[0], "Sonnet 4.5 \u00b7") {
		t.Errorf("the model stands first and the tool under it, no dot between: %q", s.NowRows[0])
	}
	if len(s.Feed) != 2 || !strings.Contains(s.Feed[0], "Hopper reads main.go") || !strings.Contains(s.Feed[1], "Hopper tests failed") {
		t.Errorf("Latest: %v", s.Feed)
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

func TestWhenNobodyWorksThereIsNoMapAndTheListOfAllAgentsInstead(t *testing.T) {
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(mapAgent("api", "hopper", "idle", nil), mapAgent("api", "kindi", "stopped", nil))}}})
	s := r[0]
	if s.SvgDisplay != "none" || !s.MapHidden || len(s.NowRows) != 2 || s.NowHead != "All agents" {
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
	if r[0].Pressed[0] != "true" || r[1].Pressed[1] != "true" || r[1].SvgDisplay != "none" || len(r[1].NowRows) != 2 || r[2].SvgDisplay != "inline" || len(r[2].NowRows) != 1 {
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
	if len(s.NowRows) != 3 {
		t.Errorf("Now lists those who work: %d", len(s.NowRows))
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
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": m}, map[string]any{"advance": 5000, "timer": true}, map[string]any{"advance": 9000, "timer": true}, map[string]any{"render": m}}})
	if !r[1].AgeHidden || r[2].AgeHidden || !strings.Contains(r[2].AgeText, "Showing what was true ago:12:00:00; the last refresh failed") || len(r[2].Links) != 1 {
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

// FIX-3041-2 (#3058, B's P1-1): the rows of "Now" and of the latest steps are kept by agent (and step) between answers, as the map is: a row an agent keeps is the same element in the next answer, so a focus or a touch on it
// is not lost every two seconds; only the text and attributes that changed are changed; a row that is gone is removed and one that is new is added.
func TestTheRowsOfTheListsAreTheSameElementsInTheNextAnswerAndOnlyTheirWordsChange(t *testing.T) {
	a1 := mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z"}, "steps": []any{mapAg{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z", "thread": "main"}}})
	a2 := mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": "test", "at": "2026-12-31T12:00:00Z"}, "steps": []any{mapAg{"kind": "test", "at": "2026-12-31T12:00:00Z", "thread": "main"}, mapAg{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z", "thread": "main"}}})
	k1 := mapAgent("api", "kindi", "idle", mapAg{"waiting": true})
	k2 := mapAgent("api", "kindi", "idle", mapAg{"waiting": true, "short_job": "Other job"})
	p1 := mapAgent("web", "popper", "working", mapAg{"current": mapAg{"kind": "think", "at": "2026-12-31T11:59:58Z"}})
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a1, k1)}, map[string]any{"render": liveModel(a2, k2)}, map[string]any{"render": liveModel(p1, a2, k2)}, map[string]any{"render": liveModel(a2)}}})
	if len(r[0].NowIds) != 2 || len(r[1].NowIds) != 2 {
		t.Fatalf("rows: %v %v", r[0].NowIds, r[1].NowIds)
	}
	same := func(x, y []int) bool {
		if len(x) != len(y) {
			return false
		}
		for i := range x {
			if x[i] != y[i] {
				return false
			}
		}
		return true
	}
	if !same(r[0].NowIds, r[1].NowIds) {
		t.Errorf("the rows of Now were rebuilt between two answers of the same agents: %v then %v", r[0].NowIds, r[1].NowIds)
	}
	if !strings.Contains(r[1].NowRows[0], "runs tests") || !strings.Contains(r[1].NowRows[1], "Other job") {
		t.Errorf("the words of a kept row did not follow the answer: %v", r[1].NowRows)
	}
	if len(r[0].FeedIds) != 1 || len(r[1].FeedIds) != 2 || r[1].FeedIds[1] != r[0].FeedIds[0] {
		t.Errorf("the row of a step that is still there is kept (feed %v then %v)", r[0].FeedIds, r[1].FeedIds)
	}
	if r[2].NowKids != 3 || r[3].NowKids != 1 {
		t.Errorf("a new agent adds a row and one that left takes its away: %d then %d", r[2].NowKids, r[3].NowKids)
	}
	idsOf := func(s liveSum) map[int]bool {
		m := map[int]bool{}
		for _, i := range s.NowIds {
			m[i] = true
		}
		return m
	}
	if !idsOf(r[2])[r[1].NowIds[0]] || !idsOf(r[2])[r[1].NowIds[1]] || !idsOf(r[3])[r[1].NowIds[0]] {
		t.Error("the rows an agent keeps stay the same elements when another agent comes or goes")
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

// FIX-3041-2 (#3058): an answer that changes nothing in a row writes nothing in it; the face of a row is kept while the agent is; two steps that look alike are two rows.
func TestAnAnswerThatChangesNothingWritesNothingInTheRowsAndKeepsTheirFaces(t *testing.T) {
	a := mapAgent("api", "hopper", "working", mapAg{"face": "/faces/hopper.svg", "current": mapAg{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z"}, "steps": []any{mapAg{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z", "thread": "main"}}})
	k := mapAgent("api", "kindi", "idle", mapAg{"waiting": true, "letter": "K"})
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a, k)}, map[string]any{"render": liveModel(a, k)}, map[string]any{"render": liveModel(a, k)}}})
	if r[1].RowWrites != r[0].RowWrites || r[2].RowWrites != r[0].RowWrites {
		t.Errorf("the same answer wrote into the rows again: %d, %d, %d", r[0].RowWrites, r[1].RowWrites, r[2].RowWrites)
	}
	if len(r[0].FaceIds) != 2 || r[0].FaceIds[0] != r[1].FaceIds[0] || r[0].FaceIds[1] != r[1].FaceIds[1] {
		t.Errorf("the faces were replaced: %v then %v", r[0].FaceIds, r[1].FaceIds)
	}
}

func TestTwoStepsThatLookAlikeAreTwoRows(t *testing.T) {
	st := mapAg{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z", "thread": "main"}
	a := mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z"}, "steps": []any{st, st}})
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a)}}})
	if len(r[0].FeedIds) != 2 || r[0].FeedIds[0] == r[0].FeedIds[1] {
		t.Errorf("two steps of one second are one row: %v", r[0].FeedIds)
	}
}

// FIX-3041-3 (#3065, B's P2-1): the rows that left the list are taken out BEFORE the rest are placed, so a row that stays is never taken out and put back (a browser drops the focus of an element that is):
// a front row that leaves moves none of the rest, a row that is new at the top moves none of the others, and one that is new at the end moves none.
func TestARowThatLeavesOrComesNeverMovesTheRowsThatStay(t *testing.T) {
	ag := func(n string) mapAg {
		return mapAgent("api", n, "working", mapAg{"current": mapAg{"kind": "think", "at": "2026-12-31T11:59:58Z"}})
	}
	a, b, c, d, n := ag("arf"), ag("biruni"), ag("curie"), ag("darwin"), ag("noether")
	steps := []any{
		map[string]any{"render": liveModel(a, b, c, d)},    // 0: four rows
		map[string]any{"render": liveModel(b, c, d)},       // 1: the front one leaves
		map[string]any{"render": liveModel(n, b, c, d)},    // 2: a new one at the top
		map[string]any{"render": liveModel(n, b, c, d, a)}, // 3: a new one at the end
		map[string]any{"render": liveModel(n, c, d, a)},    // 4: one in the middle leaves
		map[string]any{"render": liveModel(c, d, a, n)},    // 5: the order changes: moves are allowed here
	}
	r := runLive(t, map[string]any{"steps": steps})
	moves := func(i int) int { return r[i].NowMv - r[i-1].NowMv }
	if moves(1) != 0 {
		t.Errorf("a front row left and %d rows were taken out and put back", moves(1))
	}
	if moves(2) != 1 {
		t.Errorf("a new row at the top: %d placements, want exactly its own", moves(2))
	}
	if moves(3) != 1 {
		t.Errorf("a new row at the end: %d placements, want exactly its own", moves(3))
	}
	if moves(4) != 0 {
		t.Errorf("a row in the middle left and %d rows were taken out and put back", moves(4))
	}
	if r[5].NowKids != 4 || len(r[5].NowIds) != 4 {
		t.Errorf("rows after a new order: %d", r[5].NowKids)
	}
	// the elements that stay are the same ones all the way
	if r[1].NowIds[0] != r[0].NowIds[1] || r[1].NowIds[2] != r[0].NowIds[3] {
		t.Errorf("the rows that stay are not the same elements: %v then %v", r[0].NowIds, r[1].NowIds)
	}
	if r[0].NowKids != 4 || r[1].NowKids != 3 || r[2].NowKids != 4 || r[3].NowKids != 5 || r[4].NowKids != 4 {
		t.Errorf("the number of rows: %d %d %d %d %d", r[0].NowKids, r[1].NowKids, r[2].NowKids, r[3].NowKids, r[4].NowKids)
	}
}

// FIX-3041-3 (#3065): a row that left is gone, not kept for a later answer: one that comes back is a new element and the script holds no record of what has left.
func TestARowThatLeftIsGoneAndOneThatComesBackIsANewElement(t *testing.T) {
	ag := func(n string) mapAg {
		return mapAgent("api", n, "working", mapAg{"current": mapAg{"kind": "think", "at": "2026-12-31T11:59:58Z"}})
	}
	a, b := ag("arf"), ag("biruni")
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a, b)}, map[string]any{"render": liveModel(b)}, map[string]any{"render": liveModel(a, b)}}})
	if len(r[0].NowIds) != 2 || len(r[1].NowIds) != 1 || len(r[2].NowIds) != 2 {
		t.Fatalf("rows %v %v %v", r[0].NowIds, r[1].NowIds, r[2].NowIds)
	}
	if r[2].NowIds[0] == r[0].NowIds[0] {
		t.Error("the row that left came back as the same element: a record of it was kept")
	}
	if r[2].NowIds[1] != r[0].NowIds[1] || r[1].NowIds[0] != r[0].NowIds[1] {
		t.Error("the row that never left changed element")
	}
}
