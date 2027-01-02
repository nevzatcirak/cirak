package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ADR-023 A2 slice S4: the Overview at /. Three regions (section 2), no more: the hero figure with its stacked state
// bar, the fleet timeline of the last 24 hours, and the repositories table. Every region is server-rendered from the
// same read-only Source as the rest of the dashboard; the JSON twin /api/state/overview carries the hero, the state-bar
// counts and the repositories (the fleet timeline is HTML-only: its per-lane bars are presentation, and the twin's
// window_empty flag carries its empty state). The redactor and the caps run once, so a planted secret never reaches the
// HTML or the JSON. No donut, no KPI tiles, no new script, no new colour: every fill is an existing tone token through a class.

// overviewWindow is the fleet and state-bar window of the Overview (ADR-023 A2 section 2: "the last 24 hours").
const overviewWindow = 24 * time.Hour

// Fleet bounds (ADR-023 A2 section 3): at most 12 lanes and 200 bars; the rest is counted in a line.
const (
	fleetMaxLanes = 12
	fleetMaxBars  = 200
)

// ---- the five buckets of the stacked state bar ---------------------------------------------------------------

// The stacked bar is "executions by current state" (section 4) reduced to exactly five buckets, a complete partition
// of the seven execution states so the five counts always sum to the executions in the window (section 8). A stalled
// execution (state running with a liveness stall reason) is split out of running, as the hero lists it separately;
// submitting folds into running, and interrupted and unknown fold into failed ("did not complete successfully").
var stateBucketOrder = []string{"running", "waiting", "stalled", "completed", "failed"}

var stateBucketInfo = map[string]chip{
	"running":   {Label: "running", Tone: "info", Raw: "running"},
	"waiting":   {Label: "waiting", Tone: "secondary", Raw: "waiting"},
	"stalled":   {Label: "stalled", Tone: "warn", Raw: "stalled"},
	"completed": {Label: "completed", Tone: "ok", Raw: "completed"},
	"failed":    {Label: "failed", Tone: "error", Raw: "failed"},
}

func bucketKey(e Execution) string {
	switch normExecutionState(e.State) {
	case "waiting_for_permission":
		return "waiting"
	case "completed":
		return "completed"
	case "running":
		if e.Liveness != nil && e.Liveness.StallReason != "" {
			return "stalled"
		}
		return "running"
	case "submitting":
		return "running"
	default: // failed, interrupted, unknown
		return "failed"
	}
}

// stateBucket is one of the five buckets: its closed key, its label, the tone that picks the fill, and its count.
type stateBucket struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Tone  string `json:"tone"`
	Count int    `json:"count"`
	// Href is the HTML link of the legend item (the Sessions page for a session state, the Executions page for an outcome); "" draws
	// no link. It is not part of the JSON twin.
	Href string `json:"-"`
}

// overviewBuckets counts the executions of the last 24 hours into the five buckets. An execution counts when its
// Updated (the state-observation time; Started when Updated is absent) is inside [now-overviewWindow, now]; the counts
// are a partition, so their sum equals the number of executions counted.
func overviewBuckets(execs []Execution, now time.Time) []stateBucket {
	counts := map[string]int{}
	inWindow := 0
	for _, e := range execs {
		t := e.Updated
		if t.IsZero() {
			t = e.Started
		}
		if t.IsZero() || t.Before(now.Add(-overviewWindow)) || t.After(now) {
			continue
		}
		counts[bucketKey(e)]++
		inWindow++
	}
	out := make([]stateBucket, 0, len(stateBucketOrder))
	for _, k := range stateBucketOrder {
		info := stateBucketInfo[k]
		out = append(out, stateBucket{Key: k, Label: info.Label, Tone: info.Tone, Count: counts[k]})
	}
	return out
}

