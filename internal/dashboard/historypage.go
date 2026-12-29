package dashboard

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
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

type histSeg struct{ X, W, Class string }

type histLane struct {
	FaceSrc, Letter, Name, Project string
	Segs                           []histSeg
}

type histEvent struct{ When, WhenISO, Text, Href string }

type histTick struct{ X, Label string }

type histPage struct {
	Title string
	topBar
	DayName, DayDate string
	Prev, Next       *histDayLink
	Min, Max, Value  string
	Overview         *overviewView // CONSOLE-FIT-4: "Everything since the Bridge started", under today only
	Off              string        // why there is no History to show ("" when there is)
	Notes            []string
	Lanes            []histLane
	Ticks            []histTick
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

var histWhy = map[string]string{"full": "the History was full", "error": "the History could not be written", "busy": "the History was busy"}

type histWho struct{ name, project, key, face string }

func (d *dash) historyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		now := d.now().UTC()
		day, valid := parseHistoryDay(r.URL.Query().Get("day"), now)
		v := histPage{Title: "History - Cirak", topBar: d.topBarFor(ctx, "history")}
		v.DayName, v.DayDate = day.Weekday().String(), day.Format("2006-01-02")
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		v.Max, v.Min, v.Value = today.Format("2006-01-02"), today.AddDate(0, 0, -(historyDays-1)).Format("2006-01-02"), v.DayDate
		if day.AddDate(0, 0, -1).After(today.AddDate(0, 0, -historyDays)) {
			p := day.AddDate(0, 0, -1)
			v.Prev = &histDayLink{p.Weekday().String(), historyRoute + "?day=" + p.Format("2006-01-02")}
		}
		if day.Before(today) {
			n := day.AddDate(0, 0, 1)
			l := historyRoute
			if n.Before(today) {
				l += "?day=" + n.Format("2006-01-02")
			}
			v.Next = &histDayLink{n.Weekday().String(), l}
		}
		if !valid {
			v.Notes = append(v.Notes, "That day is outside the last "+strconv.Itoa(historyDays)+" days that are kept, so today is shown.")
		}
		status := http.StatusOK
		switch {
		case d.history == nil:
			v.Off = "The History is not kept on this Bridge (it needs workspace.state_dir). The list of sessions has what the Bridge knows now."
		default:
			end := day.AddDate(0, 0, 1)
			read, err := d.history.ReadHistory(ctx, day, end.Add(-time.Second))
			if err != nil {
				v.Off, status = "The History could not be read just now. Nothing was changed.", http.StatusServiceUnavailable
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
				v.Overview = &ov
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
	// who: a session of the list that is an agent's gives the agent's name and project; the link to a job only for a session this Bridge still lists
	who := map[string]histWho{}
	href := map[string]string{}
	if sessions, err := d.src.Sessions(ctx); err == nil {
		rows, _ := d.listRows(sessions)
		for _, r := range rows {
			k := r.Harness + ":" + r.ID
			if r.Href != "" {
				href[k] = r.Href
			}
			if r.IsAgent && r.AgentLabel != "" && r.AgentLabel != "-" {
				who[k] = histWho{name: displayName(strings.ToLower(r.AgentLabel)), project: r.AgentProject, key: "agent:" + strings.ToLower(r.AgentLabel), face: strings.ToLower(r.AgentLabel)}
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
			name = "A session"
		}
		return histWho{name: capText(name, 40), key: "session:" + e.Session}
	}
	// notes: what the History does not know
	if !read.Since.IsZero() && end.Before(read.Since) {
		v.Notes = append(v.Notes, "The History was started on "+read.Since.UTC().Format("2 January 2006")+". Nothing was kept before that day.")
	} else if !read.Since.IsZero() && read.Since.After(day) {
		v.Notes = append(v.Notes, "The History was started on this day, at "+read.Since.UTC().Format("15:04")+" UTC. Nothing was kept before that.")
	}
	for i, g := range read.Gaps {
		if i >= 5 {
			v.Notes = append(v.Notes, strconv.Itoa(len(read.Gaps)-5)+" more spans of this day are missing.")
			break
		}
		why := histWhy[g.Why]
		if why == "" {
			why = "the History could not be written"
		}
		v.Notes = append(v.Notes, "Entries are missing between "+g.From.UTC().Format("15:04")+" and "+g.To.UTC().Format("15:04")+" UTC: "+why+".")
	}
	if read.Skipped == 1 {
		v.Notes = append(v.Notes, "1 line of the History could not be read.")
	} else if read.Skipped > 1 {
		v.Notes = append(v.Notes, strconv.Itoa(read.Skipped)+" lines of the History could not be read.")
	}
	if read.Truncated {
		v.Notes = append(v.Notes, "This day has more entries than the page reads; the oldest are left out.")
	}
	if len(read.Entries) == 0 {
		v.Empty = true
		return
	}
	// the lanes: one for each agent (or for a session no agent owns); a span is a run or a wait, drawn between the entries that bound it
	type span struct {
		from, to time.Time
		class    string
	}
	type lane struct {
		who   histWho
		spans []span
	}
	lanes := map[string]*lane{}
	var order []string
	type cur struct {
		state string
		since time.Time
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
				l.spans = append(l.spans, span{c.since, e.T, cl})
			}
			delete(open, jk)
		}
		switch e.State {
		case "failed", "interrupted", "unknown":
			l.spans = append(l.spans, span{e.T, e.T, "ob-failed"})
		}
		open[jk] = cur{e.State, e.T}
		if ph := histPhrase(e.State, prevState[jk] == "waiting_for_permission"); ph != "" {
			ev := histEvent{WhenISO: e.T.UTC().Format(time.RFC3339), When: e.T.UTC().Format("15:04") + " UTC", Href: href[e.Session]}
			ev.Text = w.name + " " + ph
			if w.project != "" && ph == "started" {
				ev.Text += " in " + w.project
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
						l.spans = append(l.spans, span{c.since, stopAt, cl})
					}
					break
				}
			}
		}
	}
	x := func(t time.Time) float64 {
		if t.Before(day) {
			t = day
		}
		if t.After(end) {
			t = end
		}
		return t.Sub(day).Seconds() / end.Sub(day).Seconds() * 1000
	}
	for _, k := range order {
		l := lanes[k]
		hl := histLane{Name: l.who.name, Project: l.who.project}
		if l.who.face == "" {
			hl.Letter = strings.ToUpper(string([]rune(l.who.name)[:1]))
		} else {
			hl.FaceSrc, hl.Letter = agentFace(l.who.face)
		}
		sort.SliceStable(l.spans, func(i, j int) bool { return l.spans[i].from.Before(l.spans[j].from) })
		for _, s := range l.spans {
			x0, x1 := x(s.from), x(s.to)
			wd := x1 - x0
			if wd < 4 {
				wd = 4
			}
			hl.Segs = append(hl.Segs, histSeg{X: fmt.Sprintf("%.2f", x0), W: fmt.Sprintf("%.2f", wd), Class: s.class})
		}
		v.Lanes = append(v.Lanes, hl)
	}
	if hidden > 0 {
		if hidden == 1 {
			v.Notes = append(v.Notes, "1 more job of this day is not drawn as a line; its entries are in the list below.")
		} else {
			v.Notes = append(v.Notes, strconv.Itoa(hidden)+" more jobs of this day are not drawn as a line; their entries are in the list below.")
		}
	}
	for i, h := range []string{"00:00", "06:00", "12:00", "18:00"} {
		v.Ticks = append(v.Ticks, histTick{X: strconv.Itoa(i * 250), Label: h})
	}
	// the list: the newest first, as the approved screen has it
	for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
		events[i], events[j] = events[j], events[i]
	}
	if len(events) > maxHistoryRows {
		v.More = strconv.Itoa(len(events)-maxHistoryRows) + " older entries of this day are not listed."
		events = events[:maxHistoryRows]
	}
	v.Events = events
	v.TimeScript = len(events) > 0
}

