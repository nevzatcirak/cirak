package dashboard

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/nevzatcirak/cirak/internal/crafts"
)

// WORKSPACES-PAGE (task #2719 PR 2, D212, the approved G-Workspaces-Desktop): the list of workspaces is grouped by project (the project that was used last first), a table on a
// desktop and the same rows below each other on a phone. Each agent has its face, its name, its kind of work and its job on its own line; the state says "Working", "Ready" or "Asleep" in
// a quiet colour (a stopped workspace is nothing wrong); no workspace ID is shown (the page of one workspace needs it once, to confirm a removal); the workspaces of no project stand
// behind one closed line.

// wsAgentView is one agent of a workspace as the list says it.
type wsAgentView struct {
	Name, Gloss, FaceSrc, Letter, Job, Href string
}

// wsRow is one workspace of the list: its card (name, state, buttons) and its agents.
type wsRow struct {
	wsCard
	Agents    []wsAgentView
	Span      int    // the rows of the table the workspace's own cells cover
	Word      string // the quiet state word: Working, Ready, Asleep; else the card's own label
	Class     string
	StaleText string // the sentence of a stale profile, for the row that is behind
	NoAgents  string // what a row with no agent says: that none has worked, that the source could not be read, or nothing (no source)
}

// wsGroup is the workspaces of one project, or of none.
type wsGroup struct {
	Project string
	Count   string
	Rows    []wsRow
	newest  time.Time
}

// wsWord is the one word of a workspace in the list and its class: a workspace whose agents work (or whose sessions run) is Working, a running one that waits is Ready, a stopped or dormant one is
// Asleep; every other state keeps its own label and chip (a failure is not made quiet).
func wsWord(st wsState, working bool) (word, class string) {
	switch st.Label {
	case "Running":
		if working {
			return "Working", "wst-st wst-st--work"
		}
		return "Ready", "wst-st wst-st--ready"
	case "Stopped", "Dormant":
		return "Asleep", "wst-st wst-st--asleep"
	}
	return st.Label, st.Class
}

func workspaceCountText(n int) string {
	if n == 1 {
		return "1 workspace"
	}
	return fmt.Sprintf("%d workspaces", n)
}

// What a workspace row with no agent says (FIX-2738, E's P3-3): "no agent has worked here" only when the source was read and holds none; an unreadable source is said so; no source says nothing.
const (
	wsNoAgentsText   = "No agent has worked here yet."
	wsUnreadText     = "The agents could not be read just now."
	wsAgentsNotAsked = ""
)

// workspaceAgents reads the agents of every workspace from the projects source, by workspace ID: a source that cannot be read gives none, never an error; none is the sentence a workspace
// without an agent then says.
func (d *dash) workspaceAgents(ctx context.Context) (agents map[string][]wsAgentView, working map[string]bool, none string) {
	agents, working, none = map[string][]wsAgentView{}, map[string]bool{}, wsAgentsNotAsked
	if d.projects == nil {
		return
	}
	m, err := d.projects.ProjectPages(ctx)
	if err != nil {
		none = wsUnreadText
		return
	}
	none = wsNoAgentsText
	m = d.withWorkspaceRows(ctx, m)
	for _, p := range m.Rows {
		if !projectName(p.Name) {
			continue
		}
		for _, ws := range projectWorkspaceViewsRaw(p.Workspaces) {
			if !workspaceIDRe.MatchString(ws.ID) {
				continue
			}
			for _, a := range ws.Agents {
				v := wsAgentView{Name: displayName(a.Name), Gloss: crafts.Gloss(a.Name), Job: cleanJobTitle(a.Title), Href: agentHref(p.Name, ws.Name, a.Name)}
				v.FaceSrc, v.Letter = agentFace(a.Name)
				agents[ws.ID] = append(agents[ws.ID], v)
				working[ws.ID] = working[ws.ID] || a.Running
			}
		}
	}
	return
}

// maxWorkspaceProjects bounds the projects whose workspaces the page of workspaces reads one by one.
const maxWorkspaceProjects = 32

// withWorkspaceRows gives the page of workspaces the rows of each project's workspaces: the list of projects never reads a workspace (it only counts what a project holds), so a source that can answer
// for one project is asked for each project that holds a workspace, or is not known to hold none. A project it cannot answer for keeps the list's row (FIX-REMOVE-PAGE part 3, #2949: the page said
// "No agent has worked here yet." for workspaces that held agents).
func (d *dash) withWorkspaceRows(ctx context.Context, m ProjectPagesModel) ProjectPagesModel {
	one, ok := d.projects.(ProjectOneSource)
	if !ok {
		return m
	}
	rows := append([]ProjectPageRow(nil), m.Rows...)
	asked := 0
	for i, r := range rows {
		if len(r.Workspaces) > 0 || !projectName(r.Name) || (r.Held != nil && r.Held.Workspaces == 0) || asked >= maxWorkspaceProjects {
			continue
		}
		asked++
		if om, err := one.ProjectPagesOf(ctx, r.Name); err == nil {
			for _, or := range om.Rows {
				if or.Name == r.Name {
					rows[i].Workspaces = or.Workspaces
				}
			}
		}
	}
	m.Rows = rows
	return m
}

// workspaceGroups makes the groups of the list from the cards (in the source's order, newest use first is made here) and the agents of each; the workspaces of no project are the second answer.
func workspaceGroups(rows []WorkspaceRow, cards map[string]wsCard, agents map[string][]wsAgentView, working map[string]bool, noAgents string) (groups []wsGroup, none *wsGroup) {
	by := map[string]*wsGroup{}
	var noProject wsGroup
	for _, r := range rows {
		c, ok := cards[r.ID]
		if !ok {
			continue
		}
		row := wsRow{wsCard: c, Agents: agents[r.ID], NoAgents: noAgents}
		row.Span, row.StaleText = max(1, len(row.Agents)), workspaceStaleText
		row.Word, row.Class = wsWord(c.State, working[r.ID] || r.SessionsRunning > 0)
		g := &noProject
		if p := capText(r.Project, maxWorkspaceName); p != "" {
			if by[p] == nil {
				by[p] = &wsGroup{Project: p}
			}
			g = by[p]
		}
		g.Rows = append(g.Rows, row)
		if r.LastUse.After(g.newest) {
			g.newest = r.LastUse
		}
	}
	for _, g := range by {
		sortWsRows(g.Rows, rows)
		g.Count = workspaceCountText(len(g.Rows))
		groups = append(groups, *g)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if !groups[i].newest.Equal(groups[j].newest) {
			return groups[i].newest.After(groups[j].newest)
		}
		return groups[i].Project < groups[j].Project
	})
	if len(noProject.Rows) > 0 {
		sortWsRows(noProject.Rows, rows)
		noProject.Count = fmt.Sprintf("%d old workspaces without a project", len(noProject.Rows))
		if len(noProject.Rows) == 1 {
			noProject.Count = "1 old workspace without a project"
		}
		none = &noProject
	}
	return
}

// sortWsRows puts the newest used workspace first (stable: the source's order breaks a tie).
func sortWsRows(rs []wsRow, src []WorkspaceRow) {
	used := map[string]time.Time{}
	for _, r := range src {
		used[r.ID] = r.LastUse
	}
	sort.SliceStable(rs, func(i, j int) bool { return used[rs[i].ID].After(used[rs[j].ID]) })
}
