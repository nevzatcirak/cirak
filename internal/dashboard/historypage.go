package dashboard

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/crafts"
	"github.com/nevzatcirak/cirak/internal/i18n"
)

// CONSOLE-S5 (D182, ADR-045; the approved screen `C-History`): the day's tracks, one lane for each agent, from the History store (90 days), and the list of what happened that day below. The store keeps who,
// when, which job and its state: never the conversation, a prompt, an output or code, so this page has none. A day is chosen by `?day=YYYY-MM-DD` (UTC, like the store's files); the page says where the
// History does not know (before it began, a span it lost, lines it could not read). The old list of sessions stays at /sessions as the filter (D178), archived ones too.

// HistoryEntry is one change of state of one job as the store keeps it.
type HistoryEntry struct {
	T                     time.Time
	Session, Title, State string
}

// HistoryGap is a span in which the store lost entries (Why is full, error or busy).
type HistoryGap struct {
	From, To time.Time
	Why      string
}

// HistoryRead is what one reading of a window knows.
type HistoryRead struct {
	Entries   []HistoryEntry // in time order
	Since     time.Time      // when the store was first started; zero when unknown
	Gaps      []HistoryGap
	Skipped   int
	Truncated bool
}

// HistorySource is the read-only reader of the History store. Nil: the History is not kept on this Bridge.
type HistorySource interface {
	ReadHistory(ctx context.Context, from, to time.Time) (HistoryRead, error)
}

const (
	historyRoute   = "/history"
	historyDays    = 90  // the store keeps a day while it is less than 90 days old
	maxHistoryRows = 200 // events listed for one day; more are counted
	maxHistoryLane = 40  // lanes drawn for one day
)

type histDayLink struct{ Label, Href string }

type histSeg struct {
	X, W, Class, Words string
	Now                bool // the job runs or waits now: drawn strong
}

// X and W in percent of the day; Words: the job's title, written on the bar on a desktop (CONSOLE-FIT-5)

type histLane struct {
	Kind                         string // AGENT-PAGE item 4: the craft's gloss, capital first ("Security"); "" for a name that is not a craft's
	FaceSrc, Letter, Name, Where string // Where: the agent's workspace (CONSOLE-FIT-5), its project when the workspace is not known
	Segs                         []histSeg
}

type histEvent struct{ When, WhenISO, Text, Href string }

type histTick struct{ X, Label, At string } // At: the tick's time, RFC 3339, which the time script writes in the reader's zone

type histPage struct {
	Title string
	topBar
	Frame            *agentFrame // AGENT-WIDE item 5 (D234): the agents by project at the left of a wide screen; nil: no frame
	DayName, DayDate string
	Prev, Next       *histDayLink
	Min, Max, Value  string
	Overview         *overviewView // CONSOLE-FIT-4: "Everything since the Bridge started", under today only
	Off              string        // why there is no History to show ("" when there is)
	Notes            []string
	Lanes            []histLane
	Ticks            []histTick // the hours of the window, in percent of it
	End              string     // the window's right end: "Now" on today, else its hour
	EndAt            string     // the right end's time when it is an hour, for the time script; "" for Now
	DayAt            string     // 00:00 UTC of the day, RFC 3339: the time script says when the day starts in the reader's zone
	Events           []histEvent
	More             string
	Empty            bool
	TimeScript       bool
}

// parseHistoryDay reads ?day=: a UTC date within the last 90 days and not in the future. Anything else is today (ok false says the value was refused).
func parseHistoryDay(v string, now time.Time) (day time.Time, ok bool) {
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	if v == "" {
		return today, true
	}
	t, err := time.Parse("2006-01-02", v)
	if err != nil || len(v) != 10 || t.After(today) || t.Before(today.AddDate(0, 0, -(historyDays-1))) {
		return today, false
	}
	return t, true
}

// histPhrase is what a state of a job says in a sentence; again says the job went on after it waited.
func histPhrase(state string, afterWait bool) string {
	switch state {
	case "running":
		if afterWait {
			return "went on"
		}
		return "started"
	case "waiting_for_permission":
		return "asks for a permission"
	case "completed":
		return "finished"
	case "failed":
		return "failed"
	case "interrupted":
		return "was interrupted"
	case "unknown":
		return "could not be read"
	}
	return "" // submitting: nothing a person needs to read
}

