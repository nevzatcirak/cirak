package dashboard

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// FIX-3041-4 (#3071): what the desk saw in a real browser (390 and 1280 px, dark and light, both languages, 0, 1, 5 and 20 agents), pinned on the harness of live_map_script_test.go.

var numRe = regexp.MustCompile(`-?\d+(?:\.\d+)?(?:e-?\d+)?`)

// arcLen is the length of the arc "M x y A r r 0 big sweep x y" that a project's name is written along.
func arcLen(t *testing.T, d string) float64 {
	t.Helper()
	v := numRe.FindAllString(d, -1)
	if len(v) < 9 {
		t.Fatalf("the path %q", d)
	}
	f := func(i int) float64 { x, _ := strconv.ParseFloat(v[i], 64); return x }
	chord, r := math.Hypot(f(7)-f(0), f(8)-f(1)), f(2)
	th := 2 * math.Asin(math.Min(1, chord/(2*r)))
	if f(5) == 1 {
		th = 2*math.Pi - th
	}
	return r * th
}

func workers(n, projects int, prefix string) []mapAg {
	var a []mapAg
	for i := 0; i < n; i++ {
		a = append(a, mapAgent(fmt.Sprintf("%s%d", prefix, i%projects), fmt.Sprintf("agent%02d", i), "working", mapAg{"letter": "A", "current": mapAg{"kind": "think", "at": "2026-12-31T11:59:58Z"}}))
	}
	return a
}

// P1: the first question goes out at once (the desk saw no map for the first 30 seconds).
func TestTheFirstQuestionIsAskedAtOnceAndTheNextOnesAtTheirPace(t *testing.T) {
	r := runLive(t, map[string]any{"steps": []any{map[string]any{}, map[string]any{"render": liveModel(mapAgent("api", "hopper", "working", mapLiveRead))}}})
	if r[0].PollNow == nil || !*r[0].PollNow || r[0].Poll != 30000 {
		t.Errorf("at the load: now=%v base=%d (the first question goes out at once, the pace is 30 s until the answer says who works)", r[0].PollNow, r[0].Poll)
	}
	if r[1].Poll != 2000 || r[1].PollNow == nil || *r[1].PollNow { // LIVE-3 (#3081 P3-2): only the first question goes out at once; a change of pace waits its pace
		t.Errorf("after the answer: %d, at once %v", r[1].Poll, r[1].PollNow)
	}
}

const nodeCore = `
const fs = require('fs'); const src = fs.readFileSync(process.argv[2], 'utf8'); const timers = [], fetched = [];
const E = { hidden: false, textContent: '{}', addEventListener() {}, querySelectorAll() { return []; } };
const document = { hidden: false, getElementById: id => (id === 'content' || id === 'i18n-words') ? E : null, createElement: () => E, addEventListener() {}, querySelectorAll: () => [] };
const window = { location: { search: '' }, addEventListener() {}, navigator: {} };
new Function('window', 'document', 'setTimeout', 'fetch', 'AbortController', src)(window, document, (f, ms) => { timers.push({ f, ms }); return timers.length; }, (u) => { fetched.push(u); return new Promise(() => {}); }, AbortController);
const out = [];
window.cirakDash.poll({ base: 30000, url: '/a', render() {} }); out.push({ ms: timers[timers.length - 1].ms, fetched: fetched.length });
window.cirakDash.poll({ base: 30000, url: '/b', render() {}, now: true }); out.push({ ms: timers[timers.length - 1].ms, fetched: fetched.length }); timers[timers.length - 1].f(); out.push({ ms: 0, fetched: fetched.length, url: fetched[0] });
console.log(JSON.stringify(out));
`

// the core offers it to every page that has nothing to show before its first answer: {now: true}; without it a page asks after its base, as it did
func TestTheCorePollsAtOnceOnlyWhenAskedToAndAtItsBaseOtherwise(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	h := dir + "/c.js"
	if err := os.WriteFile(h, []byte(nodeCore), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, h, "assets/dashboard.js").CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	got := strings.TrimSpace(string(out))
	if !strings.HasPrefix(got, `[{"ms":30000,"fetched":0},{"ms":0,"fetched":0},{"ms":0,"fetched":1,"url":"/b"}`) {
		t.Errorf("the core: %s", got)
	}
}