var histTemplate = template.Must(template.New("history").Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}</title>
<link rel="stylesheet" href="/dashboard.css">
<script src="/theme.js"></script>
</head>
<body>
<a class="skip" href="#content">Skip to content</a>
` + siteHeader + `<main id="content" tabindex="-1" class="wrap">
<section aria-labelledby="h-main" class="cards hist">
<h1 id="h-main">{{.DayName}}</h1>
<p class="label hist-date">{{.DayDate}}, by the UTC day</p>
<p class="hist-days">{{with .Prev}}<a class="btn" href="{{.Href}}">{{.Label}}</a>{{end}}{{with .Next}}<a class="btn" href="{{.Href}}">{{.Label}}</a>{{end}}<a class="btn" href="/sessions">Everything an agent did</a></p>
<form class="hist-pick" method="get" action="/history"><label for="hday">Another day</label> <input id="hday" class="input" type="date" name="day" value="{{.Value}}" min="{{.Min}}" max="{{.Max}}"> <button class="btn" type="submit">Show</button></form>
{{range .Notes}}<p class="label hist-note">{{.}}</p>
{{end}}{{if .Off}}<div class="state"><h2>No History to show</h2><p>{{.Off}}</p></div>
{{else if .Empty}}<p>Nothing ran on this day.</p>
{{else}}<ul class="hlanes" aria-label="The day, one line for each agent">
{{range .Lanes}}<li class="hlane">{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="40" height="40">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="hlane-who"><span class="sname">{{.Name}}</span>{{if .Project}}<span class="label">{{.Project}}</span>{{end}}</span><svg class="hlane-bar" viewBox="0 0 1000 14" preserveAspectRatio="none" role="img" aria-label="{{.Name}} over the day"><line class="tl-base" x1="0" y1="7" x2="1000" y2="7"/>{{range .Segs}}<rect class="{{.Class}}" x="{{.X}}" y="0" width="{{.W}}" height="14"/>{{end}}</svg></li>
{{end}}</ul>
<p class="hist-axis label" aria-hidden="true">{{range .Ticks}}<span>{{.Label}}</span>{{end}}<span>24:00</span> <span>(UTC)</span></p>
<ol class="hevents" aria-label="What happened">
{{range .Events}}<li><time class="hev-when" datetime="{{.WhenISO}}" data-loc="t">{{.When}}</time> {{if .Href}}<a href="{{.Href}}">{{.Text}}</a>{{else}}<span>{{.Text}}</span>{{end}}</li>
{{end}}</ol>
{{with .More}}<p class="label">{{.}}</p>{{end}}{{end}}
</section>
{{with .Overview}}<details class="rest" id="since"><summary>Everything since the Bridge started</summary>{{template "overviewBody" .}}</details>
{{end}}</main>
{{if .Overview}}<script src="/dashboard.js"></script>
{{end}}{{if .TimeScript}}<script src="/` + scriptTime + `"></script>
{{end}}</body>
</html>
`))
