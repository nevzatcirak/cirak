package dashboard

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// V6-1 (D265, docs/design/console-v6): Home as drawn, filled by the server in its first answer. One row per agent, Claude Code or OpenCode, in the lists of "works", "finished today" and "sleeps";
// who waits for a yes is the card above them. Every row's state comes from agentStateOf and nothing else.

const (
	v6MaxRows  = 24 // the rows of one list; the rest is said as a count
	v6JobWords = 90
)

// v6Row is one list row of the drawing: a face, who and where, the job in words, what happens now, and the time.
type v6Row struct {
	FaceSrc, Letter string
	Name, Where     string // Where: the project, "in a terminal", or "no project"
	Job             string
	NoJob           bool
	Now             string
	Tone            string // "act" (works), "bad" (failed) or "" (as the text)
	Href            string
	Kind            AgentStateKind
	Loc             string // the data-loc of the time: "day" for an earlier day, "" for a time of today
	When, WhenISO   string // works: how long it has worked; else the time of the last run (the page's script shows it in the person's own time)
	Running         bool
	at              time.Time
}

// homeV6 is what the new Home draws.
type homeV6 struct {
	Title, Status string
	StatusWarn    bool
	Works         []v6Row
	WorksN        int
	Done          []v6Row
	DoneN         int
	Sleeps        []v6Row
	SleepN        int
	SleepNames    string
	Map           bool // the live map has agents to draw
	HasTimes      bool // a row carries a time: the page loads the script that writes it in the person's own zone
}

func v6Title(l i18n.Lang, works, waits int) string {
	switch {
	case works > 0 && waits > 0:
		w := []rune(homeHeading(l, waits))
		if len(w) > 0 {
			w[0] = unicode.ToLower(w[0])
		}
		return l.N("v6.title.works", works) + ", " + string(w)
	case works > 0:
		return l.N("v6.title.works", works)
	}
	return homeHeading(l, waits)
}

// buildHomeV6 reads the agents of the projects source and the sessions that belong to no agent and sorts every one into the list of its state. An agent that is in a session row too is one row.
func (d *dash) buildHomeV6(ctx context.Context, l i18n.Lang, sessions []sessionRow, m ProjectPagesModel, waitsTotal int, now time.Time) homeV6 {
	var all []v6Row
	waits, swaits := waitingAgents(m, now), map[string]bool{}
	for _, s := range sessions {
		if waitsForAPerson(s.State, s.Archived) {
			swaits[s.ID] = true
		}
	}
	for _, p := range m.Rows {
		if !projectName(p.Name) {
			continue
		}
		for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
			for _, a := range ws.Agents {
				st := stateOfAgent(l, a, ws, agentWaits(waits, swaits, p.Name, ws.Name, a), now)
				r := v6Row{Name: displayName(a.Name), Where: p.Name, Href: agentHref(p.Name, ws.Name, a.Name), Kind: st.Kind, Running: a.Running, at: a.LastRun}
				r.FaceSrc, r.Letter = agentFace(a.Name)
				if t := agentJob(a); t != "" {
					r.Job = cutAtWord(t, v6JobWords)
				} else {
					r.Job, r.NoJob = l.T("home.table.nojob"), true
				}
				v6Now(l, &r, st, a.RunStarted, a.LastRun, now)
				if st.Kind == StateFinished || st.Kind == StateSleeps { // what it did last, in the page's own cleaned and redacted sentence (the same as before V6-1)
					if did := d.agentDid(a, ""); did != "" && did != r.Job && st.Reason == "" {
						r.Now = did
					}
				}
				all = append(all, r)
			}
		}
	}
	for _, s := range sessions {
		if s.IsAgent || s.Archived {
			continue
		}
		at := parseISO(s.LastISO)
		st := stateOfSession(l, s, at, now)
		if st.Kind == StateSleeps || (st.Kind == StateFinished && at.IsZero()) {
			continue // a session nobody works on and that did not end today is not an agent of Home
		}
		r := v6Row{Href: s.Href, Kind: st.Kind, Running: st.Kind == StateWorks, at: at, Where: l.T("v6.nowhere")}
		if s.Harness == "claudecode" {
			r.Where = l.T("v6.terminal")
		}
		r.Name = s.HarnessName
		r.Letter = strings.ToUpper(firstLetter(r.Name))
		r.Job, r.NoJob = l.T("home.table.nojob"), true
		if t := cleanJobTitle(s.Title); t != "" {
			r.Job, r.NoJob = cutAtWord(t, v6JobWords), false
		}
		v6Now(l, &r, st, time.Time{}, at, now)
		all = append(all, r)
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	works := 0
	for _, r := range all {
		if r.Kind == StateWorks {
			works++
		}
	}
	var v homeV6
	var names []string
	for _, r := range all {
		switch r.Kind {
		case StateWaits, StateWorks, StateUnknown:
			v.WorksN++
			if len(v.Works) < v6MaxRows {
				v.Works = append(v.Works, r)
			}
		case StateFinished:
			v.DoneN++
			if len(v.Done) < v6MaxRows {
				v.Done = append(v.Done, r)
			}
		default:
			v.SleepN++
			names = append(names, r.Name)
			if len(v.Sleeps) < v6MaxRows {
				v.Sleeps = append(v.Sleeps, r)
			}
		}
	}
	// who waits comes first among those that work; an unreadable one last
	sort.SliceStable(v.Works, func(i, j int) bool { return v6Rank(v.Works[i].Kind) < v6Rank(v.Works[j].Kind) })
	if len(names) > 6 {
		names = append(names[:6:6], "…")
	}
	v.SleepNames = strings.Join(names, ", ")
	v.Title = v6Title(l, works, waitsTotal)
	v.Status, v.StatusWarn = "", false
	if d.projects != nil && d.src != nil { // the status line reads the health of the server and the notices, as Home always did: only with a source of agents
		if st, fine := d.homeStatus(ctx, len(all)-works); st != "" { // the agents that are there and do not work
			v.Status, v.StatusWarn = st, !fine
		}
	}
	v.Map = len(all) > 0
	for _, r := range all {
		v.HasTimes = v.HasTimes || r.WhenISO != ""
	}
	return v
}

func v6Rank(k AgentStateKind) int {
	switch k {
	case StateWaits:
		return 0
	case StateWorks:
		return 1
	}
	return 2
}

// v6Now fills what happens now and the time of a row from its state: the words of the state, how long a run has worked, the reason of a failure, the time of the last run.
func v6Now(l i18n.Lang, r *v6Row, st AgentState, started, last, now time.Time) {
	r.Now = st.Word
	switch st.Kind {
	case StateWorks:
		r.Tone = "act"
		r.Now = workingFor(l, started, now)
		r.When = runWords(l, started, now)
	case StateFinished:
		if st.Reason != "" {
			r.Now = st.Word + ": " + st.Reason
		}
		if st.Word == l.T("state.failed") {
			r.Tone = "bad"
		}
	}
	if st.Kind != StateWorks && !last.IsZero() {
		r.When, r.WhenISO, r.Loc = dayWord(l, last, now), last.UTC().Format(time.RFC3339), "day"
		if sameDay(last, now) {
			r.When, r.Loc = last.UTC().Format("15:04")+" UTC", ""
		}
	}
}

func parseISO(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}

func firstLetter(s string) string {
	r, _ := utf8.DecodeRuneInString(strings.TrimSpace(s))
	if r == utf8.RuneError {
		return "?"
	}
	return string(r)
}