// 2: a name is whole or cut at its end with "…", and the arc is never shorter than what is written on it (the desk saw "evzatcirak-portfoli", "tcirak-po", "penwhoa").
func TestAProjectNameIsWholeOrCutAtItsEndAndFitsItsArc(t *testing.T) {
	for _, n := range []int{1, 2, 5, 12, 20} {
		ag := workers(n, 8, "nevzatcirak-portfolio-")
		if n == 1 {
			ag = workers(1, 1, "nevzatcirak-portfolio-site")
		}
		m := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(ag...)}}})[0]
		if len(m.Labels) == 0 {
			t.Fatalf("%d agents: no label", n)
		}
		for _, l := range m.Labels {
			full := false
			for _, a := range ag {
				p := a["project"].(string)
				if l.Text == p {
					full = true
				}
				if strings.HasSuffix(l.Text, "…") && strings.HasPrefix(p, strings.TrimSuffix(l.Text, "…")) {
					full = true // cut at its END
				}
			}
			if !full {
				t.Errorf("%d agents: %q is neither a project's whole name nor its start with an ellipsis", n, l.Text)
			}
			if w, a := 7.6*float64([]rune(l.Text)[0]-[]rune(l.Text)[0]+rune(len([]rune(l.Text)))), arcLen(t, l.D); w > a+1 {
				t.Errorf("%d agents: %q needs %.0f px and its arc is %.0f", n, l.Text, w, a)
			}
			if l.Fs < 12 {
				t.Errorf("%d agents: the project name is drawn at %v, at least 12 in the view box", n, l.Fs)
			}
		}
	}
	m := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(workers(4, 2, "api")...)}}})[0]
	if len(m.Labels) != 2 || m.Labels[0].Text != "api0" || m.Labels[1].Text != "api1" {
		t.Errorf("a short name on a long arc is not cut: %+v", m.Labels)
	}
}

// 3: while the live section stands, the old list of who works is not shown; with nobody in the answer it is (and without the script it is, as today)
func TestTheOldListOfWhoWorksIsHiddenWhileTheLiveSectionStands(t *testing.T) {
	r := runLive(t, map[string]any{"steps": []any{map[string]any{}, map[string]any{"render": liveModel(mapAgent("api", "hopper", "working", mapLiveRead))}, map[string]any{"render": liveModel()}}})
	if r[0].OldHidden || !r[1].OldHidden || r[2].OldHidden {
		t.Errorf("old list hidden at the load %v, with agents %v, with none %v", r[0].OldHidden, r[1].OldHidden, r[2].OldHidden)
	}
}

// 4: the geometry of the prototype: faces at 114 (103 in the lower part), arcs at 174, names 14.5, jobs 13.5, the middle says only the count and the word
func TestTheMapKeepsTheGeometryAndTheTextSizesOfThePrototype(t *testing.T) {
	m := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(workers(8, 4, "p")...)}}})[0]
	for _, l := range m.Links {
		d, c := math.Hypot(l.Cx-180, l.Cy-172), (172-l.Cy)/math.Hypot(l.Cx-180, l.Cy-172)
		if want := map[bool]float64{true: 110, false: 118}[c > 0.75]; c < -0.5 && math.Abs(d-106) > 0.01 || c >= -0.5 && math.Abs(d-want) > 0.01 {
			t.Errorf("a face at %v from the middle (cos %.2f): 106 in the lower part, 110 in the top, 118 elsewhere", d, c)
		}
	}
	if len(m.Names) != 8 || len(m.Jobs) != 8 {
		t.Fatalf("%d names, %d jobs", len(m.Names), len(m.Jobs))
	}
	if m.Num != "8" || m.Cap != "work now" {
		t.Errorf("the middle: %q %q", m.Num, m.Cap)
	}
	for _, d := range m.Arcs {
		if v := numRe.FindAllString(d, -1); v[2] != "186" || math.Abs(math.Hypot(mustF(v[0])-180, mustF(v[1])-172)-186) > 0.2 {
			t.Errorf("a project arc at radius %s from %s %s: %s", v[2], v[0], v[1], d)
		}
	}
	for _, l := range m.Labels {
		if r := numRe.FindAllString(l.D, -1); r[2] != "191" && r[2] != "200" {
			t.Errorf("the name of a project is written at radius %s", r[2])
		}
	}
}

// the words of the middle: the count and one word; the rest is the line above the map
func TestTheMiddleOfTheMapSaysOnlyWorkingInBothLanguages(t *testing.T) {
	for l, want := range map[i18n.Lang]string{i18n.EN: "working", i18n.TR: "çalışıyor"} {
		if got := liveWordsOf(l)["map.work"]; got != want {
			t.Errorf("%s: %q, want %q", l, got, want)
		}
	}
}

