package dashboard

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/crafts"
	"github.com/nevzatcirak/cirak/internal/i18n"
)

// CONSOLE-S4 (D174): the page of one agent, as `A-Agent` shows it, at /projects/<project>/<workspace>/<agent>: its face and name, what its craft does and in which project, whether it works now
// or when it last ran, the job Chat gave it, and the buttons of its workspace. There is NO box to write to it: the console acts, it does not talk with agents. CONSOLE-FIT-2 (D190) adds
// what it did, what it changed and the minutes of an open run, from its session's transcript model (agentwork.go); a block whose data is not read is left out, not drawn empty.

type agentPageView struct {
	Project, Workspace string
	// Quiet (CONSOLE-LIVE-28) is the one sentence that says why a stopped workspace's agent shows no work and what Start does; "" otherwise.
	Quiet            string
	Name             string // the name with its first letter capital
	FaceSrc, Letter  string
	Craft            string // what the craft does, in English ("" for a name that is not a craft)
	State            string // "Working for 14 minutes" (an open run of a known start), "Working now", "Idle" or "Idle. No run yet"
	LastRan, LastISO string // the time of the last run, UTC (the page's script writes it in the reader's own zone); "" when none
	Job              string // the title Chat gave the last job; "" when none
	EditorHref       string
	Acts             *wsActs // the Stop or Start of the agent's workspace (an agent has no button of its own: the workspace is what stops)
	ProjectHref      string
	// CONSOLE-FIT-2 (D190): the agent's work, nil when it cannot be read; Tab is "" (What it did) or "changes"; Href is the page's own address.
	Work *agentWork
	Tab  string
	Href string
	// CONSOLE-FIT-3: the request to merge that waits for this agent (MRG-2, the same card as Home's), and the Changes tab's label and sentence title.
	Merge        *mergeAskView
	ChangesLabel string // "Changes, 3 files"; "" when the tab is not offered
	ChangesTitle string // "Hopper changed 3 files"
	// CHANGED-LINES-1: the file whose lines are open (the route /changes/<n>), nil on the tab alone
	Open *changedFileView
	// ArchiveHref (ARCHIVE-PAGES) is G-Archive of this agent: archiving is on and the agent has a directory of its own; "" otherwise.
	ArchiveHref string
	// AGENT-PAGE (D212): the count beside the Changes row ("3 files"); the sentences of "Why <name>?" (NAMES-WHY, "" for a name that is not a craft's); the sentence for Chat to copy, for an
	// agent that has done nothing yet
	ChangesCount, Why, Say string
	// LANG-2b: the page's language, for the pieces of the card the agent's page shares with Home
	Lang i18n.Lang
}

// projectWriteWords are the second segments of the project's write templates; the gate never reads such a path as an agent's page (internal/console/gate.go keeps the same three).
var projectWriteWords = map[string]bool{"onboard": true, "limits": true, "publish": true}

// agentHref is the address of an agent's page, or the project's page for a workspace whose name the gate keeps for a write.
func agentHref(project, ws, agent string) string {
	if projectWriteWords[ws] {
		return projectsPrefix + project
	}
	return projectsPrefix + project + "/" + ws + "/" + agent
}

// splitAgentPath reads <project>/<workspace>/<agent>; ok is false for anything else.
func splitAgentPath(rest string) (project, ws, agent string, ok bool) {
	project, ws, agent, open, ok := splitAgentLinesPath(rest)
	return project, ws, agent, ok && open < 0
}

// splitAgentLinesPath reads <project>/<workspace>/<agent>, open -1, or <project>/<workspace>/<agent>/changes/<n> (CHANGED-LINES-1), open n; ok is false for anything else.
func splitAgentLinesPath(rest string) (project, ws, agent string, open int, ok bool) {
	p := strings.Split(rest, "/")
	open = -1
	if len(p) == 5 && p[3] == agentTabChanges {
		n, good := changedLinesIndex(p[4])
		if !good {
			return "", "", "", 0, false
		}
		open, p = n, p[:3]
	}
	if len(p) != 3 || !projectName(p[0]) || !pageAgentName.MatchString(p[1]) || !pageAgentName.MatchString(p[2]) {
		return "", "", "", 0, false
	}
	return p[0], p[1], p[2], open, true
}

