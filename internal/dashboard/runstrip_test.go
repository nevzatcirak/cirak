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
	if !strings.Contains(out, `<details class="rs-details" id="rs-table"><summary>Runs as a table</summary>`) || strings.Contains(out, `<table id="rs-table"`) {
		t.Fatal("the table or its closed details is missing")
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
	if o := string(RenderRunStrip(rsRuns(), StripTotals{})); !strings.Contains(o, "session cost not recorded · tokens not recorded") {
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

// F1348 P2-1: hour-spaced runs (every gap over 15 minutes) must keep every bar and every break mark inside the axis, with x non-decreasing.
func TestRunStripManySegmentsStayInsideTheAxis(t *testing.T) {
	for _, n := range []int{30, 63, 64, 70, 100} {
		var runs []StripRun
		for i := 1; i <= n; i++ {
			runs = append(runs, StripRun{Seq: i, Start: rsAt(i * 3600), End: rsAt(i*3600 + 300), Kind: RunDone})
		}
		s := buildRunStrip(runs, StripTotals{})
		if len(s.Bars) != n {
			t.Fatalf("n=%d: %d bars", n, len(s.Bars))
		}
		prev := -1
		for _, b := range s.Bars {
			if b.X < 0 || b.W < rsMinW || b.X+b.W > rsAxis || b.X < prev {
				t.Fatalf("n=%d: run %d x=%d w=%d (prev x %d) outside the axis or out of order", n, b.Seq, b.X, b.W, prev)
			}
			prev = b.X
		}
		prev = -1
		for _, k := range s.Breaks {
			if k.X < 0 || k.X+rsBreakW > rsAxis || k.X < prev {
				t.Fatalf("n=%d: break at x=%d (prev %d) outside the axis or out of order", n, k.X, prev)
			}
			prev = k.X
		}
		if len(s.Breaks) > rsMaxBreaks {
			t.Errorf("n=%d: %d break marks, cap is %d", n, len(s.Breaks), rsMaxBreaks)
		}
	}
}

// With few segments nothing is merged: every gap over 15 minutes is still one break mark.
func TestRunStripUnderTheCapEveryGapIsABreak(t *testing.T) {
	var runs []StripRun
	for i := 1; i <= rsMaxBreaks+1; i++ {
		runs = append(runs, StripRun{Seq: i, Start: rsAt(i * 3600), End: rsAt(i*3600 + 300), Kind: RunDone})
	}
	if s := buildRunStrip(runs, StripTotals{}); len(s.Breaks) != rsMaxBreaks {
		t.Errorf("%d breaks, want %d", len(s.Breaks), rsMaxBreaks)
	}
}

// The smallest gaps are the ones merged: the largest gap keeps its break mark.
func TestRunStripCapKeepsTheLargestGapsAsBreaks(t *testing.T) {
	var runs []StripRun
	at := 0
	for i := 1; i <= 40; i++ {
		runs = append(runs, StripRun{Seq: i, Start: rsAt(at), End: rsAt(at + 60), Kind: RunDone})
		at += 60 + 3600
		if i == 20 {
			at += 10 * 86400 // one huge gap
		}
	}
	s := buildRunStrip(runs, StripTotals{})
	found := false
	for _, k := range s.Breaks {
		if strings.Contains(k.Title, "10 d") {
			found = true
		}
	}
	if !found {
		t.Errorf("the 10 day gap lost its break mark: %+v", s.Breaks)
	}
}

// F1348 P3-1: an unknown kind is drawn as unresolved, never as done; the bound is the literal 100; the bar title text is asserted.
func TestRunStripUnknownKindIsUnresolvedNotDone(t *testing.T) {
	s := buildRunStrip([]StripRun{{Seq: 1, Start: rsAt(0), End: rsAt(5), Kind: RunKind("weird")}, {Seq: 2, Start: rsAt(6), End: rsAt(9), Kind: ""}}, StripTotals{})
	for _, b := range s.Bars {
		if b.Class != "rs-unresolved" || b.Pattern != "dot" || b.KindWord != "unresolved" {
			t.Errorf("run %d drawn as %+v", b.Seq, b)
		}
	}
	if k, c := stripClass(RunKind("weird")); k != RunUnresolved || c != "rs-unresolved" {
		t.Errorf("stripClass fallback = %q %q", k, c)
	}
}

func TestRunStripBoundIsOneHundred(t *testing.T) {
	if rsMaxRuns != 100 {
		t.Fatalf("rsMaxRuns = %d, the ADR bound is 100 (maxDetailRows)", rsMaxRuns)
	}
	var runs []StripRun
	for i := 1; i <= 101; i++ {
		runs = append(runs, StripRun{Seq: i, Start: rsAt(i), End: rsAt(i + 1), Kind: RunDone})
	}
	out := string(RenderRunStrip(runs, StripTotals{}))
	if n := strings.Count(out, "<rect"); n != 100 {
		t.Errorf("%d bars, want exactly 100", n)
	}
	if !strings.Contains(out, "and 1 more run not shown") || strings.Contains(out, `href="#run-101"`) {
		t.Error("run 101 must be counted, not drawn or listed")
	}
}

func TestRunStripBarTitleText(t *testing.T) {
	out := string(RenderRunStrip(rsRuns(), StripTotals{}))
	if !strings.Contains(out, `<title>run 3, denied ×2, 41 s</title>`) {
		t.Errorf("bar title missing:\n%s", out)
	}
}

// F1348 P3-3: a Seq of 0 or less is replaced by the run's position (1-based), so the anchor stays in step with T1's run-<n> numbering.
func TestRunStripNonPositiveSeqFallsBackToPosition(t *testing.T) {
	out := string(RenderRunStrip([]StripRun{{Seq: 0, Start: rsAt(0), End: rsAt(5), Kind: RunDone}, {Seq: -3, Start: rsAt(6), End: rsAt(9), Kind: RunDone}}, StripTotals{}))
	for _, bad := range []string{"run-0", "run--3", "run 0", "run -3"} {
		if strings.Contains(out, bad) {
			t.Errorf("output contains %q", bad)
		}
	}
	for _, want := range []string{`href="#run-1"`, `href="#run-2"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
}

// P3 roll-up (#1393), review #1364 P3-1: the cap is the literal 20 of the task text, so a changed constant fails here.
func TestRunStripCapIsTwenty(t *testing.T) {
	if rsMaxBreaks != 20 {
		t.Fatalf("rsMaxBreaks = %d, the task text says at most 20", rsMaxBreaks)
	}
}

// Review #1364 P3-2: when the smallest gaps are NOT the leftmost ones, the merged segments keep their runs: every run of a merged segment lands at its own
// proportional x (strictly increasing, none stacked at the clamp). Early gaps are 10 h, the last six are 20 min (over the 15 min break threshold, so each is a segment).
func TestRunStripMergedSegmentsKeepTheirRuns(t *testing.T) {
	var runs []StripRun
	at := 0
	for i := 1; i <= 30; i++ {
		runs = append(runs, StripRun{Seq: i, Start: rsAt(at), End: rsAt(at + 60), Kind: RunDone})
		if i < 24 {
			at += 60 + 10*3600
		} else {
			at += 60 + 20*60
		}
	}
	s := buildRunStrip(runs, StripTotals{})
	if len(s.Bars) != 30 || len(s.Breaks) > rsMaxBreaks {
		t.Fatalf("%d bars, %d breaks", len(s.Bars), len(s.Breaks))
	}
	for i := 24; i < len(s.Bars); i++ { // the merged tail
		if s.Bars[i].X <= s.Bars[i-1].X {
			t.Errorf("run %d at x=%d is not right of run %d at x=%d: the merged segment lost its runs", s.Bars[i].Seq, s.Bars[i].X, s.Bars[i-1].Seq, s.Bars[i-1].X)
		}
	}
}

// RUN-COST (task #2784, D229): the figure above the strip is the SESSION's spend so far (a resumed session's total), said so, and it is given by the page's model, never added up from the runs
// (a run whose own cost is not known has none to add).
func TestTheStripTotalIsTheSessionsSpendSoFarNotTheRunsAddedUp(t *testing.T) {
	runs := []TranscriptRun{{ExecutionID: "a", CostUSD: 0.3, State: "completed"}, {ExecutionID: "b", CostUSD: 0.5, State: "completed"}}
	if o := string(runStripOf(runs, 0, 2.0)); !strings.Contains(o, "session cost $2.0000") {
		t.Errorf("with the session's total: %s", o)
	}
	if o := string(runStripOf(runs, 0, 0)); !strings.Contains(o, "session cost $0.8000") { // no session figure: only what the runs know
		t.Errorf("without it: %s", o)
	}
}