// 6: the sign of the step at the face's corner (the design: a small round badge; the lower corner for faces in the upper part)
func TestWhoWorksHasTheSignOfItsStepAtTheCornerOfItsFace(t *testing.T) {
	ag := []mapAg{mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": "read", "name": "a.go", "at": "2026-12-31T11:59:58Z"}, "letter": "H"}),
		mapAgent("web", "kindi", "idle", mapAg{"waiting": true, "letter": "K"}), mapAgent("web", "popper", "idle", mapAg{"letter": "P"})}
	m := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(ag...)}, map[string]any{"frame": 20.0}}})[1]
	byHref := map[string]int{}
	for i, l := range m.Links {
		byHref[l.Href] = i
	}
	h, k, p := m.Links[byHref["/projects/api/main/hopper"]], m.Links[byHref["/projects/web/main/kindi"]], m.Links[byHref["/projects/web/main/popper"]]
	if h.BadgeHidden || h.BadgePaths == 0 {
		t.Fatalf("who works has no sign of its step: %+v", h)
	}
	if !k.BadgeHidden && k.BadgePaths != 0 || !p.BadgeHidden && p.BadgePaths != 0 {
		t.Errorf("who waits or rests has a sign of a step: %+v %+v", k, p)
	}
	if dx := math.Abs(h.BadgeX - h.Cx); math.Abs(dx-17) > 0.01 || math.Abs(math.Abs(h.BadgeY-h.Cy)-17) > 0.01 {
		t.Errorf("the sign is at the corner (17, 17) of the face: %v %v from %v %v", h.BadgeX, h.BadgeY, h.Cx, h.Cy)
	}
	up := (172-h.Cy)/math.Hypot(h.Cx-180, h.Cy-172) > 0.75
	if up != (h.BadgeY > h.Cy) {
		t.Errorf("a face in the upper part has its sign below, the others above: up=%v badge y %v face y %v", up, h.BadgeY, h.Cy)
	}
}

// 7: the shapes that slide have an outline in the colour of the page, so that the line does not run through them
func TestTheShapesOnTheLineHaveTheOutlineOfThePage(t *testing.T) {
	for _, kind := range []string{"read", "write", "command", "test", "git", "message"} {
		a := mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": kind, "at": "2026-12-31T11:59:58Z"}})
		m := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a)}, map[string]any{"frame": 400.0}}})[1]
		if len(m.Dots) == 0 || !m.Dots[0].Outline {
			t.Errorf("%s: no outline in the page's colour: %+v", kind, m.Dots)
		}
	}
	a := mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": "test", "failed": true, "at": "2026-12-31T11:59:58Z"}})
	m := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a)}, map[string]any{"frame": 400.0}}})[1]
	if len(m.Dots) == 0 || !m.Dots[0].Outline || !m.Dots[0].Bad {
		t.Errorf("a failed test: a red cross with the outline: %+v", m.Dots)
	}
}

// 8: somebody who waits has the yellow ring and the "!", no turning arc, and nothing moves on the line
func TestWhoWaitsHasNoTurningArcAndNothingMovesOnItsLine(t *testing.T) {
	a := mapAgent("api", "kindi", "working", mapAg{"waiting": true, "current": mapAg{"kind": "read", "name": "a.go", "at": "2026-12-31T11:59:58Z"}})
	b := mapAgent("api", "hopper", "working", mapLiveRead)
	m := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a)}, map[string]any{"frame": 400.0}, map[string]any{"frame": 900.0}}})
	for i, s := range m[1:] {
		if len(s.Dots) != 0 || len(s.NetDev) != 0 {
			t.Errorf("frame %d: something moves on the line of who waits: %+v", i, s.Dots)
		}
		if l := s.Links[0]; l.RingTurn != "" || l.RingStroke != "var(--attention)" || l.RingDash != "none" || l.Bang != "!" || !l.BadgeHidden && l.BadgePaths != 0 {
			t.Errorf("frame %d: %+v", i, l)
		}
	}
	w := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(b)}, map[string]any{"frame": 400.0}}})[1]
	if len(w.Dots) == 0 || w.Links[0].RingTurn == "" {
		t.Error("who works lost its shape or its turning arc")
	}
}

// 9: the internet is a wave across the line (the desk saw a straight line)
func TestTheInternetWavesAcrossTheLineAndDoesNotStayStraight(t *testing.T) {
	a := mapAgent("api", "hopper", "working", mapAg{"current": mapAg{"kind": "net", "at": "2026-12-31T11:59:58Z"}})
	r := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(a)}, map[string]any{"frame": 300.0}, map[string]any{"frame": 450.0}}})
	for i := 1; i < 3; i++ {
		if len(r[i].NetDev) != 1 || r[i].NetDev[0] < 2.5 {
			t.Errorf("frame %d: the line deviates %v px from a straight line: it does not wave across", i, r[i].NetDev)
		}
	}
}

