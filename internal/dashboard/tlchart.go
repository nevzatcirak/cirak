package dashboard

import (
	"strconv"
	"strings"
	"time"
)

// ADR-023 A2 S2: the visual execution timeline of the session page. buildChart is a pure function from the page's execution rows and
// the clock to typed numbers and closed class names; the page template draws the SVG from them (html/template escapes every text and
// nothing here is ever converted to markup: no template.HTML, no string-built SVG, no style attribute).
//
// Honesty (ADR-031 section 4, S3 rule): an execution has NO state history, so a bar is coloured by its CURRENT state and a marker sits at a
// time the Bridge actually observed (a stall's ObservedAt) or at the bar's end when none is held.
const (
	// tlAxis is the width of the track's coordinate system (viewBox 0 0 1000 20); every bar x and width is an integer in 0..tlAxis.
	tlAxis = 1000
	// tlMinW is the narrowest bar, so an instant execution stays visible.
	tlMinW = 6
	// tlMarkW is the width of a marker.
	tlMarkW = 8
	// tlMaxWindow is the longest window of one session's chart (ADR-023 A2 section 3: at most the last 7 days).
	tlMaxWindow = 7 * 24 * time.Hour
)

// tlBar is one execution on the chart. Class is chosen from a closed map of states, never from received text.
type tlBar struct {
	ID, Anchor string
	Class      string // st-running, st-waiting, st-failed, st-interrupted, st-unknown, st-completed or st-submitting
	State      string // the state word shown in the row (colour is never the only signal)
	Title      string // the tooltip text (a <title> element, escaped by the template)
	Mark       string // "", "perm" (a square) or "stall" (a triangle)
	X, W       int
	MarkX      int // the left of the marker, inside the axis
	MarkMid    int // MarkX plus half the marker width (the apex of the triangle)
	MarkRight  int // MarkX plus the marker width
	Clipped    bool
}

// tlChart is the chart: bars (newest first, as the table), the two axis labels left of "now", and the summary the group carries.
type tlChart struct {
	Bars                  []tlBar
	AxisStart, AxisMiddle string
	Summary               string
}

// stateClasses maps the closed execution states to their chart classes.
var stateClasses = map[string]string{
	"submitting": "st-submitting", "running": "st-running", "waiting_for_permission": "st-waiting",
	"completed": "st-completed", "failed": "st-failed", "interrupted": "st-interrupted", "unknown": "st-unknown",
}

// anchorFor is the fragment id of an execution row: "exec-" plus the id with every character outside [A-Za-z0-9_-] replaced by "_", made
// unique by a numeric suffix when two ids collapse to the same text. The chart links and the table ids both use it.
func anchorFor(id string, seen map[string]bool) string {
	var b strings.Builder
	b.WriteString("exec-")
	for _, r := range id {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	base := b.String()
	a := base
	for n := 2; seen[a]; n++ {
		a = base + "-" + strconv.Itoa(n)
	}
	seen[a] = true
	return a
}

// scale maps an instant of the window to 0..tlAxis. span is positive and at most tlMaxWindow, so the product stays inside int64.
func scale(t, ws time.Time, span time.Duration) int {
	if t.Before(ws) {
		return 0
	}
	x := int((t.Sub(ws)*tlAxis + span/2) / span)
	if x > tlAxis {
		return tlAxis
	}
	return x
}

// buildChart returns nil when no execution has a start time. Rows keep their order (newest first).
func buildChart(rows []execRow, now time.Time) *tlChart {
	var ws time.Time
	for _, r := range rows {
		if r.startedAt.IsZero() {
			continue
		}
		if ws.IsZero() || r.startedAt.Before(ws) {
			ws = r.startedAt
		}
	}
	if ws.IsZero() {
		return nil
	}
	if now.Sub(ws) > tlMaxWindow {
		ws = now.Add(-tlMaxWindow)
	}
	span := now.Sub(ws)
	if span <= 0 { // every start is at or after now (clock skew, or an instant execution): a one-minute window ending now
		span = time.Minute
		ws = now.Add(-span)
	}
	c := &tlChart{AxisStart: durationText(span) + " ago", AxisMiddle: durationText(span/2) + " ago"}
	for _, r := range rows {
		if r.startedAt.IsZero() {
			continue
		}
		start, clipped := r.startedAt, false
		if start.Before(ws) {
			start, clipped = ws, true
		}
		end := now
		switch {
		case r.endedAt != nil:
			end = *r.endedAt
		case terminalState(r.State):
			end = r.updatedAt
		}
		if end.IsZero() || end.Before(start) {
			end = start
		}
		if end.After(now) {
			end = now
		}
		x := scale(start, ws, span)
		w := scale(end, ws, span) - x
		if w < tlMinW {
			w = tlMinW
		}
		if x+w > tlAxis { // never past the axis: the minimum width moves the bar left instead
			x = tlAxis - w
		}
		bar := tlBar{ID: r.ID, Anchor: r.Anchor, Class: stateClasses[r.State], State: r.StateLabel, X: x, W: w, Clipped: clipped}
		if bar.Class == "" {
			bar.Class = stateClasses["unknown"]
		}
		markAt := x + w
		switch {
		case r.Liveness != nil && r.Liveness.StallReason != "":
			bar.Mark = "stall"
			if t := r.Liveness.ObservedAt; !t.IsZero() && !t.Before(start) && !t.After(now) {
				markAt = scale(t, ws, span)
			}
		case r.State == "waiting_for_permission":
			bar.Mark = "perm"
		}
		if bar.Mark != "" {
			bar.MarkX = markAt - tlMarkW/2
			if bar.MarkX < x {
				bar.MarkX = x
			}
			if bar.MarkX > tlAxis-tlMarkW {
				bar.MarkX = tlAxis - tlMarkW
			}
			bar.MarkMid, bar.MarkRight = bar.MarkX+tlMarkW/2, bar.MarkX+tlMarkW
		}
		bar.Title = r.ID + ": " + r.StateLabel
		if r.Started != "" && r.Started != "-" {
			bar.Title += ", started " + r.Started
		}
		if r.Duration != "" && r.Duration != "-" {
			bar.Title += ", " + r.Duration
		}
		if clipped {
			bar.Title += "; began before the 7-day window"
		}
		switch bar.Mark {
		case "stall":
			bar.Title += "; a stall is suspected"
		case "perm":
			bar.Title += "; waiting for a permission"
		}
		bar.Title += " (state as of this page)"
		c.Bars = append(c.Bars, bar)
	}
	if len(c.Bars) == 0 {
		return nil
	}
	if len(c.Bars) == 1 {
		c.Summary = "1 execution of this session over the last " + durationText(span) + "; the bar links to its row in the table below"
	} else {
		c.Summary = strconv.Itoa(len(c.Bars)) + " executions of this session over the last " + durationText(span) + ", newest first; each bar links to its row in the table below"
	}
	return c
}
