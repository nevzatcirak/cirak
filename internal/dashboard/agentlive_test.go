package dashboard

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/i18n"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// LIVE-3 (#3003, D245): the agent's own live map stands on its page, under the job and above what it did; tool, model and machine stand under the job (README of docs/design/console-v4/live).

func agentLiveBoard(model string) *stepsSource {
	b := steps.NewBoard()
	k := steps.AgentKey(fit2WS, "kindi")
	b.Begin(k, v2Now.Add(-time.Minute))
	if model != "" {
		b.SetModel(k, model)
	}
	b.Add(k, "", steps.Read, "main.go", false, v2Now.Add(-30*time.Second))
	return &stepsSource{board: b}
}

func TestTheAgentsOwnLiveMapStandsUnderItsJobAboveWhatItDid(t *testing.T) {
	b := fit2Get(t, fit2Source(wideModel()), wideProjects(), Options{Live: agentLiveBoard(""), LiveMachine: "box-1"}, "/projects/login-keycloak/main/kindi")
	wantAll(t, "the agent's page", b,
		`<section id="agent-live" class="live agent-live" aria-label="Live map of Kindi" data-href="/projects/login-keycloak/main/kindi" hidden>`,
		`<svg id="al-svg" viewBox="-30 -36 420 418" role="group"`,
		`<script type="application/json" id="live-words">`,
		`<p id="al-now"></p><p id="al-red" class="label live-bad" hidden></p>`,
		`<link rel="stylesheet" href="/dashboard-live.css">`)
	wantNone(t, "the page of one line", b, `id="al-feed"`, `id="al-count"`, `id="al-latest"`, ">Latest<") // V6-2b: under the map nothing but the step of now; the steps are under it
	order := []string{`<header class="agent-head">`, `Its job, from Chat`, `id="agent-live"`, `id="asteps"`, `<aside class="ag2-aside"`, `class="ag2-earlier"`}
	last := -1
	for _, o := range order {
		i := strings.Index(b, o)
		if i < 0 || i < last {
			t.Errorf("%q is not in its place (at %d, after %d)", o, i, last)
		}
		last = i
	}
	core, live, own := strings.Index(b, `<script src="/dashboard.js">`), strings.Index(b, `<script src="/`+scriptLive+`">`), strings.Index(b, `<script src="/`+scriptAgentLive+`">`)
	if core < 0 || live < core || own < live {
		t.Errorf("the scripts load as core, LIVE-2's drawing, then the agent's map: %d %d %d", core, live, own)
	}
	if strings.Count(b, `id="live-words"`) != 1 || strings.Count(b, `id="agent-live"`) != 1 {
		t.Error("one live section, one set of words")
	}
	css, err := os.ReadFile("assets/dashboard-live.css")
	if err != nil {
		t.Fatal(err)
	}
	wantAll(t, "the live rules", string(css), `@media(max-width:62.4375rem){.agent-live svg{max-height:45vh}}`) // a phone is the one column under AGENT-WIDE's 62.5rem
	// the Changes tab is another page: no map there
	tab := fit2Get(t, fit2Source(fit2Model()), fit3Model(fit3Ask("pending")), Options{Live: agentLiveBoard(""), LiveMachine: "box-1"}, "/projects/login-keycloak/main/kindi?tab=changes")
	if !strings.Contains(tab, `<h1 id="h-main" class="agent-big">`) {
		t.Fatal("not the Changes tab")
	}
	for _, s := range []string{`id="agent-live"`, scriptAgentLive, "/dashboard-live.css", `id="live-words"`} {
		if strings.Contains(tab, s) {
			t.Errorf("the Changes tab carries %q", s)
		}
	}
}