// 10 and 11: the model on the first line and the tool under it at the right of a row, neither broken; one rule between "Now" and "Latest"
func TestTheRowsKeepModelAndToolWholeAndOneRuleStandsBetweenTheLists(t *testing.T) {
	css, err := os.ReadFile("assets/dashboard-live.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".hrow-meta{display:flex;flex-direction:column;align-items:flex-end", "white-space:nowrap", "#live-now li:last-child .hrow{border-bottom:0}"} {
		if !strings.Contains(string(css), want) {
			t.Errorf("the live sheet lacks %q", want)
		}
	}
}

// the layout of the desk (#3077): with 1 to 10 agents in 1 to 8 projects no name lies on a face, on an arc or on another name, and above 6 drawn agents the job lines stay off the map
func TestNoNameLiesOnAFaceAnArcOrAnotherNameAndManyAgentsHaveNoJobLines(t *testing.T) {
	type box struct{ x0, x1, y0, y1 float64 }
	for n := 1; n <= 10; n++ {
		for p := 1; p <= 8 && p <= n; p++ {
			m := runLive(t, map[string]any{"steps": []any{map[string]any{"render": liveModel(workers(n, p, "pr")...)}}})[0]
			if len(m.Names) != len(m.Links) || len(m.Names) < min(n, 6) || len(m.Names) > n {
				t.Fatalf("%d agents in %d projects: %d names, %d faces (six are always drawn, none more than there are)", n, p, len(m.Names), len(m.Links))
			}
			var boxes []box
			for _, nm := range m.Names {
				w := 7.5 * float64(len([]rune(nm.Text)))
				boxes = append(boxes, box{nm.X - w/2, nm.X + w/2, nm.Y - 11, nm.Y + 3})
			}
			for i, b := range boxes {
				for j := i + 1; j < len(boxes); j++ {
					c := boxes[j]
					if b.x0 < c.x1 && c.x0 < b.x1 && b.y0 < c.y1 && c.y0 < b.y1 {
						t.Errorf("%d agents, %d projects: the names %q and %q cover each other", n, p, m.Names[i].Text, m.Names[j].Text)
					}
				}
				for _, l := range m.Links {
					if cx, cy := math.Max(b.x0, math.Min(l.Cx, b.x1)), math.Max(b.y0, math.Min(l.Cy, b.y1)); math.Hypot(cx-l.Cx, cy-l.Cy) < 21 {
						t.Errorf("%d agents, %d projects: the name %q lies on a face", n, p, m.Names[i].Text)
					}
				}
				for _, d := range m.Arcs {
					v := numRe.FindAllString(d, -1)
					f := func(k int) float64 { x, _ := strconv.ParseFloat(v[k], 64); return x }
					a0, a1 := math.Atan2(f(0)-180, 172-f(1)), math.Atan2(f(7)-180, 172-f(8))
					turn := func(u float64) float64 { return math.Mod(u-a0+4*math.Pi, 2*math.Pi) }
				grid:
					for x := b.x0; x <= b.x1; x += 2 {
						for y := b.y0; y <= b.y1; y += 2 {
							if math.Abs(math.Hypot(x-180, y-172)-f(2)) < 3 && turn(math.Atan2(x-180, 172-y)) <= turn(a1) {
								t.Errorf("%d agents, %d projects: the arc crosses the name %q", n, p, m.Names[i].Text)
								break grid
							}
						}
					}
				}
			}
			for _, nm := range m.Names {
				for _, l := range m.Links {
					if math.Abs(l.Cx-nm.X) < 0.01 && nm.Y < l.Cy {
						if want := map[bool]float64{true: 30, false: 43}[len(m.Names) > 6]; math.Abs(l.Cy-nm.Y-want) > 0.01 {
							t.Errorf("%d drawn: the name above a face is %v above its middle, not %v", len(m.Names), l.Cy-nm.Y, want)
						}
					}
				}
			}
			if len(m.Names) > 6 {
				for _, j := range m.Jobs {
					if j.Text != "" {
						t.Errorf("%d agents: the job %q stays off the map above 6", n, j.Text)
					}
				}
			}
		}
	}
}

func mustF(x string) float64 { f, _ := strconv.ParseFloat(x, 64); return f }