// agentPageOf finds the agent in the model and builds its page; ok is false when the project, the workspace or the agent is not there.
func (d *dash) agentPageOf(ctx context.Context, l i18n.Lang, m ProjectPagesModel, project, ws, agent, tab string, open int) (*agentPageView, bool) {
	for _, p := range m.Rows {
		if p.Name != project {
			continue
		}
		for _, w := range projectWorkspaceViewsRaw(p.Workspaces) {
			if w.Name != ws {
				continue
			}
			for _, a := range w.Agents {
				if a.Name != agent {
					continue
				}
				v := &agentPageView{Project: project, Workspace: ws, Name: displayName(a.Name), Craft: displayName(crafts.Gloss(a.Name)), Job: cleanJobTitle(a.Title), ProjectHref: projectsPrefix + project, Lang: l}
				v.FaceSrc, v.Letter = agentFace(a.Name)
				v.Href = agentHref(project, ws, a.Name)
				if m.ArchiveOn && pageDir.MatchString(a.Directory) && a.Directory != "/work" && !projectWriteWords[ws] {
					v.ArchiveHref = v.Href + "/archive"
				}
				why, other := whyNoSession, ""
				if pageWorkspaceID.MatchString(w.ID) {
					v.Work, why, other = d.agentWorkOf(ctx, l, w.ID, a)
				}
				if v.Work == nil && a.Last != nil { // a stopped workspace: what the agent did last, read from the host; the same cleaning as a session's words
					if v.Work = d.agentWorkFromLast(*a.Last); v.Work != nil {
						why = ""
					}
				}
				if k := crafts.WhyKey(a.Name); k != "" {
					v.Why = l.T(k)
				}
				switch {
				case v.Work == nil && (w.State == "stopped" || w.State == "dormant"): // first: Start is what the person can do
					v.Quiet = l.T("agent.quiet.stopped", v.Name)
				case v.Work == nil && a.LastRun.IsZero() && !a.Running: // AGENT-PAGE item 3: nothing done yet, so nothing to explain: the sentence for Chat
					v.Say = l.T("agent.say", project, v.Name)
				case why != "": // AGENT-PAGE item 1: a page without work says why
					v.Quiet = l.T("agent.why."+why, v.Name, other)
				}
				if v.Work != nil && v.Work.Asked != "" { // CONSOLE-FIT-6: the job is the person's own sentence; the title only when the sentence is not read
					v.Job = v.Work.Asked
				} else if v.Job == "" && v.Work != nil {
					v.Job = cleanJobTitle(v.Work.Title)
				}
				if v.Job == "" && v.Work != nil { // AGENT-PAGE item 1: without a title, the first words Chat sent
					v.Job = v.Work.First
				}
				v.Merge = agentAsk(l, m, project, ws, a.Name, d.now())
				if n := agentChangedFiles(v.Work, v.Merge); n > 0 {
					v.ChangesLabel, v.ChangesTitle = l.T("agent.changesN", l.N("count.file", n)), l.T("agent.changedN", v.Name, l.N("count.file", n))
					v.ChangesCount = l.N("count.file", n)
				} else if v.Merge != nil {
					v.ChangesLabel, v.ChangesTitle = l.T("agent.changes"), l.T("agent.whatChanged", v.Name)
				}
				if tab == agentTabChanges && v.ChangesLabel != "" {
					v.Tab = agentTabChanges
				}
				_, lines := d.projects.(ChangedLinesSource)
				_, own := d.projects.(AgentLinesSource)
				if v.Work != nil && ((v.Merge != nil && lines) || (own && pageDir.MatchString(a.Directory))) { // CHANGED-LINES-2: or the agent's own copy // CHANGED-LINES-1: a file opens only where a request waits (agentAsk gives only one that waits), at its commit
					for i := range v.Work.Changes {
						v.Work.Changes[i].Href = v.Href + "/" + agentTabChanges + "/" + strconv.Itoa(i)
					}
				}
				if open >= 0 {
					if v.Work == nil || open >= len(v.Work.Changes) {
						return nil, false
					}
					v.Tab, v.Open = agentTabChanges, d.openChangedFile(ctx, v, w.ID, a.Name, a.Directory, open)
				}
				switch {
				case a.Running && v.Work != nil && v.Work.Open:
					v.State = workingFor(l, v.Work.Started, d.now())
				case a.Running:
					v.State = l.T("agent.working")
				case !a.LastRun.IsZero():
					v.State, v.LastRan, v.LastISO = idleWord(l, w.State), a.LastRun.UTC().Format("2006-01-02 15:04 UTC"), a.LastRun.UTC().Format(time.RFC3339)
				default:
					v.State = l.T("agent.noRun", idleWord(l, w.State))
				}
				views := []projWSView{{Name: w.Name, WID: ""}}
				if pageWorkspaceID.MatchString(w.ID) {
					views[0].WID = w.ID
				}
				d.attachWorkspaceControls(ctx, l, views)
				v.Acts, v.EditorHref = views[0].Acts, views[0].EditorHref
				if v.Acts != nil && v.Acts.Stop { // AGENT-PAGE item 2 (D212): the button stops the workspace, so it says so
					acts := *v.Acts
					acts.Label = l.T("ws.stopWorkspace")
					v.Acts = &acts
				}
				return v, true
			}
		}
	}
	return nil, false
}

// agentChangedFiles is the count of the Changes tab: the files the session's model counted, else the files of the pull request a waiting request would merge, else 0.
func agentChangedFiles(w *agentWork, ask *mergeAskView) int {
	if w != nil {
		if n := len(w.Changes) + w.ChangesMore; n > 0 {
			return n
		}
	}
	if ask != nil {
		return ask.Files
	}
	return 0
}

// idleWord is how an agent that does not work is called on its page: "Stopped" when its workspace is stopped (it cannot work until it is started), else "Idle" (HOME-ACCOUNT item 4).
func idleWord(l i18n.Lang, workspaceState string) string {
	if workspaceState == "stopped" || workspaceState == "dormant" {
		return l.T("agent.stopped")
	}
	return l.T("state.idle")
}
