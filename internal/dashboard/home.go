package dashboard

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/crafts"
)

// CONSOLE-S4 (D172, D174): Home as the approved `Main` and `A-Desktop` show it. First what waits for a person's yes (yellow), then the agents that work now with their faces and what each does, then
// what was finished today. A block whose data does not exist is left out, never drawn empty. The old Overview (the hero figure, the state bar, the fleet and the repositories) stays below, in a closed
// `Everything since the Bridge started` section, so no figure or link of it is lost; with nothing to show above it, it is open (the page is what it was).

const (
	maxHomeNeeds  = 8
	maxHomeAgents = 12
)

// homeNeed is one thing that waits for a yes: a session that asks for a permission or answers nobody has given. Face is the agent's face when the session is an agent's.
type homeNeed struct {
	FaceSrc, Letter string
	Title, Sub      string
	Href, Link      string
	Merge           *homeMerge // MRG-2: a request from Chat to merge a pull request: Merge, Decline and the files
}

// homeMerge is what a request to merge adds to a need: the buttons and the link are its own.
type homeMerge struct {
	Project, Request, SeeHref, FilesText string
	Commit                               string
}

// homeAgent is one agent of the blocks "Working now" and "Finished today".
type homeAgent struct {
	FaceSrc, Letter string
	Name, Quiet     string
	Href            string
	When, WhenISO   string // "Finished today": the time of its last run, UTC; "Working now": how long ago it last showed life, relative
}

type homeView struct {
	Heading  string
	More     string // "4 more are not listed." when more than maxHomeNeeds wait
	Needs    []homeNeed
	Working  []homeAgent
	Finished []homeAgent
}

// HasMerge says a request from Chat to merge is among the needs: the page then loads the script of its buttons.
func (h homeView) HasMerge() bool {
	for _, n := range h.Needs {
		if n.Merge != nil {
			return true
		}
	}
	return false
}

// Any says the page has something above the old Overview.
func (h homeView) Any() bool { return len(h.Needs)+len(h.Working)+len(h.Finished) > 0 }

var numberWords = []string{"Nothing", "One thing needs", "Two things need", "Three things need", "Four things need", "Five things need", "Six things need", "Seven things need", "Eight things need", "Nine things need"}

// homeHeading is the page's one line: how many things wait for the person's yes.
func homeHeading(n int) string {
	switch {
	case n <= 0:
		return "Nothing needs your yes"
	case n < len(numberWords):
		return numberWords[n] + " your yes"
	}
	return strconv.Itoa(n) + " things need your yes"
}

// homeNeeds are the sessions that wait for a person: a permission to give, or a question to answer (the two states the console already calls "awaiting a human"). An archived session is not asked about.
func homeNeeds(rows []sessionRow) (out []homeNeed, total int) {
	for _, r := range rows {
		if r.Archived || (r.State != "waiting_for_permission" && r.State != "waiting_for_input") {
			continue
		}
		total++
		if len(out) >= maxHomeNeeds {
			continue
		}
		who := ""
		n := homeNeed{Href: r.Href}
		if r.IsAgent && r.AgentLabel != "" && r.AgentLabel != "-" {
			who = displayName(r.AgentLabel) // Hopper, not hopper (CONSOLE-FIT-4)
			n.FaceSrc, n.Letter = agentFace(strings.ToLower(r.AgentLabel))
		}
		about := ""
		if who == "" {
			who, about = "A session", capText(cleanJobTitle(r.Title), 60) // the session's own title, already redacted and capped
		}
		if n.FaceSrc == "" && n.Letter == "" {
			n.Letter = "!"
		}
		if r.State == "waiting_for_permission" {
			n.Title = who + " asks for a permission"
			n.Sub = "It does not go on until you answer."
			n.Link = "See what it asks"
		} else {
			n.Title = who + " has a question"
			n.Sub = capText(r.WaitingQuestion, 140)
			if n.Sub == "" {
				n.Sub = "It waits for your answer."
			}
			n.Link = "Answer it"
		}
		if about != "" {
			n.Sub = "About \u201c" + about + "\u201d. " + n.Sub
		}
		if n.Href == "" {
			n.Link = ""
		}
		out = append(out, n)
	}
	return out, total
}