// histWhy are the closed reasons of a gap, as catalogue keys (LANG-2b).
var histWhy = map[string]string{"full": "history.why.full", "error": "history.why.error", "busy": "history.why.busy"}

// histEventKey is the catalogue's whole sentence of a phrase (LANG-2b): Turkish puts the verb last, so a sentence is never the name glued to an English phrase.
var histEventKey = map[string]string{"started": "history.ev.started", "went on": "history.ev.wentOn", "asks for a permission": "history.ev.asks", "finished": "history.ev.finished",
	"failed": "history.ev.failed", "was interrupted": "history.ev.interrupted", "could not be read": "history.ev.unread"}

// weekday is a day's name in the page's language.
func weekday(l i18n.Lang, t time.Time) string {
	return l.T("weekday." + strconv.Itoa(int(t.Weekday())))
}

// dateLong is "2 January 2006" in the page's language.
func dateLong(l i18n.Lang, t time.Time) string {
	return l.T("date.long", t.Day(), l.T("monthLong."+strconv.Itoa(int(t.Month()))), t.Year())
}

type histWho struct{ name, project, workspace, key, face string }

func (d *dash) historyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		now := d.now().UTC()
		day, valid := parseHistoryDay(r.URL.Query().Get("day"), now)
		v := histPage{topBar: d.topBarFor(ctx, "history")}
		l := v.Lang
		v.Title = l.T("history.title")
		v.Frame = d.frameFor(ctx, l, ProjectPagesModel{}, "", "", "")
		v.DayName, v.DayDate, v.DayAt = weekday(l, day), day.Format("2006-01-02"), day.Format(time.RFC3339)
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		v.Max, v.Min, v.Value = today.Format("2006-01-02"), today.AddDate(0, 0, -(historyDays-1)).Format("2006-01-02"), v.DayDate
		if day.AddDate(0, 0, -1).After(today.AddDate(0, 0, -historyDays)) {
			p := day.AddDate(0, 0, -1)
			v.Prev = &histDayLink{weekday(l, p), historyRoute + "?day=" + p.Format("2006-01-02")}
		}
		if day.Before(today) {
			n := day.AddDate(0, 0, 1)
			href := historyRoute
			if n.Before(today) {
				href += "?day=" + n.Format("2006-01-02")
			}
			v.Next = &histDayLink{weekday(l, n), href}
		}
		if !valid {
			v.Notes = append(v.Notes, l.T("history.note.outside", historyDays))
		}
		v.TimeScript = true // CONSOLE-LIVE-28 item 4: the day line says "by the UTC day" until the script writes it in the reader's zone, also on a day with no events
		status := http.StatusOK
		switch {
		case d.history == nil:
			v.Off = l.T("history.off.notKept")
		default:
			end := day.AddDate(0, 0, 1)
			read, err := d.history.ReadHistory(ctx, day, end.Add(-time.Second))
			if err != nil {
				v.Off, status = l.T("history.off.unread"), http.StatusServiceUnavailable
				break
			}
			d.fillHistory(ctx, &v, read, day, end, now)
		}
		if _, none := d.src.(NullSource); !none && day.Equal(today) { // CONSOLE-FIT-4: what Home had below its blocks, closed, under today
			if ov, err := d.buildOverview(ctx); err == nil {
				for i := range ov.Repos {
					ov.Repos[i].LastRel = relTimeISO(now, ov.Repos[i].LastISO)
				}
				for i := range ov.Agents {
					ov.Agents[i].LastRel = relTimeISO(now, ov.Agents[i].LastISO)
				}
				if !ov.Hero.Empty && (ov.Hero.Running > 0 || ov.StateBar != nil && !ov.WindowEmpty || ov.Fleet != nil && !ov.FleetEmpty) || len(ov.Repos) > 0 || len(ov.Agents) > 0 { // CONSOLE-FIT-8: the foot only when it has something to say; CONSOLE-LIVE-28 item 5: not a heading over a bare "no executions"
					v.Overview = &ov
				}
			}
		}
		var buf bytes.Buffer
		if histTemplate.Execute(&buf, v) != nil {
			http.Error(w, "page unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(buf.Bytes())
	})
}

