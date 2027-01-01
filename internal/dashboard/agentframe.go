package dashboard

import (
	"context"
	"sort"

	"github.com/nevzatcirak/cirak/internal/i18n"
)

// AGENT-WIDE (task #2844, D234, I-Agent-Desktop): from about 1000 px an agent's page stands in a frame: the agents by project at the left, the open one marked, the page beside it. The list is
// read the way Home and the workspaces page read theirs (withWorkspaceRows: the batch first, else a project at a time, the first few projects only); the project the page has already read is not
// read again. A phone does not see the list (dashboard.css): it keeps the page it has always had.

// frameAgent is one agent of the list: its page, its name, one line (working, its job, or no job yet) and its face.
type frameAgent struct {
	Href, Name, Line, FaceSrc, Letter string
	Current                           bool
}

// frameProject is one project of the list with its agents.
type frameProject struct {
	Name   string
	Agents []frameAgent
}

// agentFrame is the list at the left; nil leaves the page without the frame.
type agentFrame struct {
	Label    string
	Projects []frameProject
}

// maxFrameAgents is the agents of one project in the list; the open one is always there.
const maxFrameAgents = 12

// maxFrameProjects is the projects of the list (the open one among them). The frame is in the page at every width (the server cannot know a phone from a desktop), so what it costs is bounded:
// ONE batch read of at most this many projects (FIX-3036, E's P2-2 on #3036).
const maxFrameProjects = 8

// frameOpen and frameClose are put around the <main> of a page that stands in the frame; with no list (.Frame nil) they write nothing.
const frameOpen = `{{if .Frame}}<div class="aframe"><nav class="anav" aria-label="{{.Frame.Label}}">{{range .Frame.Projects}}<div role="group" aria-label="{{.Name}}"><p class="anav-h" aria-hidden="true">{{.Name}}</p>
{{range .Agents}}<a href="{{.Href}}"{{if .Current}} aria-current="page"{{end}}>{{if .FaceSrc}}<img class="face" src="{{.FaceSrc}}" alt="" width="32" height="32">{{else}}<span class="face face--letter" aria-hidden="true">{{.Letter}}</span>{{end}}<span class="anav-t"><span class="anav-n">{{.Name}}</span><span class="anav-l">{{.Line}}</span></span></a>
{{end}}</div>
{{end}}</nav><div class="abody">
{{end}}`

const frameClose = `{{if .Frame}}</div></div>{{end}}`

// agentWorkBlock is G-Work's block on an agent's page (AGENT-WIDE item 4), inside {{with .Agent}}: the shortest true sentence of its work. The page writes it
// twice, in the phone's place (under the rows, G-Agent) and at the right of a wide screen; dashboard.css shows one.
const agentWorkBlock = `<h2 class="agent-h">{{t $.Lang "arch.work"}}</h2><p class="agent-work-is">{{.WorkIs}}</p>`

// agentWorkChanges is the wide block's way to the changes; the phone has the Changes row above its block.
const agentWorkChanges = `{{if .ChangesLabel}}<p><a class="btn" href="{{.Href}}?tab=changes">{{.ChangesLabel}}</a></p>{{end}}`