// Working now carries at its right the time of the last sign of life ("3 min ago"), never a run time: the model has no start time of a run, and an invented figure would be worse than none (R2459-C P3-1; D: DESIGN-QUESTION of CONSOLE-FIT-4).

// homeAgents reads the agents of every project through the same read-only source as the Projects pages: those that run now, and those whose last run was today (the page's own clock, UTC), newest first.
// A source that cannot be read gives neither block.
func (d *dash) homeAgents(m ProjectPagesModel, now time.Time) (working, finished []homeAgent) {
	type dated struct {
		a homeAgent
		t time.Time
	}
	var done []dated
	day := now.UTC().Format("2006-01-02")
	for _, p := range m.Rows {
		if !projectName(p.Name) {
			continue
		}
		for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
			for _, a := range ws.Agents {
				v := homeAgent{Name: displayName(a.Name), Href: agentHref(p.Name, ws.Name, a.Name)}
				v.FaceSrc, v.Letter = agentFace(a.Name)
				v.Quiet = cleanJobTitle(a.Title)
				if v.Quiet == "" {
					v.Quiet = crafts.Gloss(a.Name)
				}
				switch {
				case a.Running:
					if !a.LastRun.IsZero() { // the time of its last sign of life, as "3 min ago": the model has no start time of a run, so this is not "running for"
						v.When, v.WhenISO = shortRel(now, a.LastRun), a.LastRun.UTC().Format(time.RFC3339)
					}
					working = append(working, v)
				case !a.LastRun.IsZero() && a.LastRun.UTC().Format("2006-01-02") == day:
					v.When, v.WhenISO = a.LastRun.UTC().Format("15:04")+" UTC", a.LastRun.UTC().Format(time.RFC3339)
					done = append(done, dated{v, a.LastRun})
				}
			}
		}
	}
	sort.SliceStable(done, func(i, j int) bool { return done[i].t.After(done[j].t) })
	for _, x := range done {
		finished = append(finished, x.a)
	}
	if len(working) > maxHomeAgents {
		working = working[:maxHomeAgents]
	}
	if len(finished) > maxHomeAgents {
		finished = finished[:maxHomeAgents]
	}
	return working, finished
}

// projectWorkspaceViewsRaw keeps the rows whose names and directories are of the closed shapes (the page's rule), as the source gave them.
func projectWorkspaceViewsRaw(rows []ProjectWorkspaceRow) []ProjectWorkspaceRow {
	var out []ProjectWorkspaceRow
	for i, w := range rows {
		if i >= maxPageWorkspaces || !pageAgentName.MatchString(w.Name) {
			continue
		}
		var as []ProjectAgentRow
		for j, a := range w.Agents {
			if j >= maxPageAgents {
				break
			}
			if pageAgentName.MatchString(a.Name) && pageDir.MatchString(a.Directory) {
				as = append(as, a)
			}
		}
		w.Agents = as
		out = append(out, w)
	}
	return out
}

func (d *dash) buildHome(ctx context.Context, rows []sessionRow, now time.Time) homeView {
	needs, total := homeNeeds(rows)
	h := homeView{Needs: needs}
	if d.projects != nil {
		if m, err := d.projects.ProjectPages(ctx); err == nil { // a source that cannot be read gives neither the agents nor the requests to merge
			h.Working, h.Finished = d.homeAgents(m, now)
			if merges, n := homeMerges(m, now); n > 0 { // a request from Chat waits first: it asks for the heaviest yes
				if room := maxHomeNeeds - len(merges); room < len(needs) {
					needs = needs[:max(room, 0)]
				}
				h.Needs, total = append(merges, needs...), total+n
			}
		}
	}
	h.Heading = homeHeading(total) // the count is of everything that waits, not of what is listed
	if total > len(h.Needs) {      // what is listed is h.Needs, requests to merge included (CONSOLE-FIT-4: with one request and one session it said "1 more are not listed")
		h.More = strconv.Itoa(total-len(h.Needs)) + " more are not listed."
	}
	return h
}