// fillHistory turns one reading into the lanes, the list and the notes of what the History does not know.
func (d *dash) fillHistory(ctx context.Context, v *histPage, read HistoryRead, day, end, now time.Time) {
	lang := v.Lang
	// who: a session of the list that is an agent's gives the agent's name and project; the link to a job only for a session this Bridge still lists
	who := map[string]histWho{}
	href := map[string]string{}
	var asks map[string]bool
	if sessions, err := d.src.Sessions(ctx); err == nil {
		rows, _ := d.listRows(sessions)
		var places agentPlaceList
		places, asks = d.agentPlaces(ctx)
		for i, r := range rows {
			k := r.Harness + ":" + r.ID
			if r.Href != "" {
				href[k] = r.Href
			}
			if r.IsAgent && r.AgentLabel != "" && r.AgentLabel != "-" {
				who[k] = histWho{name: displayName(strings.ToLower(r.AgentLabel)), project: r.AgentProject, workspace: places.of(sessions[i].Root), key: "agent:" + strings.ToLower(r.AgentLabel), face: strings.ToLower(r.AgentLabel)}
			}
		}
	}
	// the entries are read in time order whatever the source does (the first entry of a job, "submitting", has no title: the name comes from the first entry that has one)
	entries := append([]HistoryEntry(nil), read.Entries...)
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].T.Before(entries[j].T) })
	titleOf := map[string]string{}
	for _, e := range entries {
		if t := cleanJobTitle(e.Title); t != "" && titleOf[e.Session] == "" {
			titleOf[e.Session] = t
		}
	}
	whoOf := func(e HistoryEntry) histWho {
		if w, ok := who[e.Session]; ok {
			return w
		}
		name := titleOf[e.Session]
		if name == "" {
			name = lang.T("history.session")
		}
		return histWho{name: capText(name, 40), key: "session:" + e.Session}
	}
	// notes: what the History does not know
	if !read.Since.IsZero() && end.Before(read.Since) {
		v.Notes = append(v.Notes, lang.T("history.note.startedDay", dateLong(lang, read.Since.UTC())))
	} else if !read.Since.IsZero() && read.Since.After(day) {
		v.Notes = append(v.Notes, lang.T("history.note.startedTime", read.Since.UTC().Format("15:04")))
	}
	for i, g := range read.Gaps {
		if i >= 5 {
			v.Notes = append(v.Notes, lang.N("history.note.moreGaps", len(read.Gaps)-5))
			break
		}
		why := histWhy[g.Why]
		if why == "" {
			why = "history.why.error"
		}
		v.Notes = append(v.Notes, lang.T("history.note.gap", g.From.UTC().Format("15:04"), g.To.UTC().Format("15:04"), lang.T(why)))
	}
	if read.Skipped > 0 {
		v.Notes = append(v.Notes, lang.N("history.note.skipped", read.Skipped))
	}
	if read.Truncated {
		v.Notes = append(v.Notes, lang.T("history.note.truncated"))
	}
	if len(read.Entries) == 0 {
		v.Empty = true
		return
	}
	// the lanes: one for each agent (or for a session no agent owns); a span is a run or a wait, drawn between the entries that bound it
	type span struct {
		from, to     time.Time
		class, words string
		now          bool
	}
	type lane struct {
		who   histWho
		spans []span
	}
	lanes := map[string]*lane{}
	var order []string
	type cur struct {
		state, title string
		since        time.Time
	}
	open := map[string]cur{} // by session+job, the state that began and when
	jobKey := func(e HistoryEntry) string { return e.Session }
	spanClass := func(s string) string {
		switch s {
		case "submitting", "running":
			return "ob-running"
		case "waiting_for_permission":
			return "ob-waiting"
		}
		return ""
	}
	stopAt := end
	if now.Before(end) {
		stopAt = now
	}
	prevState := map[string]string{}
	var events []histEvent
	hidden := 0 // lanes past the cap: their events stay in the list, only the lane is not drawn
	for _, e := range entries {
		w := whoOf(e)
		l := lanes[w.key]
		if l == nil {
			l = &lane{who: w}
			lanes[w.key] = l
			if len(order) < maxHistoryLane {
				order = append(order, w.key)
			} else {
				hidden++
			}
		}
		jk := jobKey(e)
		if c, ok := open[jk]; ok {
			if cl := spanClass(c.state); cl != "" {
				l.spans = append(l.spans, span{c.since, e.T, cl, c.title, false})
			}
			delete(open, jk)
		}
		switch e.State {
		case "failed", "interrupted", "unknown":
			l.spans = append(l.spans, span{e.T, e.T, "ob-failed", "", false})
		}
		open[jk] = cur{e.State, titleOf[e.Session], e.T}
		if t := cleanJobTitle(e.Title); t != "" {
			open[jk] = cur{e.State, t, e.T}
		}
		if ph := histPhrase(e.State, prevState[jk] == "waiting_for_permission"); ph != "" {
			ev := histEvent{WhenISO: e.T.UTC().Format(time.RFC3339), When: e.T.UTC().Format("15:04") + " UTC", Href: href[e.Session]}
			ev.Text = lang.T(histEventKey[ph], w.name)
			if where := w.where(); where != "" && ph == "started" {
				ev.Text = lang.T("history.ev.startedIn", w.name, where)
			}
			if t := cleanJobTitle(e.Title); t != "" && !strings.HasPrefix(w.key, "session:") {
				ev.Text += ": " + capText(t, 80)
			}
			events = append(events, ev)
		}
		prevState[jk] = e.State
	}
	for jk, c := range open { // a job still running or waiting at the end of the reading is drawn to the end of the day, or to now
		if cl := spanClass(c.state); cl != "" {
			for _, e := range entries {
				if jobKey(e) == jk {
					if l := lanes[whoOf(e).key]; l != nil {
						l.spans = append(l.spans, span{c.since, stopAt, cl, c.title, now.Before(end)})
					}
					break
				}
			}
		}
	}
	// the window (C-History): from the hour before the first thing drawn to now on today, or to the hour after the last thing on another day; at least an hour
	lo, hi := end, day
	for _, k := range order {
		for _, s := range lanes[k].spans {
			if s.from.Before(lo) {
				lo = s.from
			}
			if s.to.After(hi) {
				hi = s.to
			}
		}
	}
	lo, hi, v.End = histWindow(lo, hi, day, end, now)
	if v.End != "Now" {
		v.EndAt = hi.UTC().Format(time.RFC3339)
	} else {
		v.End = lang.T("history.now")
	}
	x := func(t time.Time) float64 {
		if t.Before(lo) {
			t = lo
		}
		if t.After(hi) {
			t = hi
		}
		return t.Sub(lo).Seconds() / hi.Sub(lo).Seconds() * 100
	}
	for _, k := range order {
		l := lanes[k]
		hl := histLane{Name: l.who.name, Where: l.who.where(), Kind: displayName(crafts.Gloss(l.who.face))}
		if l.who.face == "" {
			hl.Letter = strings.ToUpper(string([]rune(l.who.name)[:1]))
		} else {
			hl.FaceSrc, hl.Letter = agentFace(l.who.face)
		}
		sort.SliceStable(l.spans, func(i, j int) bool { return l.spans[i].from.Before(l.spans[j].from) })
		for _, s := range l.spans {
			x0, x1 := x(s.from), x(s.to)
			wd := x1 - x0
			if wd < 0.4 {
				wd = 0.4
			}
			if x0+wd > 100 {
				x0 = 100 - wd
			}
			words := ""
			switch {
			case strings.HasPrefix(l.who.key, "session:"):
			case s.class == "ob-running":
				words = capText(s.words, 80)
			case s.class == "ob-waiting" && s.now && l.who.workspace != "" && asks[l.who.project+"/"+l.who.workspace+"/"+l.who.face]:
				words = lang.T("history.seg.pr") // C-History: the wait says what it waits for, not the job again
			case s.class == "ob-waiting" && s.now:
				words = lang.T("history.seg.asks")
			case s.class == "ob-waiting":
				words = lang.T("history.seg.asked")
			}
			hl.Segs = append(hl.Segs, histSeg{X: fmt.Sprintf("%.2f", x0), W: fmt.Sprintf("%.2f", wd), Class: s.class, Words: words, Now: s.now})
		}
		v.Lanes = append(v.Lanes, hl)
	}
	if hidden > 0 {
		v.Notes = append(v.Notes, lang.N("history.note.hidden", hidden))
	}
	for _, t := range histTicks(lo, hi) {
		v.Ticks = append(v.Ticks, histTick{X: fmt.Sprintf("%.2f", x(t)), Label: t.UTC().Format("15:04"), At: t.UTC().Format(time.RFC3339)})
	}
	// the list: the newest first, as the approved screen has it
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}
	if len(events) > maxHistoryRows {
		v.More = lang.T("history.more", len(events)-maxHistoryRows)
		events = events[:maxHistoryRows]
	}
	v.Events = events
	v.TimeScript = len(events) > 0
}

