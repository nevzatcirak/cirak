package dashboard

// ADR-041 slice T2: the run strip of the console transcript page (section 2.2). A pure renderer: StripRun values in, one HTML fragment
// out. It reads nothing from the history store (T1 maps a run model onto StripRun and adds the one call to the page), and it follows the
// ADR-023 A2 chart rules: the geometry is computed by buildRunStrip into typed numbers and closed class names, the fragment is drawn by
// an html/template from those numbers (no string-built SVG, no style attribute, no external URL, no script), colour is never the only
// signal (label and pattern per kind), and the table alternative is present, linked and carries the same runs.

import (
	"bytes"
	"html/template"
	"math"
	"sort"
	"strconv"
	"time"
)

// RunKind is the closed set of run kinds of section 2.2.
type RunKind string

const (
	RunDone       RunKind = "done"       // completed: solid, label "done"
	RunDenied     RunKind = "denied"     // ended on denial: striped, label "denied ×n"
	RunBootstrap  RunKind = "bootstrap"  // the create bootstrap: outlined, label "bootstrap"
	RunUnresolved RunKind = "unresolved" // dotted, label "unresolved"
)

// StripRun is one Cirak run. Seq is the 1-based run number (the anchor of the run in the transcript is "#run-<Seq>"); a zero Start means
// the start was not recorded (the run is listed in the table and not drawn); a zero End means the run has no recorded end (drawn as an
// instant). Cost is already formatted text, empty when not recorded.
type StripRun struct {
	Seq        int
	Start, End time.Time
	Kind       RunKind
	Denials    int
	Cost       string
}

// StripTotals are the figures above the strip; an empty text is shown as "not recorded" (section 3: never a guess).
type StripTotals struct{ Cost, Tokens string }

const (
	// rsAxis is the pixel width of the track: the SVG is drawn at width 1000 with viewBox 1000, so one unit is one px and the 6 px minimum is real.
	rsAxis = 1000
	// rsMinW is the narrowest bar, in px.
	rsMinW = 6
	// rsBreakW is the width of the break mark that replaces a gap.
	rsBreakW = 16
	// rsGap is the longest gap drawn to scale: a longer one is replaced by one break mark.
	rsGap = 15 * time.Minute
	// rsMaxBreaks caps the break marks, so the bars always keep at least rsAxis - rsMaxBreaks*rsBreakW px: past it the smallest gaps are drawn to scale.
	rsMaxBreaks = 20
	// rsMaxRuns bounds the drawn runs and the table rows (the executions bound, maxDetailRows); the rest is counted in a line.
	rsMaxRuns = maxDetailRows
)

// stripPair is the colour pair of a kind: the token its bar draws with and the 3:1 non-text floor it must meet against the page surfaces
// in both themes (A2: non-text 3:1). The class and the token are pinned by a test against the stylesheet.
type stripPair struct {
	Kind  RunKind
	Class string
	Token string
	Floor float64
}

// runStripPairs lists every kind's pair. Done is solid (--ok), denied is striped (--error), bootstrap is outlined (--info) and unresolved
// is dotted (--warn); each is also told apart by its label and its pattern.
var runStripPairs = []stripPair{
	{RunDone, "rs-done", "--ok", 3},
	{RunDenied, "rs-denied", "--error", 3},
	{RunBootstrap, "rs-bootstrap", "--info", 3},
	{RunUnresolved, "rs-unresolved", "--warn", 3},
}

func stripClass(k RunKind) (RunKind, string) {
	for _, p := range runStripPairs {
		if p.Kind == k {
			return k, p.Class
		}
	}
	return RunUnresolved, "rs-unresolved" // an unknown kind is never drawn as a success
}

type stripBar struct {
	Seq        int
	Class      string
	Pattern    string // "solid", "stripe", "outline" or "dot": the second channel, also named in the markup
	X, W       int
	Label      string // the visible and spoken label: "run 3, denied ×2, 41 s"
	KindWord   string // the visible kind word: "done", "denied ×2", "bootstrap", "unresolved"
	Href       string
	Title      string
	DurationTx string
}

type stripBreak struct {
	X     int
	Title string
}

type stripRow struct {
	Seq                             int
	KindWord, Start, Duration, Cost string
	Denials                         int
	Anchor                          string
	Drawn                           bool
	Bar                             stripBar
}

// runStrip is the typed model the template draws.
type runStrip struct {
	Bars                []stripBar
	Breaks              []stripBreak
	Rows                []stripRow
	More                int // runs over the bound, not drawn and not listed
	Total, Cost, Tokens string
	AxisStart, AxisEnd  string
	Summary             string
	Axis                int
	MinW                int
}

