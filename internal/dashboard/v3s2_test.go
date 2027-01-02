package dashboard

// ADR-023 Amendment A2 (console v3), slice S2: the session page. A compact header with chips, the identity block behind a
// closed <details>, the visual execution timeline (HTML labels, inline SVG tracks, hatch and dashed marks, markers, the
// executions table as the linked text alternative), Timeline and Changes side by side from 72 rem, and diff stat bars.
// The chart is computed by a pure builder (geometry tests) and rendered by the page template from typed numbers (no
// template.HTML, no string-built SVG, no style attribute); every text that reaches it goes through the redactor and caps.

import (
	"flag"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

const v3Sess = "ses_demo0001"

// v3Execs is the fixture of the chart: every state, newest first, with a stall and a permission wait.
func v3Execs() []Execution {
	ago := func(d time.Duration) time.Time { return v2Now.Add(-d) }
	endAt := func(d time.Duration) *time.Time { t := ago(d); return &t }
	return []Execution{
		{ID: "7a2c91e0", State: "running", Started: ago(10 * time.Minute), Updated: ago(time.Minute), Current: true,
			Model: "anthropic/claude-sonnet-5", Agent: "build",
			Liveness: &Liveness{NativeStatus: "busy", StallSuspected: true, StallReason: "NO_PROGRESS", ObservedAt: ago(time.Minute)}},
		{ID: "b81f03d4", State: "waiting_for_permission", Started: ago(25 * time.Minute), Updated: ago(20 * time.Minute)},
		{ID: "c3000001", State: "failed", Started: ago(90 * time.Minute), Updated: ago(80 * time.Minute), Ended: endAt(80 * time.Minute)},
		{ID: "c3000002", State: "interrupted", Started: ago(100 * time.Minute), Updated: ago(99 * time.Minute)},
		{ID: "c3000003", State: "completed", Started: ago(3 * time.Hour), Updated: ago(2 * time.Hour), Ended: endAt(2 * time.Hour)},
	}
}

func v3Source(execs []Execution, mut func(*Session)) *fakeSource {
	rows := v2Rows()
	s := rows[0]
	if mut != nil {
		mut(&s)
	}
	rows[0] = s
	return &fakeSource{rows: rows, details: map[string]SessionDetail{"opencode/" + v3Sess: {Session: s, Executions: execs}}}
}

func v3Page(t *testing.T, src Source) string {
	t.Helper()
	code, body, _ := v2Get(t, v2Handler(src), "/session/opencode/"+v3Sess+"/details")
	if code != 200 {
		t.Fatalf("GET session page = %d", code)
	}
	return body
}

func v3Chart(t *testing.T, execs []Execution, now time.Time) *tlChart {
	t.Helper()
	rows, _ := execRows(execs, DefaultRedactor())
	clockRows(rows, now)
	c := buildChart(rows, now)
	if c == nil && len(execs) > 0 {
		t.Fatalf("no chart for %d executions", len(execs))
	}
	return c
}

// ---- geometry --------------------------------------------------------------------------------------------------

func TestV3S2ChartGeometryIsZeroBasedAndInsideTheAxis(t *testing.T) {
	c := v3Chart(t, v3Execs(), v2Now)
	if c == nil || len(c.Bars) != 5 {
		t.Fatalf("chart = %+v", c)
	}
	byID := map[string]tlBar{}
	for _, b := range c.Bars {
		byID[b.ID] = b
		if b.X < 0 || b.W < tlMinW || b.X+b.W > tlAxis {
			t.Errorf("bar %s leaves the axis or is thinner than %d: x %d w %d", b.ID, tlMinW, b.X, b.W)
		}
	}
	// the window starts at the earliest Started (3 h ago) and ends now: 180 minutes over 1000 units
	if got := byID["c3000003"].X; got != 0 {
		t.Errorf("the earliest execution starts at %d, want 0 (a zero-based scale)", got)
	}
	if got := byID["c3000001"].X; got != 500 { // started 90 min ago: (180-90)/180
		t.Errorf("an execution started 90 minutes ago sits at %d, want 500", got)
	}
	// a non-terminal execution runs to now
	for _, id := range []string{"7a2c91e0", "b81f03d4"} {
		if b := byID[id]; b.X+b.W != tlAxis {
			t.Errorf("non-terminal %s ends at %d, want %d (now)", id, b.X+b.W, tlAxis)
		}
	}
	// a terminal execution without Ended ends at Updated (interrupted: 100 min to 99 min ago = 1/180 of the axis, floored to the minimum width)
	if b := byID["c3000002"]; b.X != 444 || b.W != tlMinW {
		t.Errorf("interrupted without Ended: x %d w %d, want 444 and %d", b.X, b.W, tlMinW)
	}
	// a completed one with Ended: 3 h to 2 h ago = 1/3 of the axis
	if b := byID["c3000003"]; b.W != 333 {
		t.Errorf("completed bar width %d, want 333", b.W)
	}
}

func TestV3S2ChartNotchesABarThatBeganBeforeTheWindow(t *testing.T) {
	execs := []Execution{
		{ID: "old00001", State: "running", Started: v2Now.Add(-10 * 24 * time.Hour), Updated: v2Now.Add(-time.Minute), Current: true},
		{ID: "new00001", State: "completed", Started: v2Now.Add(-3 * 24 * time.Hour), Updated: v2Now.Add(-2 * 24 * time.Hour), Ended: ptrTime(v2Now.Add(-2 * 24 * time.Hour))},
	}
	c := v3Chart(t, execs, v2Now)
	byID := map[string]tlBar{}
	for _, b := range c.Bars {
		byID[b.ID] = b
	}
	if !byID["old00001"].Clipped || byID["old00001"].X != 0 {
		t.Errorf("a bar older than the 7-day window must be clipped at 0: %+v", byID["old00001"])
	}
	if byID["new00001"].Clipped {
		t.Error("a bar inside the window is marked clipped")
	}
	// the window is the last 7 days: the 3-days-ago bar starts at (7-3)/7
	if got := byID["new00001"].X; got != 571 {
		t.Errorf("x = %d, want 571", got)
	}
	if !strings.Contains(byID["old00001"].Title, "began before") {
		t.Errorf("the clipped bar's text does not say so: %q", byID["old00001"].Title)
	}
}

func TestV3S2ChartHandlesAnInstantAndAnEmptyList(t *testing.T) {
	if c := v3Chart(t, nil, v2Now); c != nil {
		t.Error("an empty list must draw no chart")
	}
	c := v3Chart(t, []Execution{{ID: "instant1", State: "completed", Started: v2Now, Updated: v2Now, Ended: ptrTime(v2Now)}}, v2Now)
	if c == nil || len(c.Bars) != 1 || c.Bars[0].W < tlMinW || c.Bars[0].X+c.Bars[0].W > tlAxis || c.Bars[0].X < 0 {
		t.Errorf("an instant execution: %+v", c)
	}
}

func TestV3S2ChartMarkersAndStateClasses(t *testing.T) {
	c := v3Chart(t, v3Execs(), v2Now)
	want := map[string]string{"7a2c91e0": "st-running", "b81f03d4": "st-waiting", "c3000001": "st-failed", "c3000002": "st-interrupted", "c3000003": "st-completed"}
	for _, b := range c.Bars {
		if b.Class != want[b.ID] {
			t.Errorf("%s: class %q, want %q", b.ID, b.Class, want[b.ID])
		}
		if b.State == "" {
			t.Errorf("%s: no state word (colour must not be the only signal)", b.ID)
		}
	}
	for _, b := range c.Bars {
		switch b.ID {
		case "b81f03d4":
			if b.Mark != "perm" {
				t.Errorf("a permission wait carries mark %q", b.Mark)
			}
		case "7a2c91e0":
			if b.Mark != "stall" {
				t.Errorf("a stalled execution carries mark %q", b.Mark)
			}
			if b.MarkX < b.X || b.MarkX > tlAxis {
				t.Errorf("stall marker at %d outside its bar", b.MarkX)
			}
		default:
			if b.Mark != "" {
				t.Errorf("%s carries an unexpected mark %q", b.ID, b.Mark)
			}
		}
	}
}

func TestV3S2ChartIsBoundedAtOneHundredBars(t *testing.T) {
	var execs []Execution
	for i := 0; i < 150; i++ {
		execs = append(execs, Execution{ID: "e" + strconv.Itoa(1000+i), State: "completed", Started: v2Now.Add(-time.Duration(i+2) * time.Minute), Updated: v2Now.Add(-time.Duration(i+1) * time.Minute)})
	}
	body := v3Page(t, v3Source(execs, nil))
	if n := strings.Count(body, `<a class="tl-bar"`); n != 100 {
		t.Errorf("%d bars, want the cap of 100", n)
	}
	if !strings.Contains(body, "Showing the first 100 of 150 executions.") {
		t.Error("the truncation line is missing")
	}
}

// ---- the page --------------------------------------------------------------------------------------------------

func TestV3S2PageHasHeaderChipsDetailsAndTheChart(t *testing.T) {
	body := v3Page(t, v3Source(v3Execs(), nil))
	i := strings.Index(body, `class="head-chips"`)
	if i < 0 {
		t.Fatal("no chip row in the header")
	}
	j := strings.Index(body[i:], "</p>")
	row := body[i : i+j]
	for _, want := range []string{`class="badge">OpenCode`, "anthropic/claude-sonnet-5", ">build<", `id="h-state"`, `id="h-last"`, "payments-api"} {
		if !strings.Contains(row, want) {
			t.Errorf("the header chips lack %q:\n%s", want, row)
		}
	}
	// the identity block is a closed <details>
	d := regexp.MustCompile(`<details class="details"( open)?>`).FindStringSubmatch(body)
	if d == nil || d[1] != "" {
		t.Fatalf("Details is missing or open: %v", d)
	}
	for _, want := range []string{`data-f="title"`, `data-f="root"`, `data-f="guard"`, `id="copy"`} {
		if !strings.Contains(tailFrom(body, `<details class="details"`), want) {
			t.Errorf("Details lacks %q", want)
		}
	}
	// the chart comes before the table that is its text alternative
	chart := strings.Index(body, `class="tl-chart"`)
	table := strings.Index(body, `<table class="timeline"`)
	if chart < 0 || table < 0 || chart > table {
		t.Errorf("chart at %d, executions table at %d: the table must follow the chart", chart, table)
	}
	// the in-page jump line for narrow screens
	if !strings.Contains(body, `class="jump"`) || !strings.Contains(body, `href="#h-tl"`) {
		t.Error("no jump line")
	}
}

func TestV3S2EveryBarLinksToItsTableRow(t *testing.T) {
	body := v3Page(t, v3Source(v3Execs(), nil))
	links := regexp.MustCompile(`<a class="tl-bar" href="#(exec-[A-Za-z0-9_-]+)"`).FindAllStringSubmatch(body, -1)
	if len(links) != 5 {
		t.Fatalf("%d bar links, want 5", len(links))
	}
	for _, l := range links {
		if !strings.Contains(body, `<tr id="`+l[1]+`"`) {
			t.Errorf("bar link #%s has no table row with that id", l[1])
		}
	}
	if !strings.Contains(body, `<caption class="visually-hidden">Executions of this session`) {
		t.Error("the executions table is gone")
	}
}

func TestV3S2ChartHasNoStyleAttributeAndEveryMarkIsAClass(t *testing.T) {
	body := v3Page(t, v3Source(v3Execs(), nil))
	if regexp.MustCompile(`(?i)\sstyle\s*=`).MatchString(body) {
		t.Error("the page has a style attribute (the CSP forbids it)")
	}
	for _, class := range []string{"st-running", "st-waiting", "st-failed", "st-interrupted", "st-completed", "mk-perm", "mk-stall"} {
		if !strings.Contains(body, class) {
			t.Errorf("the chart never uses %q", class)
		}
	}
	// no colour literal in the markup
	if regexp.MustCompile(`(?i)(fill|stroke)="#?[0-9a-f]{3,8}"`).MatchString(body) {
		t.Error("a colour literal in the SVG markup")
	}
	if !strings.Contains(body, `<pattern id="tl-hatch"`) {
		t.Error("the hatch pattern for failed is missing")
	}
}

// The SVG is built by the template from typed numbers: the source of the builder and the template never converts a string to markup.
func TestV3S2SVGIsNeverAssembledAsMarkup(t *testing.T) {
	for _, f := range []string{"tlchart.go", "shell.go", "views.go", "poll.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		for _, bad := range []string{"template.HTML(", "template.JS(", "template.URL(", "template.HTMLAttr(", `"<svg`, `"<rect`, `"<polygon`, `"<path`, `Sprintf("<`} {
			if strings.Contains(src, bad) {
				t.Errorf("%s contains %q: SVG must be filled from typed numbers by html/template", f, bad)
			}
		}
	}
}

func TestV3S2HostileTextReachesTheChartOnlyAsText(t *testing.T) {
	evil := `<script>alert(1)</script>"><img src=x onerror=alert(2)>`
	execs := v3Execs()
	execs[0].Model, execs[0].Agent = evil, evil
	execs[0].ID = evil
	src := v3Source(execs, func(s *Session) { s.Title, s.Root = evil, "/srv/"+evil })
	body := v3Page(t, src)
	for _, bad := range []string{"<script>alert", "<img src=x", `onerror=alert(2)>`} {
		if strings.Contains(body, bad) {
			t.Errorf("hostile markup %q reached the page", bad)
		}
	}
	// the tooltips are <title> elements: the text is there, escaped
	if !regexp.MustCompile(`(?s)<title>[^<]*</title>`).MatchString(tailFrom(body, `class="tl-chart"`)) {
		t.Error("no <title> tooltip in the chart")
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Error("the hostile text is not shown as escaped text")
	}
}

func TestV3S2PlantedSecretsNeverReachHTMLOrJSON(t *testing.T) {
	execs := v3Execs()
	execs[0].Model = "m-" + plantedGhp
	execs[0].Agent = "a-" + plantedAKIA
	src := v3Source(execs, func(s *Session) { s.Title = "t " + plantedAnt; s.Root = "/srv/" + plantedAKIA + "/repo" })
	h := v2Handler(src)
	_, html, _ := v2Get(t, h, "/session/opencode/"+v3Sess+"/details")
	_, js, _ := v2Get(t, h, "/api/state/session/opencode/"+v3Sess)
	for _, s := range s4Planted {
		if strings.Contains(html, s) {
			t.Errorf("the HTML shows the planted value %q", s)
		}
		if strings.Contains(js, s) {
			t.Errorf("the JSON twin shows the planted value %q", s)
		}
	}
}

func TestV3S2ModelAndAgentAreCapped(t *testing.T) {
	execs := v3Execs()
	execs[0].Model = strings.Repeat("m", 400)
	execs[0].Agent = strings.Repeat("a", 200)
	body := v3Page(t, v3Source(execs, nil))
	if strings.Contains(body, strings.Repeat("m", 130)) || !strings.Contains(body, strings.Repeat("m", 128)) {
		t.Error("the model is not capped at 128 characters")
	}
	if strings.Contains(body, strings.Repeat("a", 66)) || !strings.Contains(body, strings.Repeat("a", 64)) {
		t.Error("the agent is not capped at 64 characters")
	}
}

func TestV3S2JSONTwinCarriesModelAndAgent(t *testing.T) {
	_, js, _ := v2Get(t, v2Handler(v3Source(v3Execs(), nil)), "/api/state/session/opencode/"+v3Sess)
	if !strings.Contains(js, `"model":"anthropic/claude-sonnet-5"`) || !strings.Contains(js, `"agent":"build"`) {
		t.Errorf("the JSON twin lacks the model and agent:\n%s", js)
	}
}

func TestV3S2SideBySideFromSeventyTwoRem(t *testing.T) {
	css := readCSS(t, embeddedCSS)
	found := false
	for _, r := range flatRules(css) {
		if strings.HasPrefix(r.Sel, "@media") && strings.Contains(r.Sel, "72rem") && strings.Contains(r.Sel, ".session-grid") && strings.Contains(r.Body, "grid-template-columns") {
			found = true
		}
	}
	if !found {
		t.Error("no rule puts Timeline and Changes side by side from 72 rem")
	}
	body := v3Page(t, v3Source(v3Execs(), nil))
	if !strings.Contains(body, `class="session-grid"`) {
		t.Error("the page has no session-grid wrapper")
	}
}

// ---- contrast of the new classes -------------------------------------------------------------------------------

func TestV3S2ChartFillsKeepThreeToOneInBothThemes(t *testing.T) {
	src := readCSS(t, embeddedCSS)
	themes := map[string]map[string]string{"dark": rootTokens(src)}
	for _, block := range []string{lightMediaSel, lightToggleSel} {
		themes["light "+block] = lightTokens(src, block)
	}
	classes := []string{".st-running", ".st-waiting", ".st-failed", ".st-interrupted", ".st-unknown", ".st-completed", ".st-submitting", ".mk-perm", ".mk-stall", ".hatch-line"}
	tokenRef := regexp.MustCompile(`(?:fill|stroke)\s*:\s*var\((--[a-z0-9-]+)\)`)
	checked := 0
	for theme, tok := range themes {
		surface := parseColour(t, tok["--surface"])
		for _, r := range flatRules(src) {
			if r.Sel == ":root" || strings.HasPrefix(r.Sel, "@") {
				continue
			}
			hit := false
			for _, c := range classes {
				if r.Sel == c || strings.HasPrefix(r.Sel, c+",") || strings.HasSuffix(r.Sel, ", "+c) {
					hit = true
				}
			}
			if !hit {
				continue
			}
			for _, m := range tokenRef.FindAllStringSubmatch(r.Body, -1) {
				v, ok := tok[m[1]]
				if !ok {
					t.Errorf("%s %s: unknown token %s", theme, r.Sel, m[1])
					continue
				}
				c := parseColour(t, v)
				if ratio(c.over(surface), surface) < 3 {
					t.Errorf("%s %s: %s on the surface is %.2f, below 3:1", theme, r.Sel, m[1], ratio(c.over(surface), surface))
				}
				checked++
			}
		}
	}
	if checked < 20 {
		t.Errorf("only %d fill or stroke pairs were checked: the new classes are missing from the stylesheet", checked)
	}
}

// ---- diff stat bars --------------------------------------------------------------------------------------------

func TestV3S2DiffStatBarsAreZeroBased(t *testing.T) {
	code, body, _ := v2Get(t, NewHandlerOptions(diffSource(t), nil, v2Opts()), "/session/opencode/"+sesID+"/details")
	if code != 200 {
		t.Fatalf("GET = %d", code)
	}
	list := regexp.MustCompile(`(?s)<ul class="files">(.*?)</ul>`).FindAllStringSubmatch(body, -1)
	if len(list) == 0 {
		t.Fatal("no file list on the session page")
	}
	item := regexp.MustCompile(`(?s)<li>(.*?)</li>`)
	counts := regexp.MustCompile(`stat-add">\+([0-9]+)</span> <span class="stat-del">-([0-9]+)</span>`)
	bar := regexp.MustCompile(`<rect class="bar-add" x="0" width="([0-9]+)"[^>]*/><rect class="bar-del" x="([0-9]+)" width="([0-9]+)"`)
	bars := 0
	for _, ul := range list {
		type fileStat struct{ add, del, w1, x2, w2 int }
		var rows []fileStat
		maxTotal := 0
		for _, li := range item.FindAllStringSubmatch(ul[1], -1) {
			c, b := counts.FindStringSubmatch(li[1]), bar.FindStringSubmatch(li[1])
			if c == nil || b == nil {
				t.Errorf("a file row has no counts or no stat bar: %s", li[1])
				continue
			}
			a, _ := strconv.Atoi(c[1])
			d, _ := strconv.Atoi(c[2])
			w1, _ := strconv.Atoi(b[1])
			x2, _ := strconv.Atoi(b[2])
			w2, _ := strconv.Atoi(b[3])
			rows = append(rows, fileStat{a, d, w1, x2, w2})
			if a+d > maxTotal {
				maxTotal = a + d
			}
		}
		for _, r := range rows {
			bars++
			if maxTotal == 0 {
				continue
			}
			wantAdd := (r.add*100 + maxTotal/2) / maxTotal
			wantDel := (r.del*100 + maxTotal/2) / maxTotal
			if r.w1 != wantAdd || r.w2 != wantDel || r.x2 != r.w1 {
				t.Errorf("bar for +%d -%d: add %d (want %d), del at %d width %d (want %d)", r.add, r.del, r.w1, wantAdd, r.x2, r.w2, wantDel)
			}
		}
	}
	if bars == 0 {
		t.Error("no stat bar found")
	}
}

// ---- the script keeps the header live --------------------------------------------------------------------------

func TestV3S2ScriptUpdatesTheHeaderChips(t *testing.T) {
	m := detailModel(t, s2Source(s2Liveness()["noprogress"], nil))
	dom := detailDOM(m["sig"].(string))
	kids, _ := dom["children"].([]map[string]any)
	dom["children"] = append(kids, withID(node("span", nil), "h-state"), withID(node("span", nil), "h-last"))
	res := runJS(t, map[string]any{"dom": dom, "responses": []any{okResp(m, `"e1"`)}, "steps": []any{
		map[string]any{"advance": 2000, "read": []string{"h-state", "h-last"}},
	}})
	if st := res.el(t, 0, "h-state"); !strings.Contains(st.HTML, `<span class="chip chip--info" title="running">Running</span>`) {
		t.Errorf("the header state chip was not updated: %s", st.HTML)
	}
	if res.el(t, 0, "h-last").HTML == "" {
		t.Error("the header last-activity chip was not updated")
	}
}

// tailFrom is the part of s from the first occurrence of marker, or "" when it is absent (so a missing element fails an assertion instead of panicking).
func tailFrom(s, marker string) string {
	i := strings.Index(s, marker)
	if i < 0 {
		return ""
	}
	return s[i:]
}

var v3Update = flag.Bool("update-golden-v3s2", false, "rewrite the session-page golden under testdata/golden-v3s2")

// The fixed-clock golden of the session page with every state on the chart (ADR-023 A2 section 8, S2).
func TestV3S2SessionPageGolden(t *testing.T) {
	body := strings.TrimRight(v3Page(t, v3Source(v3Execs(), nil)), "\n") + "\n"
	path := filepath.Join("testdata", "golden-v3s2", "session.html")
	if *v3Update {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("no golden file (run with -update-golden-v3s2): %v", err)
	}
	if string(want) != body {
		t.Error("the session page differs from testdata/golden-v3s2/session.html (run with -update-golden-v3s2 if the change is intended)")
	}
}