// histWindow is the part of the day the lanes show, from lo to hi (the first and the last thing drawn): from the hour before lo; to now on today, else to the hour after hi;
// at least an hour, always inside the day. end is the label of its right end.
func histWindow(lo, hi, day, end, now time.Time) (time.Time, time.Time, string) {
	live := now.Before(end)
	if lo.Before(day) {
		lo = day
	}
	if live {
		hi = now
	} else if hi.After(end) || !hi.After(lo) {
		hi = end
	}
	if !hi.After(lo) {
		lo = day
	}
	lo = day.Add(lo.Sub(day).Truncate(time.Hour))
	if !live {
		if t := day.Add(hi.Sub(day).Truncate(time.Hour)); t.Before(hi) {
			hi = t.Add(time.Hour)
		}
	}
	if hi.Sub(lo) < time.Hour {
		lo = hi.Add(-time.Hour)
		if lo.Before(day) {
			lo, hi = day, day.Add(time.Hour)
		}
	}
	label := hi.UTC().Format("15:04")
	switch {
	case live:
		label = "Now"
	case !hi.Before(end):
		label = "24:00"
	}
	return lo, hi, label
}

// histTicks are the whole hours of the window to mark, every 1, 2, 3 or 6 hours by its length, none so near the right end that its label would meet the end's.
func histTicks(lo, hi time.Time) []time.Time {
	span := hi.Sub(lo)
	step := 6 * time.Hour
	switch {
	case span <= 6*time.Hour:
		step = time.Hour
	case span <= 12*time.Hour:
		step = 2 * time.Hour
	case span <= 18*time.Hour:
		step = 3 * time.Hour
	}
	var out []time.Time
	t := lo.Truncate(time.Hour)
	if t.Before(lo) {
		t = t.Add(time.Hour)
	}
	for ; hi.Sub(t) > span*12/100; t = t.Add(time.Hour) {
		if t.UTC().Hour()%int(step/time.Hour) == 0 {
			out = append(out, t)
		}
	}
	return out
}