func rsPlural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// buildRunStrip is the pure geometry. The axis is linear over the time the runs cover; a gap longer than rsGap between the end of
// everything so far and the next start is replaced by one rsBreakW break mark, so a session that lasted days stays readable.
func buildRunStrip(runs []StripRun, totals StripTotals) *runStrip {
	if len(runs) == 0 {
		return nil
	}
	s := &runStrip{Axis: rsAxis, MinW: rsMinW}
	if len(runs) > rsMaxRuns {
		s.More = len(runs) - rsMaxRuns
		runs = runs[:rsMaxRuns]
	}
	type nrun struct {
		StripRun
		idx        int
		start, end time.Time
		hasStart   bool
	}
	ns := make([]nrun, len(runs))
	var order []int
	var total time.Duration
	for i, r := range runs {
		n := nrun{StripRun: r, idx: i, start: r.Start, end: r.End, hasStart: !r.Start.IsZero()}
		if n.end.Before(n.start) || n.end.IsZero() {
			n.end = n.start
		}
		ns[i] = n
		if n.hasStart {
			order = append(order, i)
			total += n.end.Sub(n.start)
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return ns[order[a]].start.Before(ns[order[b]].start) })

	// Segments of the axis: runs whose gap to the segment so far is at most rsGap. Each keeps the runs it holds.
	type seg struct {
		from, to time.Time
		off      float64 // the left of the segment in px
		w        float64
		members  []int
	}
	var segs []seg
	for _, i := range order {
		n := ns[i]
		if len(segs) == 0 || n.start.Sub(segs[len(segs)-1].to) > rsGap {
			segs = append(segs, seg{from: n.start, to: n.end})
		} else if n.end.After(segs[len(segs)-1].to) {
			segs[len(segs)-1].to = n.end
		}
		segs[len(segs)-1].members = append(segs[len(segs)-1].members, i)
	}
	// At most rsMaxBreaks break marks (F1348 P2-1): while there are more segments, the two with the smallest gap between them are merged
	// and that gap is drawn to scale, so the bars always keep at least rsAxis - rsMaxBreaks*rsBreakW px and no mark leaves the axis.
	for len(segs) > rsMaxBreaks+1 {
		best := 0
		for k := 1; k < len(segs)-1; k++ {
			if segs[k+1].from.Sub(segs[k].to) < segs[best+1].from.Sub(segs[best].to) {
				best = k
			}
		}
		a, b := segs[best], segs[best+1]
		if b.to.After(a.to) {
			a.to = b.to
		}
		a.members = append(a.members, b.members...)
		segs = append(segs[:best], append([]seg{a}, segs[best+2:]...)...)
	}
	segOf := make(map[int]int, len(order))
	for si, g := range segs {
		for _, i := range g.members {
			segOf[i] = si
		}
	}
	if len(segs) > 0 {
		var active time.Duration
		for _, g := range segs {
			d := g.to.Sub(g.from)
			if d < time.Second {
				d = time.Second
			}
			active += d
		}
		usable := float64(rsAxis - (len(segs)-1)*rsBreakW)
		off := 0.0
		for i := range segs {
			d := segs[i].to.Sub(segs[i].from)
			if d < time.Second {
				d = time.Second
			}
			segs[i].off = off
			segs[i].w = usable * float64(d) / float64(active)
			off += segs[i].w
			if i < len(segs)-1 {
				gap := segs[i+1].from.Sub(segs[i].to)
				s.Breaks = append(s.Breaks, stripBreak{X: int(math.Round(off)), Title: "gap of " + durationText(gap) + " not drawn to scale"})
				off += rsBreakW
			}
		}
		s.AxisStart = segs[0].from.UTC().Format("2006-01-02 15:04:05") + " UTC"
		s.AxisEnd = segs[len(segs)-1].to.UTC().Format("2006-01-02 15:04:05") + " UTC"
	}
	xOf := func(t time.Time, si int) float64 {
		g := segs[si]
		d := g.to.Sub(g.from)
		if d < time.Second {
			d = time.Second
		}
		if t.Before(g.from) {
			t = g.from
		}
		return g.off + g.w*float64(t.Sub(g.from))/float64(d)
	}

	for i, n := range ns {
		kind, class := stripClass(n.Kind)
		word := string(kind)
		if kind == RunDenied {
			word = "denied ×" + strconv.Itoa(max(n.Denials, 0))
		}
		dur := "not recorded"
		if n.hasStart {
			dur = durationText(n.end.Sub(n.start))
		}
		if n.Seq <= 0 { // T1 numbers runs from 1: a missing number falls back to the position, so the anchor stays in step
			n.Seq = i + 1
		}
		anchor := "run-" + strconv.Itoa(n.Seq)
		row := stripRow{Seq: n.Seq, KindWord: word, Duration: dur, Cost: "not recorded", Start: "not recorded", Denials: max(n.Denials, 0), Anchor: anchor}
		if n.Cost != "" {
			row.Cost = n.Cost
		}
		if n.hasStart {
			row.Start = n.start.UTC().Format("2006-01-02 15:04:05") + " UTC"
			si := segOf[i]
			x := int(math.Round(xOf(n.start, si)))
			w := int(math.Round(xOf(n.end, si))) - x
			if w < rsMinW {
				w = rsMinW
			}
			if x+w > rsAxis { // never past the axis: the minimum width moves the bar left
				x = rsAxis - w
			}
			pat := map[RunKind]string{RunDone: "solid", RunDenied: "stripe", RunBootstrap: "outline", RunUnresolved: "dot"}[kind]
			label := "run " + strconv.Itoa(n.Seq) + ", " + word + ", " + dur
			row.Drawn = true
			row.Bar = stripBar{Seq: n.Seq, Class: class, Pattern: pat, X: x, W: w, Label: label, KindWord: word, Href: "#" + anchor, Title: label, DurationTx: dur}
		}
		s.Rows = append(s.Rows, row)
	}
	// Bars are listed in run order, one row per run; the unplaced runs (no start) are only in the table.
	for _, r := range s.Rows {
		if r.Drawn {
			s.Bars = append(s.Bars, r.Bar)
		}
	}
	s.Total = durationText(total)
	s.Cost, s.Tokens = "not recorded", "not recorded"
	if totals.Cost != "" {
		s.Cost = totals.Cost
	}
	if totals.Tokens != "" {
		s.Tokens = totals.Tokens
	}
	s.Summary = strconv.Itoa(len(s.Rows)) + rsPlural(len(s.Rows), " run", " runs") + ", " + s.Total + " in total"
	return s
}