// legendHref is the link of one legend item: running, waiting and stalled executions belong to sessions that the Sessions page can
// filter by state (a stalled execution is a running session); completed and failed are outcomes, so they lead to the Executions page.
func legendHref(key string, archived bool) string {
	switch key {
	case "running", "stalled":
		return sessionsHref("", "running", archived)
	case "waiting":
		return sessionsHref("", "waiting_for_permission", archived)
	case "completed", "failed":
		if archived {
			return "/executions?archived=1"
		}
		return "/executions"
	}
	return ""
}

// linkLegend gives every legend item with executions its link; an item with a zero count has nothing to open.
func linkLegend(buckets []stateBucket, archived bool) {
	for i := range buckets {
		if buckets[i].Count > 0 {
			buckets[i].Href = legendHref(buckets[i].Key, archived)
		}
	}
}

// stateBar is the stacked horizontal bar: the five segments, each a share of the whole (viewBox 0 0 1000 16), zero-based,
// and the total of the five counts. nil when no execution is in the window.
type stateBar struct {
	Segments []stateBarSeg
	Total    int
}

type stateBarSeg struct {
	Key   string
	Class string // ob-running, ob-waiting, ... (a token fill, never a colour literal)
	X, W  int
}

// buildStateBar lays the buckets out zero-based over 1000 units; the last segment absorbs the rounding so the segments
// sum to exactly 1000 and the bar never overflows.
func buildStateBar(buckets []stateBucket) *stateBar {
	total := 0
	for _, b := range buckets {
		total += b.Count
	}
	if total == 0 {
		return nil
	}
	sb := &stateBar{Total: total, Segments: []stateBarSeg{}}
	x := 0
	for i, b := range buckets {
		w := b.Count * 1000 / total
		if i == len(buckets)-1 {
			w = 1000 - x // the last segment takes the remainder
		}
		sb.Segments = append(sb.Segments, stateBarSeg{Key: b.Key, Class: "ob-" + b.Key, X: x, W: w})
		x += w
	}
	return sb
}

// ---- the hero -------------------------------------------------------------------------------------------------

type overviewHero struct {
	// Running is the hero figure: the number of executions currently running and not stalled (stalled is its own count).
	Running int
	// Waiting and Stalled are the qualifier counts ("N waiting for a permission, N stalled"); each may be zero.
	Waiting int
	Stalled int
	// Qualifier is the worded qualifier beside the figure ("1 waiting for a permission, 1 stalled"); "" when neither applies.
	Qualifier string
	// Empty marks "no executions since the Bridge started": the figure cannot be computed.
	Empty bool
	// Href is the link of the figure: the running sessions on the Sessions page.
	Href string
}

// qualifier is the worded qualifier beside the figure ("1 waiting for a permission, 1 stalled"); "" when neither applies.
func (h overviewHero) qualifier() string {
	var parts []string
	if h.Waiting > 0 {
		parts = append(parts, countWord(h.Waiting, "waiting for a permission"))
	}
	if h.Stalled > 0 {
		parts = append(parts, countWord(h.Stalled, "stalled"))
	}
	return strings.Join(parts, ", ")
}

func countWord(n int, what string) string {
	return strconv.Itoa(n) + " " + what
}

func buildHero(execs []Execution) overviewHero {
	h := overviewHero{}
	if len(execs) == 0 {
		h.Empty = true
		return h
	}
	for _, e := range execs {
		switch normExecutionState(e.State) {
		case "running":
			if e.Liveness != nil && e.Liveness.StallReason != "" {
				h.Stalled++
			} else {
				h.Running++
			}
		case "waiting_for_permission":
			h.Waiting++
		}
	}
	h.Qualifier = h.qualifier()
	return h
}

// ---- the fleet timeline ---------------------------------------------------------------------------------------

// fleetBar is one execution on a lane. Class is the closed state class; X and W are inside the 1000-unit axis. Clipped
// marks a bar that began before the 24-hour window (its left edge is the window start, with a notch).
type fleetBar struct {
	Class   string
	X, W    int
	Clipped bool
	Title   string // the tooltip text, escaped by the template
}

// fleetLane is one session of the fleet: its label (repository-relative name + title), the session state word (colour is
// never the only signal), the detail link, and one bar per execution in the window.
type fleetLane struct {
	Repo       string
	Title      string
	Href       string
	State      string
	StateLabel string
	StateClass string
	Bars       []fleetBar
}