// where is what a lane and a sentence say under the agent's name: the workspace (C-History), the project when the workspace is not known.
func (w histWho) where() string {
	if w.workspace != "" {
		return w.workspace
	}
	return w.project
}

type agentPlace struct{ id, dir, name string }

type agentPlaceList []agentPlace

// agentPlaces lists the workspaces of the projects with their agents' directories, to name the workspace a session ran in; a source that cannot be read gives none.
// The second answer are the agents for whom a request to merge waits now, by "<project>/<workspace>/<agent>" (a request of another project never lights a bar: R2559-C P2-1) (CONSOLE-FIT-6: the bar that waits says for what).
func (d *dash) agentPlaces(ctx context.Context) (agentPlaceList, map[string]bool) {
	if d.projects == nil {
		return nil, nil
	}
	m, err := d.projects.ProjectPages(ctx)
	if err != nil {
		return nil, nil
	}
	asks := map[string]bool{}
	for _, a := range m.Merges {
		if askWaits(a, d.now()) {
			asks[a.Project+"/"+a.Workspace+"/"+a.Agent] = true
		}
	}
	var out agentPlaceList
	for _, r := range m.Rows {
		for _, w := range r.Workspaces {
			for _, a := range w.Agents {
				if a.Directory != "" && w.Name != "" {
					out = append(out, agentPlace{id: w.ID, dir: path.Clean(a.Directory), name: capText(w.Name, 40)})
				}
			}
		}
	}
	return out, asks
}

// of names the workspace of a session's root: the one whose ID and agent directory end the root (".../<ws id>/work/kindi"), else the one agent directory that ends it when
// exactly one does; "" when none does or several could (a name is never guessed).
func (l agentPlaceList) of(root string) string {
	if !strings.HasPrefix(root, "/") || path.Clean(root) != root {
		return ""
	}
	names := map[string]bool{}
	found := ""
	for _, p := range l {
		if !strings.HasPrefix(p.dir, "/") {
			continue
		}
		if pageWorkspaceID.MatchString(p.id) && strings.HasSuffix(root, "/"+p.id+p.dir) {
			return p.name
		}
		if strings.HasSuffix(root, p.dir) {
			names[p.name], found = true, p.name
		}
	}
	if len(names) != 1 {
		return ""
	}
	return found
}

