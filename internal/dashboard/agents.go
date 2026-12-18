package dashboard

import (
	"sort"
	"strings"
)

// D78: agent workspaces. A directory listed in console.agent_workspaces is the HOME of an agent (a worker of the project), not a repository: the sessions
// whose live directory is exactly that path are shown in an "Agents" section on the Overview and the Sessions page, and are not listed under
// Repositories or in the repository groups. Without the key nothing changes (no workspace, no section, the goldens stay).

// AgentWorkspace is one configured agent home. Path is absolute and clean (validated by the config); Label, Project and Harness are display text that
// passes the page's redactor and caps like every other free-text field.
type AgentWorkspace struct {
	Path    string
	Label   string
	Project string // the project the agent works on, "" when not named
	Harness string // an optional hint, "opencode" or "claudecode"
}

const maxAgentTextRunes = 40

// agentIndex maps a path to its workspace. A path appears at most once (the config refuses a duplicate); the first entry wins here as a second guard.
func agentIndex(ws []AgentWorkspace) map[string]AgentWorkspace {
	if len(ws) == 0 {
		return nil
	}
	m := make(map[string]AgentWorkspace, len(ws))
	for _, w := range ws {
		if _, dup := m[w.Path]; !dup && w.Path != "" {
			m[w.Path] = w
		}
	}
	return m
}

// listRows is the package listRows plus the agent classification: a row whose raw root is EXACTLY a configured path (not a path below it, not a path above
// it) carries the redacted label and project of that workspace. Matching uses the raw root, before the redactor and the caps change it.
func (d *dash) listRows(rows []Session) ([]sessionRow, string) {
	out, trunc := listRows(rows, d.red)
	if len(d.agents) == 0 {
		return out, trunc
	}
	for i := range out {
		w, ok := d.agents[rows[i].Root]
		if !ok {
			continue
		}
		out[i].IsAgent = true
		out[i].AgentLabel = displayText(d.red, w.Label, maxAgentTextRunes)
		out[i].AgentProject = displayText(d.red, w.Project, maxAgentTextRunes)
		out[i].AgentHarness = w.Harness
		if out[i].AgentLabel == "" {
			out[i].AgentLabel = "-"
		}
	}
	return out, trunc
}

// splitAgentRows separates the agent rows from the others, keeping the order of each.
func splitAgentRows(rows []sessionRow) (repo, agent []sessionRow) {
	for _, r := range rows {
		if r.IsAgent {
			agent = append(agent, r)
		} else {
			repo = append(repo, r)
		}
	}
	return repo, agent
}

// overviewAgent is one row of the Overview "Agents" table: one agent workspace with its sessions counted per state.
type overviewAgent struct {
	Label, Project, Harness string // Harness is the badge text (the hint, else the harnesses of its sessions)
	Root                    string
	Href                    string // the Sessions page filtered to this workspace
	StateChips              []overviewRepoState
	Sessions                []overviewRepoSession
	LastISO, LastAbs        string
	LastRel                 string // HTML only
	CodeHref                string
}

// buildAgents groups the agent rows by workspace (the label, then the path, order) into the Overview's Agents table.
func buildAgents(rows []sessionRow, codeLink func([]string, string) (string, bool), archived bool) []overviewAgent {
	byRoot := map[string][]sessionRow{}
	var order []string
	for _, r := range rows {
		if _, ok := byRoot[r.Root]; !ok {
			order = append(order, r.Root)
		}
		byRoot[r.Root] = append(byRoot[r.Root], r)
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := byRoot[order[i]][0], byRoot[order[j]][0]
		if a.AgentLabel != b.AgentLabel {
			return a.AgentLabel < b.AgentLabel
		}
		return order[i] < order[j]
	})
	admitted := make([]string, 0, len(rows))
	for _, r := range rows {
		admitted = append(admitted, r.Root)
	}
	out := make([]overviewAgent, 0, len(order))
	for _, root := range order {
		list := byRoot[root]
		key := RepoKey(root)
		a := overviewAgent{Label: list[0].AgentLabel, Project: list[0].AgentProject, Root: root, Href: sessionsHref(key, "", archived)}
		counts := map[string]int{}
		newest := ""
		var newestRow *sessionRow
		names := []string{}
		seen := map[string]bool{}
		for i := range list {
			r := &list[i]
			a.Sessions = append(a.Sessions, overviewRepoSession{ID: r.ID, Href: r.Href, State: r.State, StateLabel: r.StateLabel, StateClass: r.StateClass})
			counts[r.State]++
			if r.LastISO >= newest && r.LastISO != "" {
				newest, newestRow = r.LastISO, r
			}
			if !seen[r.HarnessName] {
				seen[r.HarnessName] = true
				names = append(names, r.HarnessName)
			}
		}
		// The badge shows the harnesses the sessions really belong to; the configured hint never replaces them (a wrong hint must not relabel a
		// session). A hint that names a harness none of the sessions uses is added as "<name> (configured)", so the difference stays visible.
		a.Harness = strings.Join(names, ", ")
		if h := list[0].AgentHarness; h != "" && !seen[harnessName(h)] {
			if a.Harness != "" {
				a.Harness += ", "
			}
			a.Harness += harnessName(h) + " (configured)"
		}
		a.StateChips = repoStateCounts(counts, key, archived)
		if newestRow != nil {
			a.LastISO, a.LastAbs = newestRow.LastISO, newestRow.LastActivity
		}
		if codeLink != nil {
			if href, ok := codeLink(admitted, root); ok {
				a.CodeHref = href
			}
		}
		out = append(out, a)
	}
	return out
}

// agentCodeHrefs sets AgentCodeHref of the agent rows of the Sessions page (the "Open in VS Code" link of the workspace; "" without a configured link).
func agentCodeHrefs(rows []sessionRow, codeLink func([]string, string) (string, bool)) {
	if codeLink == nil {
		return
	}
	admitted := make([]string, 0, len(rows))
	for _, r := range rows {
		admitted = append(admitted, r.Root)
	}
	for i := range rows {
		if rows[i].IsAgent {
			if href, ok := codeLink(admitted, rows[i].Root); ok {
				rows[i].AgentCodeHref = href
			}
		}
	}
}
