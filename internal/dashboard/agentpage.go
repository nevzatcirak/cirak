package dashboard

import (
	"context"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/crafts"
)

// CONSOLE-S4 (D174): the page of one agent, as `A-Agent` shows it, at /projects/<project>/<workspace>/<agent>: its face and name, what its craft does and in which project, whether it works now
// or when it last ran, the job Chat gave it, and the buttons of its workspace. There is NO box to write to it: the console acts, it does not talk with agents. CONSOLE-FIT-2 (D190) adds
// what it did, what it changed and the minutes of an open run, from its session's transcript model (agentwork.go); a block whose data is not read is left out, not drawn empty.

type agentPageView struct {
	Project, Workspace string
	Name               string // the name with its first letter capital
	FaceSrc, Letter    string
	Craft              string // what the craft does, in English ("" for a name that is not a craft)
	State              string // "Working for 14 minutes" (an open run of a known start), "Working now", "Idle" or "Idle. No run yet"
	LastRan, LastISO   string // the time of the last run, UTC (the page's script writes it in the reader's own zone); "" when none
	Job                string // the title Chat gave the last job; "" when none
	EditorHref         string
	Acts               *wsActs // the Stop or Start of the agent's workspace (an agent has no button of its own: the workspace is what stops)
	ProjectHref        string
	// CONSOLE-FIT-2 (D190): the agent's work, nil when it cannot be read; Tab is "" (What it did) or "changes"; Href is the page's own address.
	Work *agentWork
	Tab  string
	Href string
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
	p := strings.Split(rest, "/")
	if len(p) != 3 || !projectName(p[0]) || !pageAgentName.MatchString(p[1]) || !pageAgentName.MatchString(p[2]) {
		return "", "", "", false
	}
	return p[0], p[1], p[2], true
}

// agentPageOf finds the agent in the model and builds its page; ok is false when the project, the workspace or the agent is not there.
func (d *dash) agentPageOf(ctx context.Context, m ProjectPagesModel, project, ws, agent, tab string) (*agentPageView, bool) {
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
				v := &agentPageView{Project: project, Workspace: ws, Name: displayName(a.Name), Craft: displayName(crafts.Gloss(a.Name)), Job: cleanJobTitle(a.Title), ProjectHref: projectsPrefix + project}
				v.FaceSrc, v.Letter = agentFace(a.Name)
				v.Href = agentHref(project, ws, a.Name)
				if pageWorkspaceID.MatchString(w.ID) {
					v.Work = d.agentWorkOf(ctx, w.ID, a)
				}
				if v.Job == "" && v.Work != nil {
					v.Job = cleanJobTitle(v.Work.Title)
				}
				if tab == agentTabChanges && v.Work != nil && v.Work.ChangesLabel != "" {
					v.Tab = agentTabChanges
				}
				switch {
				case a.Running && v.Work != nil && v.Work.Open:
					v.State = workingFor(v.Work.Started, d.now())
				case a.Running:
					v.State = "Working now"
				case !a.LastRun.IsZero():
					v.State, v.LastRan, v.LastISO = "Idle", a.LastRun.UTC().Format("2006-01-02 15:04 UTC"), a.LastRun.UTC().Format(time.RFC3339)
				default:
					v.State = "Idle. No run yet"
				}
				views := []projWSView{{Name: w.Name, WID: ""}}
				if pageWorkspaceID.MatchString(w.ID) {
					views[0].WID = w.ID
				}
				d.attachWorkspaceControls(ctx, views)
				v.Acts, v.EditorHref = views[0].Acts, views[0].EditorHref
				if v.Acts != nil && v.Acts.Stop && len(w.Agents) == 1 { // the button stops the workspace: it says the agent's name only when the agent is all that stops
					acts := *v.Acts
					acts.Label = "Stop " + v.Name
					v.Acts = &acts
				}
				return v, true
			}
		}
	}
	return nil, false
}
