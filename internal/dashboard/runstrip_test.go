package dashboard

// ADR-041 slice T2: the run strip renderer. Geometry is pinned by golden numbers computed independently of the code (linear scale over
// the covered time, a 16 px break mark for a gap over 15 minutes, 6 px minimum), every kind is told apart with colour removed, the table
// alternative is present and linked, every colour pair meets its stated contrast in both themes, and no style attribute is ever emitted.

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

var rsT0 = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

func rsAt(s int) time.Time { return rsT0.Add(time.Duration(s) * time.Second) }

// rsRuns: bootstrap 0-60 s, done 120-420 s, denied x2 480-521 s, then a 3 h gap, unresolved 10800-10830 s, done 10860-11460 s.
func rsRuns() []StripRun {
	return []StripRun{
		{Seq: 1, Start: rsAt(0), End: rsAt(60), Kind: RunBootstrap},
		{Seq: 2, Start: rsAt(120), End: rsAt(420), Kind: RunDone, Cost: "$0.04"},
		{Seq: 3, Start: rsAt(480), End: rsAt(521), Kind: RunDenied, Denials: 2},
		{Seq: 4, Start: rsAt(10800), End: rsAt(10830), Kind: RunUnresolved},
		{Seq: 5, Start: rsAt(10860), End: rsAt(11460), Kind: RunDone},
	}
}

// Golden geometry: active time 521 s + 660 s = 1181 s over 1000-16 px, so 0.83319 px/s; the second segment starts at 521*0.83319+16 = 450.09.
func TestRunStripGeometryIsPinned(t *testing.T) {
	s := buildRunStrip(rsRuns(), StripTotals{})
	want := []struct{ x, w int }{{0, 50}, {100, 250}, {400, 34}, {450, 25}, {500, 500}}
	if len(s.Bars) != len(want) {
		t.Fatalf("%d bars, want %d", len(s.Bars), len(want))
	}
	for i, w := range want {
		if s.Bars[i].X != w.x || s.Bars[i].W != w.w {
			t.Errorf("run %d: x=%d w=%d, want x=%d w=%d", i+1, s.Bars[i].X, s.Bars[i].W, w.x, w.w)
		}
	}
	if len(s.Breaks) != 1 || s.Breaks[0].X != 434 {
		t.Fatalf("breaks = %+v, want one at x=434", s.Breaks)
	}
	if !strings.Contains(s.Breaks[0].Title, "gap of 2 h 51 min") {
		t.Errorf("break title %q", s.Breaks[0].Title)
	}
	if s.Total != "17 min 11 s" || s.Summary != "5 runs, 17 min 11 s in total" {
		t.Errorf("total %q, summary %q", s.Total, s.Summary)
	}
}

func TestRunStripGapAtOrUnderFifteenMinutesIsDrawnToScale(t *testing.T) {
	runs := []StripRun{
		{Seq: 1, Start: rsAt(0), End: rsAt(60), Kind: RunDone},
		{Seq: 2, Start: rsAt(60 + 15*60), End: rsAt(60 + 15*60 + 60), Kind: RunDone}, // exactly 15 min: not a break
	}
	if s := buildRunStrip(runs, StripTotals{}); len(s.Breaks) != 0 {
		t.Errorf("a 15 minute gap drew %d break marks", len(s.Breaks))
	}
	runs[1].Start, runs[1].End = rsAt(60+15*60+1), rsAt(60+15*60+61) // 15 min 1 s: a break
	s := buildRunStrip(runs, StripTotals{})
	if len(s.Breaks) != 1 {
		t.Fatalf("a 15 min 1 s gap drew %d break marks", len(s.Breaks))
	}
	if last := s.Bars[1]; last.X+last.W != rsAxis {
		t.Errorf("the last bar ends at %d, want the axis end %d", last.X+last.W, rsAxis)
	}
}

func TestRunStripMinimumWidthIsSixAndStaysInsideTheAxis(t *testing.T) {
	runs := []StripRun{
		{Seq: 1, Start: rsAt(0), End: rsAt(3600), Kind: RunDone},
		{Seq: 2, Start: rsAt(3600), End: rsAt(3600), Kind: RunDone}, // instant, at the very end
		{Seq: 3, Start: rsAt(10), Kind: RunUnresolved},              // no end recorded
	}
	s := buildRunStrip(runs, StripTotals{})
	for _, b := range s.Bars {
		if b.W < 6 || b.X < 0 || b.X+b.W > rsAxis {
			t.Errorf("run %d: x=%d w=%d outside 6 px minimum or the axis", b.Seq, b.X, b.W)
		}
	}
	if s.Bars[1].W != 6 || s.Bars[1].X != 994 {
		t.Errorf("instant run at the end: x=%d w=%d, want 994 and 6", s.Bars[1].X, s.Bars[1].W)
	}
}