// fleetChart is the fleet timeline: the lanes (grouped by repository), the two axis labels left of "now", and the summary.
type fleetChart struct {
	Lanes                 []fleetLane
	AxisStart, AxisMiddle string
	Summary               string
	MoreSessions          string // "and N more sessions", when the lane cap bites
}

// fleetSession is the session identity a lane and a repository row share, taken from the already-redacted rows.
type fleetSession struct {
	root          string
	lifecycleRoot string
	rootLabel     string // the disambiguated group label (rootLabels), so a lane never shows an ambiguous heading
	title         string
	href          string
	state         string
}

// buildFleet groups the executions of the last 24 hours into one lane per session (grouped and ordered by repository),
// with one bar per execution, capped at fleetMaxLanes lanes and fleetMaxBars bars. A bar that began before the window
// is clipped at the left (its title says so). The axis is zero-based over the whole window. rows are the redacted,
// capped session rows of listRows, so a session title or root reaches the chart only through the redactor and the caps.
func buildFleet(execs []Execution, rows []sessionRow, now time.Time) *fleetChart {
	if len(execs) == 0 {
		return nil
	}
	ws := now.Add(-overviewWindow)
	span := now.Sub(ws)

	// The session identity of every execution's qualified ID (the same split the /executions page uses).
	sess := map[string]fleetSession{}
	for _, r := range rows {
		q := r.Harness + ":" + r.ID
		sess[q] = fleetSession{root: r.Root, lifecycleRoot: r.LifecycleRoot, rootLabel: r.RootLabel, title: r.Title,
			href: r.Href, state: r.State}
	}

	// One lane per session, executions in the window, grouped by repository (root) then session ID.
	type laneAcc struct {
		q    string
		bars []fleetBar
	}
	laneByQ := map[string]*laneAcc{}
	var laneOrder []*laneAcc
	add := func(q string, e Execution) {
		l := laneByQ[q]
		if l == nil {
			l = &laneAcc{q: q}
			laneByQ[q] = l
			laneOrder = append(laneOrder, l)
		}
		l.bars = append(l.bars, fleetBarFor(e, ws, now, span))
	}
	bars := 0
	for _, e := range execs {
		t := e.Started
		if t.IsZero() {
			continue
		}
		if t.After(now) {
			continue
		}
		// An execution overlaps the window when it ends at or after the window start: a non-terminal one runs to now, a
		// terminal one uses Ended (or Updated). A terminal execution that began before the window but ended inside it is
		// drawn as a clipped bar (its left edge is the window start, with a notch).
		end := e.Ended
		if end == nil && terminalState(normExecutionState(e.State)) {
			end = &e.Updated
		}
		if end != nil && !end.IsZero() && end.Before(ws) {
			continue
		}
		if bars >= fleetMaxBars {
			break
		}
		// A lane needs the session's redacted, capped row (title, root, state, link). An execution of a session
		// beyond the 200-row list cap has no row, so it is not drawn: the Overview must not leak a session the
		// Sessions page caps out (the execution itself still appears on /executions, which lists the full scope).
		if _, listed := sess[e.SessionID]; !listed {
			continue
		}
		add(e.SessionID, e)
		bars++
	}
	sort.SliceStable(laneOrder, func(i, j int) bool {
		ri, rj := sess[laneOrder[i].q].root, sess[laneOrder[j].q].root
		if ri != rj {
			return ri < rj
		}
		return laneOrder[i].q < laneOrder[j].q
	})

	c := &fleetChart{AxisStart: "24 h ago", AxisMiddle: "12 h ago"}
	for _, l := range laneOrder {
		if len(c.Lanes) >= fleetMaxLanes {
			c.MoreSessions = "and " + strconv.Itoa(len(laneOrder)-len(c.Lanes)) + " more sessions"
			break
		}
		f := sess[l.q]
		lane := fleetLane{Repo: f.rootLabel, Title: f.title, Href: f.href,
			State: f.state, StateLabel: stateChip(f.state).Label, StateClass: chipClass(stateChip(f.state).Tone), Bars: l.bars}
		if lane.Title == "" {
			// The label is repository + title; without a title the ID stands in.
			if _, id, ok := splitSessionID(l.q); ok {
				lane.Title = truncRunes(id, 128)
			}
		}
		c.Lanes = append(c.Lanes, lane)
	}
	c.Summary = strconv.Itoa(len(c.Lanes)) + " sessions with " + strconv.Itoa(bars) + " executions over the last 24 hours, grouped by repository"
	return c
}