// LAYOUT-5 (#3145, D254): tool, model and machine are rows of the facts at the end (no line above the map); one that is not known has no row.
func TestToolModelAndMachineAreRowsOfTheFactsAndAnUnknownModelIsAbsent(t *testing.T) {
	for _, c := range []struct {
		name string
		o    Options
		want []string
		not  []string
	}{
		{"all known", Options{Live: agentLiveBoard("claude-sonnet-4-5-20250929"), LiveMachine: "box-1"}, []string{`<dt>Tool</dt><dd>Claude Code</dd>`, `<dt>Model</dt><dd>Sonnet 4.5</dd>`, `<dt>Machine</dt><dd>box-1</dd>`}, nil},
		{"the run named no model", Options{Live: agentLiveBoard(""), LiveMachine: "box-1"}, []string{`<dt>Tool</dt><dd>Claude Code</dd>`, `<dt>Machine</dt><dd>box-1</dd>`}, []string{"<dt>Model</dt>"}},
		{"no live source, no machine", Options{}, []string{`<dt>Tool</dt><dd>Claude Code</dd>`}, []string{"<dt>Model</dt>", "<dt>Machine</dt>"}},
	} {
		b := fit2Get(t, fit2Source(wideModel()), wideProjects(), c.o, "/projects/login-keycloak/main/kindi")
		for _, w := range c.want {
			if !strings.Contains(b, w) {
				t.Errorf("%s: lacks %s", c.name, w)
			}
		}
		for _, w := range c.not {
			if strings.Contains(b, w) {
				t.Errorf("%s: has %s", c.name, w)
			}
		}
		for _, w := range []string{"agent-tools", `class="agent-in"`} {
			if strings.Contains(b, w) {
				t.Errorf("%s: the line above the map (%s) is still there", c.name, w)
			}
		}
		if n := strings.Count(b, "<dt>Project</dt>") + strings.Count(b, "<dt>Workspace</dt>") + strings.Count(b, "<dt>Branch</dt>"); n < 2 {
			t.Errorf("%s: project, workspace and branch are rows of the facts", c.name)
		}
	}
}

// ---- the agent's own map, with node: dashboard-live.js (the drawing) then dashboard-agent-live.js in one page -------------------------------------------------------------------------------