// frameFor is the list of agents by project, with the agent project/ws/agent marked ("" marks none). m is the model the page has read (none: the list is read here): a project that has its rows
// there is not read again. nil when no project has an agent. Projects and History stand in the same frame (AGENT-WIDE item 5).
func (d *dash) frameFor(ctx context.Context, l i18n.Lang, m ProjectPagesModel, project, ws, agent string) *agentFrame {
	if d.projects == nil {
		return nil
	}
	list := m
	if _, isOne := d.projects.(ProjectOneSource); (isOne && project != "") || len(m.Rows) == 0 { // the page read its own project only, or no project: the list is the whole one, with the rows already read put in
		if lm, err := d.projects.ProjectPages(ctx); err == nil {
			lm.Rows = append([]ProjectPageRow(nil), lm.Rows...)
			for i := range lm.Rows {
				for _, r := range m.Rows {
					if r.Name == lm.Rows[i].Name && r.Name == project {
						lm.Rows[i] = r
						if len(r.Workspaces) == 0 { // read, and it holds none: not asked again
							lm.Rows[i].Held = &ProjectHeld{}
						}
					}
				}
			}
			list = lm
		}
	}
	list = d.frameRows(ctx, list, project)
	now, waits := d.now(), waitingSessions(d.liveSessionRows(ctx)) // LIVE-NITS (#3100 item 4): who waits, from the same source as the live map's
	f := &agentFrame{Label: l.T("frame.agents")}
	pick := framePick(list.Rows, project)
	for i, p := range list.Rows {
		if !pick[i] {
			continue
		}
		fp := frameProject{Name: p.Name}
		for _, w := range projectWorkspaceViewsRaw(p.Workspaces) {
			agents := append([]ProjectAgentRow(nil), w.Agents...)
			sort.SliceStable(agents, func(i, j int) bool { return agents[i].Running && !agents[j].Running }) // the project page's order: the agents that work first
			for _, a := range agents {
				cur := p.Name == project && w.Name == ws && a.Name == agent
				if len(fp.Agents) >= maxFrameAgents && !cur {
					continue
				}
				fa := frameAgent{Href: agentHref(p.Name, w.Name, a.Name), Name: displayName(a.Name), Current: cur}
				fa.FaceSrc, fa.Letter = agentFace(a.Name)
				switch t := cleanJobTitle(a.Title); {
				case a.Session != "" && waits[a.Session]:
					fa.Line = l.T("state.waiting")
				case a.Running && runWords(l, a.RunStarted, now) != "":
					fa.Line = l.T("frame.working", runWords(l, a.RunStarted, now))
				case a.Running:
					fa.Line = l.T("agent.working")
				case t != "":
					fa.Line = t
				default:
					fa.Line = l.T("frame.noJob")
				}
				fp.Agents = append(fp.Agents, fa)
			}
		}
		if len(fp.Agents) > 0 {
			f.Projects = append(f.Projects, fp)
		}
	}
	if len(f.Projects) == 0 {
		return nil
	}
	return f
}

// frameRows gives the list the rows of its first projects with ONE call of the batch (ProjectRowsSource), for at most maxFrameProjects of them, the open project included; a project that already
// has rows is not asked. A source without the batch is asked nothing: the list shows the projects the page has read (FIX-3036, E's P2-2: the frame never asks a project at a time).
func (d *dash) frameRows(ctx context.Context, m ProjectPagesModel, project string) ProjectPagesModel {
	many, ok := d.projects.(ProjectRowsSource)
	if !ok {
		return m
	}
	rows := append([]ProjectPageRow(nil), m.Rows...)
	var idx []int
	var names []string
	pick := framePick(rows, project)
	for i, r := range rows {
		if !pick[i] || len(r.Workspaces) > 0 || (r.Held != nil && r.Held.Workspaces == 0) {
			continue
		}
		idx = append(idx, i)
		names = append(names, r.Name)
	}
	if len(names) > 0 {
		if got := many.ProjectWorkspacesOf(ctx, names); got != nil {
			for _, i := range idx {
				if ws, ok := got[rows[i].Name]; ok {
					rows[i].Workspaces = ws
				}
			}
		}
	}
	m.Rows = rows
	return m
}

// framePick is the projects of the list: the first ones by the list's order, at most maxFrameProjects, the open project always among them.
func framePick(rows []ProjectPageRow, project string) map[int]bool {
	room := maxFrameProjects
	for _, r := range rows {
		if project != "" && r.Name == project && projectName(r.Name) {
			room-- // its place is kept
			break
		}
	}
	pick := map[int]bool{}
	for i, r := range rows {
		switch {
		case !projectName(r.Name):
		case project != "" && r.Name == project:
			pick[i] = true
		case room > 0:
			pick[i] = true
			room--
		}
	}
	return pick
}