// fleetBarFor lays one execution's bar on the shared 24-hour axis. A bar that began before the window is clipped at the
// left (the notch is drawn by the template from Clipped; here the title records it).
func fleetBarFor(e Execution, ws, now time.Time, span time.Duration) fleetBar {
	start := e.Started
	clipped := false
	if start.Before(ws) {
		start, clipped = ws, true
	}
	end := now
	switch {
	case e.Ended != nil:
		end = *e.Ended
	case terminalState(normExecutionState(e.State)):
		end = e.Updated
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
	if x+w > tlAxis {
		x = tlAxis - w
	}
	state := normExecutionState(e.State)
	class := stateClasses[state]
	if class == "" {
		class = stateClasses["unknown"]
	}
	bar := fleetBar{Class: class, X: x, W: w, Clipped: clipped, Title: e.ID + ": " + stateChip(state).Label}
	if !e.Started.IsZero() {
		bar.Title += ", started " + fmtTime(e.Started)
	}
	if clipped {
		bar.Title += "; began before the 24-hour window"
	}
	bar.Title += " (state as of this page)"
	return bar
}

// ---- the repositories table -----------------------------------------------------------------------------------

// overviewRepo is one row of the repositories table: the repository (root) name, its sessions as state labels, the
// newest last activity, and the "Open in VS Code" link of the newest listed session when the console's deep link is
// configured for its root.
type overviewRepo struct {
	Name     string
	Href     string // the Sessions page filtered to this repository (RepoKey of the root)
	Root     string // the full root (the Name is the label, relative to the lifecycle root)
	Anchor   string
	Sessions []overviewRepoSession
	// StateChips are the sessions counted per state ("2 idle · 1 running"), one chip per state in a canonical order;
	// the HTML table renders these, the JSON twin renders Sessions. A repository whose sessions share one state has a
	// single chip with that count (never one chip per session).
	StateChips []overviewRepoState
	LastISO    string
	LastAbs    string
	LastRel    string // HTML only
	CodeHref   string
}

// overviewRepoSession is one session of a repository: a state label with its detail link (the JSON twin's sessions).
type overviewRepoSession struct {
	ID         string
	Href       string
	State      string
	StateLabel string
	StateClass string
}

// overviewRepoState is one per-state count of a repository's sessions ("2 idle"): the sentence-case label, the count
// and the state chip class (the raw closed word stays in the title).
type overviewRepoState struct {
	Label string
	Count int
	Class string
	Raw   string
	Href  string // the Sessions page filtered to this repository and state ("" when the state has no filter word)
}

// repoStateOrder is the canonical order of the per-state counts in the repositories table, so the chips are
// deterministic; a state outside it sorts last by its label.
var repoStateOrder = []string{"running", "waiting_for_permission", "idle", "submitting", "completed", "failed", "interrupted", "unknown", "archived"}

// repoStateCounts folds a per-state session count into the ordered chip list of the repositories table.
func repoStateCounts(counts map[string]int, repoKey string, archived bool) []overviewRepoState {
	out := make([]overviewRepoState, 0, len(counts))
	seen := map[string]bool{}
	for _, s := range repoStateOrder {
		if n, ok := counts[s]; ok {
			c := stateChip(s)
			out = append(out, overviewRepoState{Label: c.Label, Count: n, Class: chipClass(c.Tone), Raw: s, Href: stateHref(repoKey, s, archived)})
			seen[s] = true
		}
	}
	var rest []string
	for s := range counts {
		if !seen[s] {
			rest = append(rest, s)
		}
	}
	sort.Strings(rest)
	for _, s := range rest {
		c := stateChip(s)
		out = append(out, overviewRepoState{Label: c.Label, Count: counts[s], Class: chipClass(c.Tone), Raw: s, Href: stateHref(repoKey, s, archived)})
	}
	return out
}

// stateHref is the Sessions link of one repository and one state word, or "" when the word is not a state filter (only the four
// session states are; a chip of any other word is drawn without a link rather than with one that would show everything).
func stateHref(repoKey, state string, archived bool) string {
	if _, ok := CanonicalStateFilter(state); !ok {
		return ""
	}
	return sessionsHref(repoKey, state, archived)
}

// buildRepos groups the sessions by their root into repository rows, ordered by newest activity, newest first. A
// session with no root forms the "No repository path" group. The repository name is the same consistent label the
// sessions list uses (the root relative to the lifecycle root).
func buildRepos(rows []sessionRow, codeLink func(admittedRoots []string, root string) (string, bool), archived bool) []overviewRepo {
	byRoot := map[string][]sessionRow{}
	var order []string
	for _, r := range rows {
		if _, ok := byRoot[r.Root]; !ok {
			order = append(order, r.Root)
		}
		byRoot[r.Root] = append(byRoot[r.Root], r)
	}
	admitted := make([]string, 0, len(rows))
	for _, r := range rows {
		admitted = append(admitted, r.Root)
	}
	out := make([]overviewRepo, 0, len(order))
	for _, root := range order {
		list := byRoot[root]
		key := RepoKey(root)
		grp := overviewRepo{Name: list[0].RootLabel, Root: root, Anchor: "ov-repo-" + strconv.Itoa(len(out)+1), Href: sessionsHref(key, "", archived)}
		newest := ""
		var newestRow *sessionRow
		counts := map[string]int{}
		for i := range list {
			r := &list[i]
			grp.Sessions = append(grp.Sessions, overviewRepoSession{ID: r.ID, Href: r.Href, State: r.State,
				StateLabel: r.StateLabel, StateClass: r.StateClass})
			counts[r.State]++
			if r.LastISO >= newest && r.LastISO != "" {
				newest, newestRow = r.LastISO, r
			}
		}
		grp.StateChips = repoStateCounts(counts, key, archived)
		if newestRow != nil {
			grp.LastISO, grp.LastAbs = newestRow.LastISO, newestRow.LastActivity
		}
		// The link belongs to the repository, not to a session with a recorded activity: every row of the group has this root (a Claude session run in a
		// terminal has no recorded activity, and its repository still opens in VS Code, task #1099).
		if codeLink != nil {
			if href, ok := codeLink(admitted, root); ok {
				grp.CodeHref = href
			}
		}
		out = append(out, grp)
	}
	return out
}

// ---- the handler and the JSON twin ---------------------------------------------------------------------------

type overviewView struct {
	Hero          overviewHero
	StateBar      *stateBar
	StateBarTotal int
	Legend        []stateBucket
	Fleet         *fleetChart
	Repos         []overviewRepo
	Agents        []overviewAgent // D78: the configured agent workspaces with sessions, apart from Repos
	Caption       string          // "since the Bridge started, newest 200 executions"
	// WindowEmpty marks "executions exist, but none were observed in the last 24 hours" (the state bar is empty): the
	// hero still shows "0 running now", and the state-bar region draws a worded empty state instead of a blank bar.
	WindowEmpty bool
	// FleetEmpty marks the fleet region's own empty state (no lane overlaps the 24-hour window), independent of the
	// state bar: a stuck non-terminal execution that began before the window still fills a fleet lane.
	FleetEmpty bool
	// Editor marks whether the repositories table draws its "Editor" column (the "Open in VS Code" deep link): the
	// column exists only when the console's deep link is configured (Options.CodeLink is non-nil), the same rule as the
	// session page (ADR-031 S5). An empty column is never drawn (A1.10 item 1).
	Editor bool
	// rows are the session rows the page was built from (CONSOLE-S4: Home's first block reads them); never in the JSON.
	rows []sessionRow
}

// overviewHandler serves the Overview at / (ADR-023 A2 S4, D50). /sessions keeps the grouped list.
func (d *dash) overviewHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		p := page{Title: langFrom(ctx).T("home.title"), Active: "overview", OverviewPage: true}
		p.RefreshHref = "/"
		if _, none := d.src.(NullSource); none {
			p.State = &stateBlock{Class: "state", Heading: langFrom(ctx).T("health.nosource.h"), Text: langFrom(ctx).T("health.nosource")}
			d.render(ctx, w, http.StatusOK, p)
			return
		}
		now := d.now().UTC()
		ov, err := d.buildOverview(ctx)
		if err != nil {
			p.State = &stateBlock{Class: "state state--error", Heading: "Data source unavailable",
				Text: "The Bridge could not read its own state just now. Nothing was changed. Try again in a few seconds.", LinkHref: "/", LinkText: "Try again"}
			d.unavailablePage(ctx, w, p)
			return
		}
		p.Overview = ov
		p.Home = d.buildHome(ctx, ov.rows, now, homeQuery{Project: r.URL.Query().Get("project"), All: r.URL.Query().Get("all") == "1"})
		p.Home.live = d.projects != nil && len(p.Home.Rows)+len(p.Home.Working)+len(p.Home.Finished)+len(p.Home.Last)+len(p.Home.Ready) > 0
		p.Waits, p.waitsExact = p.Home.Total, true
		d.waits.put(d.now(), countWaits(ov.rows), p.Home.merges, p.Home.mergesKnown) // both parts, so that every page says what Home says (D241)
		for i := range p.Overview.Repos {
			p.Overview.Repos[i].LastRel = relTimeISO(now, p.Overview.Repos[i].LastISO)
		}
		for i := range p.Overview.Agents {
			p.Overview.Agents[i].LastRel = relTimeISO(now, p.Overview.Agents[i].LastISO)
		}
		p.StatusISO, p.StatusAbs, p.StatusRel = isoTime(now), fmtTime(now), relTime(now, now)
		d.render(ctx, w, http.StatusOK, p)
	})
}

