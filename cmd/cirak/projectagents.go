package main

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// SHARE-2 (task #2048, ADR-022 A2 section 6): what the console's project page tells of a project's workspaces and their agents. The reader only reads: the binder's records, the layout and the
// agents of each workspace, the provider's run slots, the branch of each agent's repository and the newest session transcript of each agent. It is the same set the catalog gives Chat, plus the
// branch and the last run, and no host path leaves it (the directories are the container's own, /work/<agent>).

// projectWorkspaceBinder is the part of the binder the page needs (wsbind.Binder has both methods): a project's name gives its root, and the root every live workspace bound there, one per name
// (A2 slice 2, SPLIT-1).
type projectWorkspaceBinder interface {
	RootOf(name string) (string, error)
	LookupAll(ctx context.Context, root string) ([]workspace.Record, error)
}

// maxTranscriptDirs and maxTranscriptFiles bound the scan of a workspace's transcripts for the last run of its agents.
const (
	maxTranscriptDirs  = 512
	maxTranscriptFiles = 256
)

// lastRunByAgent is the time of the newest session transcript of each agent of a workspace (task #2048). A session's transcript is `claude/projects/<encoded cwd>/<uuid>.jsonl` and the encoded
// working directory is `-work` for layout 1 and `-work-<agent>[-<subdirectory>]` for layout 2. Agent names may hold `-`, so a directory belongs to the agent with the LONGEST name that is
// the directory's name or a prefix of it before a `-` (`-work-a2-x` is agent `a2-x` when there is one, else a subdirectory `x` of `a2`). In layout 1 every transcript is the one agent's. Anything
// unreadable gives no time, never an error: the page says "no run yet".
func lastRunByAgent(projectsDir string, agents []string, layout int) map[string]time.Time {
	out := map[string]time.Time{}
	ents, err := os.ReadDir(projectsDir)
	if err != nil {
		return out
	}
	for i, e := range ents {
		if i >= maxTranscriptDirs {
			break
		}
		n := e.Name()
		if !e.IsDir() || e.Type()&os.ModeSymlink != 0 || n != "-work" && !strings.HasPrefix(n, "-work-") {
			continue
		}
		who := ""
		if layout != 2 {
			who = "main"
		} else {
			for _, a := range agents {
				if (n == "-work-"+a || strings.HasPrefix(n, "-work-"+a+"-")) && len(a) > len(who) {
					who = a
				}
			}
		}
		if who == "" {
			continue
		}
		files, err := os.ReadDir(filepath.Join(projectsDir, n))
		if err != nil {
			continue
		}
		for j, f := range files {
			if j >= maxTranscriptFiles {
				break
			}
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".jsonl") || f.Type()&os.ModeSymlink != 0 {
				continue
			}
			if fi, err := f.Info(); err == nil && fi.ModTime().After(out[who]) {
				out[who] = fi.ModTime()
			}
		}
	}
	return out
}

// projectWorkspaces lists the workspaces of a project with their agents, for the project's page. running says whether a run holds a slot in a container
// directory (docker.Provider.AgentRunning). A project whose workspaces cannot be read lists none. `main` comes first, then the further names in order.
func (e *workspaceEnsurer) projectWorkspaces(ctx context.Context, project string, running func(id workspace.ID, dir string) bool) []dashboard.ProjectWorkspaceRow {
	b, ok := e.binder.(projectWorkspaceBinder)
	if !ok {
		return nil
	}
	root, err := b.RootOf(project)
	if err != nil {
		return nil
	}
	recs, err := b.LookupAll(ctx, root)
	if err != nil {
		return nil
	}
	sort.SliceStable(recs, func(i, j int) bool { // `main` first, then the further names in order
		if (recs[i].Binding.Workspace == "") != (recs[j].Binding.Workspace == "") {
			return recs[i].Binding.Workspace == ""
		}
		return recs[i].Binding.Workspace < recs[j].Binding.Workspace
	})
	branchOf, lastRuns := e.branchOf, e.lastRuns
	if branchOf == nil {
		branchOf = seededBranch
	}
	if lastRuns == nil {
		lastRuns = lastRunByAgent
	}
	var out []dashboard.ProjectWorkspaceRow
	for _, rec := range recs {
		agents := e.catalogAgents(running)(rec)
		sd := e.seeder
		layout := 1
		if sd != nil && sd.layout2 && sd.layout != nil {
			if l, lerr := sd.layout(filepath.Join(e.state, string(rec.ID))); lerr == nil {
				layout = l
			}
		}
		names := make([]string, 0, len(agents))
		for _, a := range agents {
			names = append(names, a.Name)
		}
		last := lastRuns(filepath.Join(e.state, string(rec.ID), "claude", "projects"), names, layout)
		row := dashboard.ProjectWorkspaceRow{Name: rec.Binding.Name(), State: string(rec.Status)}
		for _, a := range agents {
			repo := filepath.Join(e.state, string(rec.ID), "work")
			if layout == 2 {
				repo = filepath.Join(repo, a.Name)
			}
			row.Agents = append(row.Agents, dashboard.ProjectAgentRow{Name: a.Name, Directory: a.Directory, Branch: branchOf(repo), Running: a.Running, LastRun: last[a.Name]})
		}
		out = append(out, row)
	}
	return out
}