const agentLiveHarness = `
const fs = require('fs'); const cfg = JSON.parse(process.argv[2]);
let seq = 0, rafs = [], timers = [], polls = [];
class E {
  constructor(tag) { this.tag = tag; this.at = {}; this.kids = []; this.parent = null; this._t = ''; this.ls = {}; this.hidden = false; this.id_ = ++seq; this.className = ''; this.namespaceURI = 'svgns'; }
  setAttribute(k, v) { this.at[k] = String(v); } getAttribute(k) { return k in this.at ? this.at[k] : null; }
  appendChild(c) { if (c.parent) c.parent.kids = c.parent.kids.filter(x => x !== c); c.parent = this; this.kids.push(c); return c; } removeChild(c) { this.kids = this.kids.filter(x => x !== c); c.parent = null; return c; }
  insertBefore(c, ref) { if (c.parent) c.parent.kids = c.parent.kids.filter(x => x !== c); c.parent = this; const i = ref ? this.kids.indexOf(ref) : -1; if (i < 0) this.kids.push(c); else this.kids.splice(i, 0, c); return c; }
  get children() { return this.kids; } get parentNode() { return this.parent; } get firstChild() { return this.kids[0] || null; } get lastChild() { return this.kids[this.kids.length - 1] || null; }
  set textContent(v) { this.kids = []; this._t = String(v); } get textContent() { return this.kids.length ? this.kids.map(k => k.textContent).join('') : this._t; }
  addEventListener(t, f) { (this.ls[t] = this.ls[t] || []).push(f); }
  walk(f) { f(this); this.kids.forEach(k => k.walk(f)); }
}
const ids = {};
for (const id of ['agent-live', 'al-svg', 'al-map', 'al-now', 'al-count', 'al-red', 'al-latest', 'al-feed', 'live-words']) { ids[id] = new E(id === 'al-svg' ? 'svg' : 'x'); }
ids['agent-live'].setAttribute('data-href', '/projects/api/main/hopper'); ids['agent-live'].hidden = true;
if (cfg.list) { ids['as-list'] = new E('ol'); ids['as-list'].getBoundingClientRect = () => ({ top: listTop }); ids['as-list'].scrollIntoView = () => { scrolledTo++; }; ids['as-list'].setAttribute('data-newest', cfg.list.newest); cfg.list.rows.forEach(r => { const li = new E('li'); if (r !== 'heading') li.setAttribute('data-st', r.st || r); if (r.key) li.setAttribute('data-key', r.key); if (r.at) { const tm = new E('time'); tm.setAttribute('datetime', r.at); li.appendChild(tm); } if (r === 'heading') li.className = 'as-day'; ids['as-list'].appendChild(li); });
  ids['as-list'].setAttribute('data-yday', 'Yesterday'); if (cfg.tz) process.env.TZ = cfg.tz;
  ids['as-new'] = new E('button'); ids['as-new'].hidden = true; ids['as-new'].setAttribute('data-new', '{0} new steps'); ids['as-new'].setAttribute('data-new1', '1 new step'); }
ids['live-words'].textContent = JSON.stringify(cfg.words);
const locales = []; const oldLT = Date.prototype.toLocaleTimeString; Date.prototype.toLocaleTimeString = function (l, o) { locales.push(l); return oldLT.call(this, l, o); };
const docLs = {}; const document = { documentElement: { lang: cfg.lang || 'en' }, getElementById: id => ids[id] || null, createElementNS: (ns, tag) => { const e = new E(tag); e.ns = ns; return e; }, hidden: false, addEventListener(t, f) { (docLs[t] = docLs[t] || []).push(f); } };
const D = { el(tag, text, cls) { const e = new E(tag); if (cls) e.className = cls; if (text !== undefined && text !== null) e.textContent = text; return e; }, rel: iso => 'ago:' + iso.slice(11, 19), poll(c) { polls.push(c); } };
let listTop = 2000, scrolledTo = 0; const window = { innerHeight: 800, cirakDash: D, localStorage: { getItem() { throw new Error('the agent page keeps no choice'); } }, matchMedia: () => ({ matches: !!cfg.still }), requestAnimationFrame: f => { rafs.push(f); return rafs.length; } };
for (const f of ['assets/dashboard-live.js', 'assets/dashboard-agent-live.js']) { const RD = Date; const FD = function (...a) { return a.length ? new RD(...a) : new RD(Date.parse(cfg.now || '2026-12-31T12:00:00Z')); }; FD.prototype = RD.prototype; FD.now = () => Date.parse(cfg.now || '2026-12-31T12:00:00Z'); FD.parse = RD.parse; FD.UTC = RD.UTC;
  new Function('window', 'document', 'setTimeout', 'Date', fs.readFileSync(f, 'utf8'))(window, document, (f, ms) => { timers.push({ f, ms }); return timers.length; }, FD); }
function summary() {
  const svg = ids['al-svg'], out = { frozen: Object.isFrozen(window.cirakLive), red: ids['al-red'].textContent, redHidden: ids['al-red'].hidden, rootHidden: ids['agent-live'].hidden, mapHidden: ids['al-map'].hidden, nowHidden: ids['al-now'].hidden, latestHidden: ids['al-latest'].hidden, now: ids['al-now'].textContent, count: ids['al-count'].textContent,
    poll: polls.length ? polls[polls.length - 1].base : 0, pollNow: polls.length ? !!polls[polls.length - 1].now : null, polls: polls.length, rafs: rafs.length, stations: [], dots: [], nets: 0, ring: null, bang: '', feed: [], ns: '' };
  svg.walk(e => {
    if (e.tag === 'text' && e.at['font-size'] === '14.5') out.stations.push({ name: e.textContent, x: +e.at.x, y: +e.at.y });
    if (e.tag === 'circle' && e.at.r === '22') out.stations[out.stations.length] = out.stations[out.stations.length] || {};
    if (e.tag === 'g' && e.at.transform && e.at.transform.indexOf('translate') === 0 && e.at.transform.indexOf('scale(1.2)') < 0 && e.kids.length) { const m = /translate\(([-\d.]+) ([-\d.]+)\) scale\(([-\d.]+)\)/.exec(e.at.transform); out.dots.push({ x: +m[1], y: +m[2], scale: +m[3], bad: e.kids[0].at.fill === 'var(--error)' }); }
    if (e.tag === 'path' && e.at['stroke-width'] === '3' && e.at.d) out.nets++;
    if (e.tag === 'circle' && e.at.r === '45') out.ring = { vis: e.at.visibility, stroke: e.at.stroke, turn: e.at.transform || '' };
    if (e.tag === 'text' && e.at['font-size'] === '15') out.bang = e.textContent;
    if (e.ns) out.ns = e.ns;
  });
  out.stations = out.stations.filter(s => s.name !== undefined);
  out.counts = []; svg.walk(e => { if (e.tag === 'text' && e.at['font-size'] === '13.5') out.counts.push(e.textContent); });
  out.rings = []; svg.walk(e => { if (e.tag === 'circle' && e.at.r === '26') out.rings.push(e.at.visibility); });
  out.lines = []; svg.walk(e => { if (e.tag === 'line') out.lines.push(e.at.stroke); });
  ids['al-feed'].kids.forEach(li => out.feed.push({ text: li.textContent, bad: li.className === 'live-bad', id: li.id_ }));
  if (ids['as-list']) { out.locales = locales.slice(); out.rows = ids['as-list'].kids.map(li => ({ st: li.getAttribute('data-st'), hidden: li.hidden, text: li.textContent, cls: li.className })); out.scrolled = scrolledTo; out.newHidden = ids['as-new'].hidden; out.newText = ids['as-new'].textContent; }
  return out;
}
const results = [];
for (const step of cfg.steps) {
  if (step.render !== undefined) { polls[polls.length - 1].render(step.render); }
  if (step.top !== undefined) { listTop = step.top; }
  if (step.station !== undefined) { let i = -1; ids['al-svg'].walk(e => { if (e.tag === 'circle' && e.at.r === '22') { i++; if (i === step.station) for (const f of e.ls.click || []) f(); } }); }
  if (step.click !== undefined) { for (const f of ids[step.click].ls.click || []) f(); }
  if (step.hide !== undefined) { document.hidden = step.hide; if (!step.hide) { for (const f of docLs.visibilitychange || []) f(); } }
  if (step.frame !== undefined) { const f = rafs.shift(); if (f) f(step.frame); }
  results.push(summary());
}
console.log(JSON.stringify(results));
`