// buildOverview assembles the overview from the sessions and the executions. It is shared by the HTML handler and the
// JSON twin so both carry the same redacted, capped data (the JSON skips the clock-dependent text).
func (d *dash) buildOverview(ctx context.Context) (overviewView, error) {
	sessions, err := d.src.Sessions(ctx)
	if err != nil {
		return overviewView{}, err
	}
	execs, err := d.src.Executions(ctx)
	if err != nil {
		return overviewView{}, err
	}
	capped := len(execs) > maxExecListRows
	if capped {
		execs = execs[:maxExecListRows]
	}
	now := d.now().UTC()
	ov := overviewView{}
	archived := ArchivedShown(ctx)
	ov.Hero = buildHero(execs)
	if !ov.Hero.Empty && ov.Hero.Running > 0 { // a figure of zero has no running session to open
		ov.Hero.Href = sessionsHref("", "running", archived)
	}
	ov.Legend = overviewBuckets(execs, now)
	linkLegend(ov.Legend, archived)
	ov.StateBar = buildStateBar(ov.Legend)
	if ov.StateBar != nil {
		ov.StateBarTotal = ov.StateBar.Total
	}
	rows, _ := d.listRows(sessions)
	ov.rows = rows
	ov.Fleet = buildFleet(execs, rows, now)
	repoRows, agentRows := splitAgentRows(rows)
	ov.Repos = buildRepos(repoRows, d.codeLink, archived)
	ov.Agents = buildAgents(agentRows, d.codeLink, archived)
	ov.WindowEmpty = !ov.Hero.Empty && ov.StateBar == nil
	ov.FleetEmpty = !ov.Hero.Empty && (ov.Fleet == nil || len(ov.Fleet.Lanes) == 0)
	ov.Editor = d.codeLink != nil
	ov.Caption = "since the Bridge started"
	if capped {
		ov.Caption += ", newest 200 executions"
	}
	return ov, nil
}