func TestRunStripRunsWithoutStartAreOnlyInTheTable(t *testing.T) {
	out := string(RenderRunStrip([]StripRun{{Seq: 1, Kind: RunUnresolved}}, StripTotals{}))
	if strings.Contains(out, "<rect") || !strings.Contains(out, "No run has a recorded start") {
		t.Errorf("a run without a start was drawn or not explained:\n%s", out)
	}
	if !strings.Contains(out, `<th scope="row"><a href="#run-1">run 1</a></th><td>unresolved</td><td>not recorded</td>`) {
		t.Errorf("table row missing:\n%s", out)
	}
}

func TestRunStripEmptyAndBounded(t *testing.T) {
	if RenderRunStrip(nil, StripTotals{}) != "" {
		t.Error("no runs must render nothing")
	}
	var many []StripRun
	for i := 1; i <= rsMaxRuns+7; i++ {
		many = append(many, StripRun{Seq: i, Start: rsAt(i), End: rsAt(i + 1), Kind: RunDone})
	}
	out := string(RenderRunStrip(many, StripTotals{}))
	if n := strings.Count(out, "<rect"); n != rsMaxRuns {
		t.Errorf("%d bars drawn, want the bound %d", n, rsMaxRuns)
	}
	if !strings.Contains(out, "and 7 more runs not shown") {
		t.Error("the overflow line is missing")
	}
}