type agentLiveSum struct {
	RootHidden, MapHidden, NowHidden, LatestHidden bool
	Frozen, RedHidden                              bool
	Now, Count, Bang, Ns, Red                      string
	Poll, Polls, Rafs, Nets                        int
	PollNow                                        *bool
	Stations                                       []struct {
		Name string
		X, Y float64
	}
	Dots []struct {
		X, Y, Scale float64
		Bad         bool
	}
	Ring *struct{ Vis, Stroke, Turn string }
	Feed []struct {
		Text string
		Bad  bool
		ID   int
	}
	Counts, Rings, Lines []string
	Rows                 []struct {
		St     string
		Hidden bool
		Text   string
		Cls    string
	}
	Locales   []string
	NewHidden bool
	Scrolled  int
	NewText   string
}

var agentLiveWords = func() map[string]string {
	w := map[string]string{}
	for k, v := range liveWordsOf(i18n.Lang("en")) {
		w[k] = v
	}
	return w
}()

func runAgentLive(t *testing.T, cfg map[string]any) []agentLiveSum {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	cfg["words"] = agentLiveWords
	b := withKinds(cfg)
	h := t.TempDir() + "/h.js"
	if err := os.WriteFile(h, []byte(agentLiveHarness), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("node", h, string(b)).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var r []agentLiveSum
	if err := json.Unmarshal(out, &r); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return r
}

// hopperLive is the agent of the page (and another agent, whose facts never reach this page)
func hopperLive(over map[string]any) map[string]any {
	a := map[string]any{"project": "api", "workspace": "main", "agent": "hopper", "href": "/projects/api/main/hopper", "state": "working", "tool": "claudecode", "face": "/faces/hopper.svg",
		"current": map[string]any{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z"}, "since": "2026-12-31T11:59:58Z",
		"counts": map[string]int{"read": 3, "write": 1, "test": 2, "command": 0},
		"steps":  []any{map[string]any{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z"}, map[string]any{"kind": "test", "failed": true, "at": "2026-12-31T11:59:30Z"}}}
	for k, v := range over {
		if v == nil {
			delete(a, k)
		} else {
			a[k] = v
		}
	}
	other := map[string]any{"project": "api", "workspace": "main", "agent": "kindi", "href": "/projects/api/main/kindi", "state": "working", "counts": map[string]int{"git": 7}, "steps": []any{map[string]any{"kind": "git", "at": "2026-12-31T11:59:59Z"}}}
	return map[string]any{"agents": []any{other, a}}
}

func TestTheAgentsMapHasItsStationsAroundItAndTheStepMovesOnTheLineOfItsStation(t *testing.T) {
	r := runAgentLive(t, map[string]any{"steps": []any{map[string]any{"render": hopperLive(nil)}, map[string]any{"frame": 100}, map[string]any{"frame": 600}}})
	s := r[0]
	if s.RootHidden || s.MapHidden || s.NowHidden || s.LatestHidden {
		t.Fatalf("a working agent's map is shown: %+v", s)
	}
	if !s.Frozen {
		t.Error("LIVE-NITS (#3100 item 1, D251): window.cirakLive is frozen")
	}
	if s.Ns != "svgns" {
		t.Errorf("the shapes are made in the namespace of the page's map: %q", s.Ns)
	}
	var names []string
	for _, st := range s.Stations {
		names = append(names, st.Name)
	}
	if got := strings.Join(names, ","); got != "You,Thinking,Files,Commands,Tests,GitHub,Internet,Helpers" {
		t.Errorf("the stations: %s", got)
	}
	if got := strings.Join(s.Counts, ","); got != ",,4,,2,,," {
		t.Errorf("a station counts its steps of this run (files: read and written), an empty one says nothing: %s", got)
	}
	if s.Count != "This run: Files 4, Tests 2" || s.Now != "reads main.go · ago:11:59:58" {
		t.Errorf("the words: %q / %q", s.Count, s.Now)
	}
	if len(s.Feed) != 2 || s.Feed[0].Text != "ago:11:59:58 read main.go" || !s.Feed[1].Bad || s.Feed[1].Text != "ago:11:59:30 tests failed" {
		t.Errorf("Latest: %+v", s.Feed)
	}
	if strings.Contains(s.Count+s.Now, "GitHub 7") || strings.Join(s.Counts, "") == "7" {
		t.Error("another agent's facts are on this page")
	}
	// the step of reading is on the line of the files station (at 90°, at the right of the agent), the line and the station in the colour of the step, and it comes TO the agent
	a, b := r[1].Dots, r[2].Dots
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("one moving shape: %+v %+v", a, b)
	}
	if a[0].Y < 171 || a[0].Y > 173 || a[0].X <= 180+46 || a[0].X >= 180+140 {
		t.Errorf("the shape is not on the line of Files: %+v", a[0])
	}
	if !(b[0].X < a[0].X) {
		t.Errorf("a read comes to the agent in the middle: %v then %v", a[0].X, b[0].X)
	}
	if got := strings.Join(r[0].Lines, ","); got != "var(--hairline),var(--hairline),var(--primary),var(--hairline),var(--hairline),var(--hairline),var(--hairline),var(--hairline)" {
		t.Errorf("the line of the step: %s", got)
	}
	if r[1].Ring == nil || r[1].Ring.Vis != "visible" || r[1].Ring.Stroke != "var(--primary)" || !strings.HasPrefix(r[1].Ring.Turn, "rotate(") || !strings.HasSuffix(r[1].Ring.Turn, " 180.0 172.0)") {
		t.Errorf("the ring turns about the agent: %+v", r[1].Ring)
	}
	// a step that goes out (writing) leaves the agent
	w := runAgentLive(t, map[string]any{"steps": []any{map[string]any{"render": hopperLive(map[string]any{"current": map[string]any{"kind": "write", "name": "x.go", "at": "2026-12-31T11:59:58Z"}})}, map[string]any{"frame": 100}, map[string]any{"frame": 600}}})
	if len(w[1].Dots) != 1 || len(w[2].Dots) != 1 || !(w[2].Dots[0].X > w[1].Dots[0].X) {
		t.Errorf("a write goes out from the agent: %+v %+v", w[1].Dots, w[2].Dots)
	}
}

func TestAFailedTestIsRedCrossesAndTheTestsStationStaysRedUntilTestsPass(t *testing.T) {
	failed := map[string]any{"kind": "test", "failed": true, "at": "2026-12-31T11:59:58Z"}
	r := runAgentLive(t, map[string]any{"steps": []any{
		map[string]any{"render": hopperLive(map[string]any{"current": failed, "tests_failed": true})}, map[string]any{"frame": 100},
		map[string]any{"render": hopperLive(map[string]any{"tests_failed": true})},
		map[string]any{"render": hopperLive(nil)}}})
	if len(r[1].Dots) != 1 || !r[1].Dots[0].Bad {
		t.Errorf("a failed test moves as red crosses: %+v", r[1].Dots)
	}
	for i, want := range []string{"visible", "visible", "visible", "hidden"} {
		var red []string
		for _, v := range r[i].Rings {
			if v == "visible" {
				red = append(red, v)
			}
		}
		if (want == "visible") != (len(red) == 1) || len(r[i].Rings) != 8 {
			t.Errorf("step %d: the red ring of the tests station: %v", i, r[i].Rings)
		}
		if i < 4 && r[i].Rings[4] != want {
			t.Errorf("step %d: the red ring is the tests station's: %v", i, r[i].Rings)
		}
	}
	// LIVE-NITS (#3100 item 3): the red is said in words too, on a line of its own, never run into the counters
	if r[2].RedHidden || r[2].Red != "Tests failed and have not passed since." || strings.Contains(r[2].Count, "failed") || !r[3].RedHidden || r[3].Red != "" {
		t.Errorf("the red in words: %q (hidden %v) / counters %q / after: %q (hidden %v)", r[2].Red, r[2].RedHidden, r[2].Count, r[3].Red, r[3].RedHidden)
	}
}

func TestAfterTheRunOnlyItsCountersStandInOneLineAndAWaitingAgentIsYellow(t *testing.T) {
	end := map[string]any{"kind": "finished", "at": "2026-12-31T11:59:59Z"}
	r := runAgentLive(t, map[string]any{"steps": []any{
		map[string]any{"render": hopperLive(map[string]any{"state": "idle", "current": nil, "since": nil, "end": end})},
		map[string]any{"render": hopperLive(map[string]any{"state": "idle", "current": nil, "since": nil, "end": end, "tests_failed": true})},
		map[string]any{"render": hopperLive(map[string]any{"state": "idle", "current": nil, "since": nil, "counts": map[string]int{}, "steps": []any{}})},
		map[string]any{"render": hopperLive(map[string]any{"state": "idle", "current": nil, "waiting": true})},
		map[string]any{"render": hopperLive(map[string]any{"href": "/projects/api/main/else"})}}})
	if s := r[0]; s.RootHidden || !s.MapHidden || !s.NowHidden || !s.LatestHidden || s.Count != "Last run: Finished · Files 4, Tests 2" {
		t.Errorf("after the run: %+v", s)
	}
	if r[1].Count != "Last run: Finished · Files 4, Tests 2" || r[1].RedHidden || r[1].Red != "Tests failed and have not passed since." {
		t.Errorf("%q / %q", r[1].Count, r[1].Red)
	}
	if !r[2].RootHidden {
		t.Errorf("an agent that never ran has no live section: %+v", r[2])
	}
	if s := r[3]; s.RootHidden || s.MapHidden || s.Ring == nil || s.Ring.Vis != "visible" || s.Ring.Stroke != "var(--attention)" || s.Bang != "!" || s.Now != "Waiting for you" || len(s.Dots) != 0 {
		t.Errorf("who waits is yellow with !, and nothing moves: %+v", s)
	}
	if !r[4].RootHidden {
		t.Error("the answer without this agent hides the section")
	}
}

func TestTheAgentsMapAsksAtOnceThenAtItsPaceAndStandsStillForReducedMotion(t *testing.T) {
	r := runAgentLive(t, map[string]any{"steps": []any{map[string]any{}, map[string]any{"render": hopperLive(nil)}, map[string]any{"render": hopperLive(map[string]any{"state": "idle", "current": nil})}}})
	if r[0].PollNow == nil || !*r[0].PollNow || r[0].Poll != 30000 {
		t.Errorf("the first question goes out at once: %+v", r[0])
	}
	if r[1].Poll != 2000 || r[1].PollNow == nil || *r[1].PollNow || r[2].Poll != 30000 || *r[2].PollNow {
		t.Errorf("then every 2 s while it works, 30 s otherwise, never at once again: %v %v %v %v", r[1].Poll, *r[1].PollNow, r[2].Poll, *r[2].PollNow)
	}
	s := runAgentLive(t, map[string]any{"still": true, "steps": []any{map[string]any{"render": hopperLive(nil)}}})[0]
	if s.Rafs != 0 || len(s.Dots) != 1 || s.Dots[0].Scale != 1.1 || s.Ring == nil || s.Ring.Vis != "hidden" {
		t.Errorf("reduced motion: one still shape, no ring turning, no frames: %+v", s)
	}
}

// LIVE-NITS (#3100 item 5, D's surviving mutant of #3094): a hidden page draws nothing and asks for no frame; shown again, it moves again.
func TestAHiddenPageDrawsNothingAndMovesAgainWhenShown(t *testing.T) {
	r := runAgentLive(t, map[string]any{"steps": []any{map[string]any{"render": hopperLive(nil)}, map[string]any{"hide": true, "frame": 100}, map[string]any{"hide": false}, map[string]any{"frame": 200}}})
	if r[0].Rafs != 1 {
		t.Fatalf("a working agent moves: %d frames asked", r[0].Rafs)
	}
	if r[1].Rafs != 0 {
		t.Errorf("hidden: the last frame asks for no next one (%d)", r[1].Rafs)
	}
	if r[2].Rafs != 1 || r[3].Rafs != 1 {
		t.Errorf("shown again: it moves again (%d, then %d)", r[2].Rafs, r[3].Rafs)
	}
}

// LIVE-NITS (#3100 item 4): an agent whose session waits for a permission says "Waiting for you" under its name and in the list at the left, as the map does: one source (the sessions that
// wait), one word.
func TestAnAgentThatWaitsSaysSoUnderItsNameInTheListAndOnTheMap(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	page := func(state string, archived bool, tr bool) string {
		pm := wideProjects()
		pm.Rows[0].Workspaces[0].Agents[0].Session = id // kindi, working
		s := fit2Session(id, "/srv/state/"+fit2WS+"/work/kindi", v2Now)
		s.State, s.Archived = state, archived
		h := NewHandlerOptions(fit2Source(wideModel(), s), nil, Options{Projects: fakeProjectPages{m: pm}, Now: func() time.Time { return v2Now }})
		if tr {
			return turkishGet(t, h, "/projects/login-keycloak/main/kindi")
		}
		_, b, _ := getBody(t, h, "/projects/login-keycloak/main/kindi")
		return b
	}
	line := func(b string) string { // kindi's line in the list at the left
		i := strings.Index(b, `href="/projects/login-keycloak/main/kindi" aria-current="page">`)
		if i < 0 {
			return ""
		}
		j := strings.Index(b[i:], `<span class="anav-l">`)
		k := strings.Index(b[i+j:], `</span>`)
		return b[i+j+len(`<span class="anav-l">`) : i+j+k]
	}
	for _, st := range []string{"waiting_for_permission", "waiting_for_input"} {
		b := page(st, false, false)
		if !strings.Contains(b, `<p class="agent-state">Waiting for you`) || line(b) != "Waiting for you" {
			t.Errorf("%s: under the name / in the list: %q", st, line(b))
		}
	}
	if b := page("waiting_for_permission", false, true); !strings.Contains(b, `<p class="agent-state">Sizi bekliyor`) || line(b) != "Sizi bekliyor" {
		t.Errorf("Turkish: %q", line(b))
	}
	for name, b := range map[string]string{"running": page("running", false, false), "archived": page("waiting_for_permission", true, false)} {
		if strings.Contains(b, `<p class="agent-state">Waiting for you`) || !strings.HasPrefix(line(b), "Working") {
			t.Errorf("%s: it works, it does not wait: %q", name, line(b))
		}
	}
	for _, lang := range []i18n.Lang{"en", "tr"} {
		if w := liveWordsOf(lang); w["state.waiting"] == "" || w["state.waiting"] != lang.T("state.waiting") {
			t.Errorf("%s: the map's word for who waits is the page's: %q", lang, w["state.waiting"])
		}
	}
}

// V6-2 (#3180), V6-2b (#3225): a station of the map filters the list of steps under it; the steps of the live answer that the list has not come on top while the list is out of the reader's sight, and wait
// behind "N new steps" while it is in sight, so nothing moves under the reader; the button brings the reader to the list; a step of the same second and kind as one the list has is that one; the list stays at 30.
func TestV62TheMapFiltersTheStepsAndNewStepsWaitWhileTheListIsInSight(t *testing.T) {
	list := map[string]any{"newest": "2026-12-31T11:59:00Z", "rows": []any{"think", "files", "command"}}
	fresh := hopperLive(map[string]any{"steps": []any{
		map[string]any{"kind": "read", "name": "main.go", "at": "2026-12-31T11:59:58Z"},
		map[string]any{"kind": "test", "at": "2026-12-31T11:59:30Z"},
		map[string]any{"kind": "read", "name": "old.go", "at": "2026-12-31T11:58:00Z"}}})
	r := runAgentLive(t, map[string]any{"list": list, "steps": []any{
		map[string]any{"render": hopperLive(map[string]any{"steps": []any{}})},
		map[string]any{"station": 2},
		map[string]any{"station": 2},
		map[string]any{"top": 100}, map[string]any{"render": fresh},
		map[string]any{"click": "as-new"},
		map[string]any{"render": fresh}}})
	hidden := func(s agentLiveSum) string {
		var o []string
		for _, x := range s.Rows {
			if x.Hidden {
				o = append(o, "x")
			} else {
				o = append(o, ".")
			}
		}
		return strings.Join(o, "")
	}
	if got := hidden(r[1]); got != "x.x" {
		t.Errorf("the Files station shows only the steps of files: %q", got)
	}
	if got := hidden(r[2]); got != "..." {
		t.Errorf("the same station again shows them all: %q", got)
	}
	if len(r[4].Rows) != 3 || r[4].NewHidden || r[4].NewText != "2 new steps" {
		t.Errorf("a reader who has the list in sight has nothing moved and is told: %+v", r[4])
	}
	if len(r[5].Rows) != 5 || !r[5].NewHidden || r[5].Rows[0].St != "files" || r[5].Scrolled != 1 {
		t.Errorf("the new steps come on top when asked for, and the reader is taken to the list: %+v", r[5])
	}
	if len(r[6].Rows) != 5 {
		t.Errorf("a step already in the list is not added again: %d", len(r[6].Rows))
	}
	// out of sight: they come at once
	o := runAgentLive(t, map[string]any{"list": list, "steps": []any{map[string]any{"render": fresh}}})
	if len(o[0].Rows) != 5 || !o[0].NewHidden {
		t.Errorf("a list out of sight takes the new steps at once: %+v", o[0])
	}
	// the same second and station as a step of the list is that step (B's P3-4 of #3215); another of the same second is new
	same := map[string]any{"newest": "2026-12-31T11:59:58Z", "rows": []any{map[string]any{"st": "files", "key": "1798718398000|files"}}}
	dup := runAgentLive(t, map[string]any{"list": same, "steps": []any{map[string]any{"render": hopperLive(map[string]any{"steps": []any{
		map[string]any{"kind": "read", "at": "2026-12-31T11:59:58Z"}, map[string]any{"kind": "write", "at": "2026-12-31T11:59:58Z"}}})}}})
	if len(dup[0].Rows) != 2 {
		t.Errorf("the step of the list is not doubled and the other of its second is not lost: %d", len(dup[0].Rows))
	}
	// the list stays at 30
	var many []any
	for i := 0; i < 29; i++ {
		many = append(many, "files")
	}
	cap := runAgentLive(t, map[string]any{"list": map[string]any{"newest": "2026-12-31T11:59:00Z", "rows": many}, "steps": []any{map[string]any{"render": fresh}}})
	if len(cap[0].Rows) != 30 {
		t.Errorf("the list holds 30: %d", len(cap[0].Rows))
	}
	// a day heading with no step under it goes (V6-2c): 28 steps and a heading, two new steps are 30 steps, and the heading is the list's last
	var head []any
	for i := 0; i < 28; i++ {
		head = append(head, "files")
	}
	head = append(head, "heading")
	h := runAgentLive(t, map[string]any{"list": map[string]any{"newest": "2026-12-31T11:59:00Z", "rows": head}, "steps": []any{map[string]any{"render": fresh}}})
	if len(h[0].Rows) != 30 {
		t.Errorf("an empty day heading stays at the end of the list: %d rows", len(h[0].Rows))
	}
}