// ---- the JSON twin --------------------------------------------------------------------------------------------

type apiOverviewHero struct {
	Running int  `json:"running"`
	Waiting int  `json:"waiting"`
	Stalled int  `json:"stalled"`
	Empty   bool `json:"empty,omitempty"`
}

type apiOverviewRepo struct {
	Name         string               `json:"name"`
	Sessions     []apiOverviewSession `json:"sessions"`
	LastActivity string               `json:"last_activity,omitempty"`
}

type apiOverviewAgent struct {
	Label        string               `json:"label"`
	Project      string               `json:"project,omitempty"`
	Harness      string               `json:"harness"`
	Sessions     []apiOverviewSession `json:"sessions"`
	LastActivity string               `json:"last_activity,omitempty"`
}

type apiOverviewSession struct {
	ID         string `json:"id"`
	Href       string `json:"href,omitempty"`
	State      string `json:"state"`
	StateLabel string `json:"state_label"`
	StateTone  string `json:"state_tone"`
}

type apiOverview struct {
	Kind         string            `json:"kind"`
	Connected    bool              `json:"connected"`
	Hero         apiOverviewHero   `json:"hero"`
	StateBar     []stateBucket     `json:"state_bar"`
	Repositories []apiOverviewRepo `json:"repositories"`
	// Agents is the D78 Agents table of the page (omitted without a configured agent workspace with a session).
	Agents  []apiOverviewAgent `json:"agents,omitempty"`
	Caption string             `json:"caption"`
	// WindowEmpty is "executions exist, but none in the last 24 hours" (the fleet is not in the twin: it is the HTML
	// timeline, and this flag carries the empty state).
	WindowEmpty bool `json:"window_empty,omitempty"`
}