var histTemplate = template.Must(template.New("history").Funcs(langFuncs).Parse(`<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1, viewport-fit=cover">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>{{with words .Lang}}
<script type="application/json" id="i18n-words">{{.}}</script>{{end}}
</head>
<body>
<a class="skip" href="#content">{{t .Lang "frame.skip"}}</a>
` + siteHeader + frameOpen + `<main id="content" tabindex="-1" class="wrap">
<section aria-labelledby="h-main" class="cards hist">
<div class="hist-top"><h1 id="h-main">{{.DayName}}</h1>
<p class="hist-days">{{with .Prev}}<a class="btn" href="{{.Href}}">{{.Label}}</a>{{end}}{{with .Next}}<a class="btn" href="{{.Href}}">{{.Label}}</a>{{end}}<a class="btn" href="/sessions">{{t .Lang "history.everything"}}</a></p></div>
<div class="hist-meta"><p class="label hist-date" data-utc-day="{{.DayAt}}" data-date="{{.DayDate}}">{{t .Lang "history.byUTC" .DayDate}}</p>
<details class="hist-pick"><summary>{{t .Lang "history.another"}}</summary><form method="get" action="/history"><label for="hday">{{t .Lang "history.day"}}</label> <input id="hday" class="input" type="date" name="day" value="{{.Value}}" min="{{.Min}}" max="{{.Max}}"> <button class="btn" type="submit">{{t .Lang "history.show"}}</button></form></details></div>
{{range .Notes}}<p class="label hist-note">{{.}}</p>
{{end}}{{if .Off}}<div class="state"><h2>{{t .Lang "history.off.h"}}</h2><p>{{.Off}}</p></div>
{{else if .Empty}}<p>{{t .Lang "history.empty"}}</p>
<p class="label hist-note">{{t .Lang "history.onlyBridge"}}</p>
{{else}}<ul class="hlanes" aria-label="{{t .Lang "history.lanes.aria"}}">
<li class="hlane hlane-axis" aria-hidden="true"><span></span><span><span class="label" data-utc>UTC</span></span><svg class="hlane-ticks">{{range .Ticks}}<text x="{{.X}}%" y="70%" data-at="{{.At}}">{{.Label}}</text>{{end}}<text x="100%" y="70%" text-anchor="end"{{with .EndAt}} data-at="{{.}}"{{end}}>{{.End}}</text></svg></li>
{{range .Lanes}}<li class="hlane">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="hlane-who"><span class="sname">{{.Name}}</span>{{with .Kind}}<span class="akind" lang="en">{{.}}</span>{{end}}{{if .Where}}<span class="label">{{.Where}}</span>{{end}}</span><svg class="hlane-bar" role="img" aria-label="{{t $.Lang "history.lane.aria" .Name}}"><line class="tl-base" x1="0" y1="50%" x2="100%" y2="50%"/>{{range $.Ticks}}<line class="tl-base" x1="{{.X}}%" y1="0" x2="{{.X}}%" y2="100%"/>{{end}}{{range .Segs}}<svg x="{{.X}}%" width="{{.W}}%" height="100%"{{if .Now}} class="hseg-now"{{end}}><rect class="hseg-bg" width="100%" height="100%"/><rect class="{{.Class}}" width="100%" height="100%" rx="4"/>{{with .Words}}<text class="hseg-words" visibility="hidden" x="6" y="50%">{{.}}</text>{{end}}</svg>{{end}}</svg></li>
{{end}}</ul>
<ol class="hevents" aria-label="{{t .Lang "history.events.aria"}}">
{{range .Events}}<li><time class="hev-when" datetime="{{.WhenISO}}" data-loc="t">{{.When}}</time> {{if .Href}}<a href="{{.Href}}">{{.Text}}</a>{{else}}<span>{{.Text}}</span>{{end}}</li>
{{end}}</ol>
{{with .More}}<p class="label">{{.}}</p>{{end}}{{end}}
</section>
{{with .Overview}}<details class="rest" id="since"{{with $.ContentEN}} lang="{{.}}"{{end}}><summary>Everything since the Bridge started</summary>{{template "overviewBody" .}}</details>
{{end}}</main>` + frameClose + `
{{if .Overview}}<script src="/dashboard.js"></script>
{{end}}{{if .TimeScript}}<script src="/` + scriptTime + `"></script>
{{end}}</body>
</html>
`))