// Every kind is told apart with colour removed: a distinct label, a distinct pattern word, and the pattern ids in the defs.
func TestRunStripKindsAreDistinguishableWithoutColour(t *testing.T) {
	out := string(RenderRunStrip(rsRuns(), StripTotals{}))
	for _, want := range []string{
		`<span class="rs-kind">bootstrap</span>`, `<span class="rs-kind">done</span>`, `<span class="rs-kind">denied ×2</span>`, `<span class="rs-kind">unresolved</span>`,
		`data-pattern="outline"`, `data-pattern="solid"`, `data-pattern="stripe"`, `data-pattern="dot"`,
		`<pattern id="rs-stripe"`, `<pattern id="rs-dot"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	// The pair (label, pattern) of every kind is unique.
	seen := map[string]string{}
	for _, b := range buildRunStrip(rsRuns(), StripTotals{}).Bars {
		key := b.KindWord + "|" + b.Pattern
		if prev, ok := seen[b.Pattern]; ok && prev != b.KindWord {
			t.Errorf("pattern %q is shared by %q and %q", b.Pattern, prev, b.KindWord)
		}
		seen[b.Pattern] = b.KindWord
		_ = key
	}
	if len(seen) != 4 {
		t.Errorf("%d distinct patterns, want 4", len(seen))
	}
	// The stylesheet draws the striped and dotted kinds with their patterns and the outlined one with no fill.
	css := readCSS(t, embeddedCSS)
	for sel, frag := range map[string]string{".rs-denied": "url(#rs-stripe)", ".rs-unresolved": "url(#rs-dot)", ".rs-bootstrap": "fill: none"} {
		if !ruleHas(css, sel, frag) {
			t.Errorf("%s does not draw %q", sel, frag)
		}
	}
}

func ruleHas(css, sel, frag string) bool {
	for _, r := range flatRules(css) {
		if r.Sel == sel && strings.Contains(r.Body, frag) {
			return true
		}
	}
	return false
}

func TestRunStripScreenReaderTextAndLinks(t *testing.T) {
	out := string(RenderRunStrip(rsRuns(), StripTotals{}))
	for _, want := range []string{
		`aria-label="run 3, denied ×2, 41 s"`, `aria-label="run 1, bootstrap, 1 min 00 s"`, `aria-label="run 5, done, 10 min 00 s"`,
		`<a href="#run-3" aria-label="run 3, denied ×2, 41 s">`,
		`role="group" aria-label="Run strip, 5 runs, 17 min 11 s in total"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if n := strings.Count(out, `<a href="#run-`); n != 5+5 { // one link per bar and one per table row
		t.Errorf("%d run links, want 10", n)
	}
}

func TestRunStripTableAlternativeIsPresentAndLinked(t *testing.T) {
	out := string(RenderRunStrip(rsRuns(), StripTotals{Cost: "$0.12", Tokens: "9k"}))
	if !strings.Contains(out, `<a href="#rs-table">Runs as a table</a>`) || !strings.Contains(out, `<table id="rs-table"`) {
		t.Fatal("the table or its link is missing")
	}
	rows := regexp.MustCompile(`(?s)<tbody>(.*)</tbody>`).FindStringSubmatch(out)[1]
	if n := strings.Count(rows, "<tr>"); n != 5 {
		t.Errorf("%d table rows, want one per run (5)", n)
	}
	for _, h := range []string{"Run", "Kind", "Start", "Duration", "Cost", "Denials"} {
		if !strings.Contains(out, `<th scope="col">`+h+`</th>`) {
			t.Errorf("column %s missing", h)
		}
	}
	if !strings.Contains(rows, `<tr><th scope="row"><a href="#run-3">run 3</a></th><td>denied ×2</td><td>2026-12-18 10:08:00 UTC</td><td>41 s</td><td>not recorded</td><td>2</td></tr>`) {
		t.Errorf("run 3 row wrong:\n%s", rows)
	}
	if !strings.Contains(rows, "<td>$0.04</td>") {
		t.Error("run 2 cost missing")
	}
	if !strings.Contains(out, "cost $0.12 · tokens 9k") {
		t.Error("totals missing")
	}
	if o := string(RenderRunStrip(rsRuns(), StripTotals{})); !strings.Contains(o, "cost not recorded · tokens not recorded") {
		t.Error("absent totals must say not recorded")
	}
}

// No style attribute, no script, no external URL, no event handler, in any output; hostile text cannot become markup.
func TestRunStripNeverEmitsStyleScriptOrExternalURL(t *testing.T) {
	hostile := `"><script>alert(1)</script><img onerror=x> javascript: ` + "\u202e\x00"
	runs := rsRuns()
	runs[0].Cost = hostile
	runs[1].Kind = RunKind(hostile)
	out := string(RenderRunStrip(runs, StripTotals{Cost: hostile, Tokens: hostile}))
	for _, bad := range []string{"style=", "<script", "http://", "https://", "onerror=x>", "javascript:\"", "<img", "\x00"} {
		if strings.Contains(out, bad) {
			t.Errorf("output contains %q", bad)
		}
	}
	if regexp.MustCompile(`(?i)<[^>]*\son[a-z]+=`).MatchString(out) {
		t.Error("an event handler attribute is present")
	}
	if !strings.Contains(out, `<span class="rs-kind">unresolved</span>`) {
		t.Error("an unknown kind must be drawn as unresolved, never as a success")
	}
}

// Colour pairs: each kind's token, resolved from the stylesheet rule the class really uses, meets 3:1 against every page surface in
// the dark theme and in both light blocks.
func TestRunStripColourPairsMeetTheirStatedContrast(t *testing.T) {
	src := readCSS(t, embeddedCSS)
	themes := map[string]map[string]string{
		"dark":        rootTokens(src),
		"light media": lightTokens(src, lightMediaSel),
		"light":       lightTokens(src, lightToggleSel),
	}
	for _, p := range runStripPairs {
		// The class must draw its stroke with the stated token.
		if !ruleHas(src, "."+p.Class, "stroke: var("+p.Token+")") {
			t.Errorf(".%s does not stroke with %s", p.Class, p.Token)
		}
		for name, tok := range themes {
			for _, surf := range []string{"--bg", "--surface-low", "--surface", "--surface-high"} {
				got := ratio(parseColour(t, tok[p.Token]), parseColour(t, tok[surf]))
				if got < p.Floor {
					t.Errorf("%s: %s (%s) on %s = %.2f < %.1f", name, p.Class, p.Token, surf, got, p.Floor)
				}
			}
		}
	}
	if len(runStripPairs) != 4 {
		t.Errorf("%d pairs, want one per kind (4)", len(runStripPairs))
	}
}

// The package-wide guard that no CSS or markup of the strip carries a style attribute or a colour literal in the new rules.
func TestRunStripCSSUsesTokensOnly(t *testing.T) {
	for _, r := range flatRules(readCSS(t, embeddedCSS)) {
		if strings.HasPrefix(r.Sel, ".rs-") || strings.HasPrefix(r.Sel, ".run-strip") {
			if regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(`).MatchString(r.Body) {
				t.Errorf("%s has a colour literal: %s", r.Sel, r.Body)
			}
		}
	}
}