// runStripTmpl draws the model. Every dynamic value is a typed number, a closed class or pattern word, or text that html/template escapes;
// the hrefs are built here from the run number, never from received text.
var runStripTmpl = template.Must(template.New("runstrip").Parse(`<section class="run-strip" aria-labelledby="rs-title">
<h2 id="rs-title">Runs</h2>
<p class="rs-totals">{{.Summary}} · session cost {{.Cost}} · tokens {{.Tokens}}</p>
<svg class="rs-defs" width="0" height="0" aria-hidden="true" focusable="false"><defs><pattern id="rs-stripe" width="6" height="6" patternUnits="userSpaceOnUse" patternTransform="rotate(45)"><line class="rs-stripe-line" x1="0" y1="0" x2="0" y2="6"/></pattern><pattern id="rs-dot" width="4" height="4" patternUnits="userSpaceOnUse"><circle class="rs-dot-mark" cx="2" cy="2" r="1"/></pattern></defs></svg>
<div class="rs-scroll" role="group" aria-label="Run strip, {{.Summary}}">
{{if .Bars}}<svg class="rs-axis" width="{{.Axis}}" height="14" viewBox="0 0 {{.Axis}} 14" focusable="false" aria-hidden="true"><line class="rs-base" x1="0" y1="7" x2="{{.Axis}}" y2="7"/>{{range .Breaks}}<path class="rs-break" d="M{{.X}} 0 l6 7 l-6 7"><title>{{.Title}}</title></path>{{end}}</svg>
<div class="rs-ticks"><span>{{.AxisStart}}</span><span>{{.AxisEnd}}</span></div>
<ol class="rs-rows">{{range .Bars}}<li class="rs-row"><span class="rs-label">run {{.Seq}}</span><svg class="rs-track" width="{{$.Axis}}" height="20" viewBox="0 0 {{$.Axis}} 20" focusable="false"><line class="rs-base" x1="0" y1="10" x2="{{$.Axis}}" y2="10"/><a href="{{.Href}}" aria-label="{{.Label}}"><title>{{.Title}}</title><rect class="{{.Class}}" data-pattern="{{.Pattern}}" x="{{.X}}" y="3" width="{{.W}}" height="14"/></a></svg><span class="rs-kind">{{.KindWord}}</span></li>{{end}}</ol>
{{else}}<p class="rs-none">No run has a recorded start, so none is drawn; see the table.</p>{{end}}
</div>
{{if .More}}<p class="rs-more">and {{.More}} more {{if eq .More 1}}run{{else}}runs{{end}} not shown</p>{{end}}
<details class="rs-details" id="rs-table"><summary>Runs as a table</summary>
<table class="rs-table"><caption>Runs of the session</caption><thead><tr><th scope="col">Run</th><th scope="col">Kind</th><th scope="col">Start</th><th scope="col">Duration</th><th scope="col">Cost</th><th scope="col">Denials</th></tr></thead><tbody>{{range .Rows}}<tr><th scope="row"><a href="#{{.Anchor}}">run {{.Seq}}</a></th><td>{{.KindWord}}</td><td>{{.Start}}</td><td>{{.Duration}}</td><td>{{.Cost}}</td><td>{{.Denials}}</td></tr>{{end}}</tbody></table></details>
</section>`))

// RenderRunStrip is the one call T1 adds to the page: the run strip, its totals and its table alternative, as one fragment. It returns
// the empty fragment for no runs. The result is the output of an html/template over typed values, so it is safe to place in a page.
func RenderRunStrip(runs []StripRun, totals StripTotals) template.HTML {
	s := buildRunStrip(runs, totals)
	if s == nil {
		return ""
	}
	var b bytes.Buffer
	if err := runStripTmpl.Execute(&b, s); err != nil {
		return ""
	}
	return template.HTML(b.String())
}