func (d *dash) buildOverviewJSON(ctx context.Context) ([]byte, error) {
	m := apiOverview{Kind: "overview", StateBar: []stateBucket{}, Repositories: []apiOverviewRepo{}}
	if _, none := d.src.(NullSource); none {
		return json.Marshal(m)
	}
	ov, err := d.buildOverview(ctx)
	if err != nil {
		return nil, err
	}
	m.Connected = true
	m.Hero = apiOverviewHero{Running: ov.Hero.Running, Waiting: ov.Hero.Waiting, Stalled: ov.Hero.Stalled, Empty: ov.Hero.Empty}
	m.StateBar = ov.Legend
	m.Caption = ov.Caption
	m.WindowEmpty = ov.WindowEmpty
	for _, r := range ov.Repos {
		ar := apiOverviewRepo{Name: r.Name, Sessions: []apiOverviewSession{}, LastActivity: r.LastAbs}
		for _, s := range r.Sessions {
			ar.Sessions = append(ar.Sessions, apiOverviewSession{ID: s.ID, Href: s.Href, State: s.State,
				StateLabel: s.StateLabel, StateTone: toneOfClass(s.StateClass)})
		}
		m.Repositories = append(m.Repositories, ar)
	}
	for _, a := range ov.Agents {
		aa := apiOverviewAgent{Label: a.Label, Project: a.Project, Harness: a.Harness, Sessions: []apiOverviewSession{}, LastActivity: a.LastAbs}
		for _, s := range a.Sessions {
			aa.Sessions = append(aa.Sessions, apiOverviewSession{ID: s.ID, Href: s.Href, State: s.State, StateLabel: s.StateLabel, StateTone: toneOfClass(s.StateClass)})
		}
		m.Agents = append(m.Agents, aa)
	}
	return json.Marshal(m)
}

func (d *dash) overviewJSONHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m, err := d.model(r.Context(), "state\x00overview"+archivedCacheKey(r.Context()), d.buildOverviewJSON)
		if err != nil {
			writeJSONError(w, err)
			return
		}
		writeModel(w, r, m)
	})
}
