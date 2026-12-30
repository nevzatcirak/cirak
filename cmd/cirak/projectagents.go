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
// the directory's name or a prefix of it before a `-` (`-work-a2-x` is agent `a2-x` when there is one, else a subdirectory `x` of `a2`). In layout 1 every transcript is the one agent's.
// claudeDir is the workspace's `claude` directory, which the CONTAINER can write (it is /home/ws/.claude there): it is opened through an os.Root, `projects` must be a real directory (not a link),
// each transcript directory is opened through that root and read in one bounded batch, only regular `.jsonl` files count, and no read goes past maxTranscriptDirs directories or
// maxTranscriptFiles files each (task #2079, review #2076 P2-1 and P2-2). Anything unreadable gives no time, never an error: the page says "no run yet".
func lastRunByAgent(claudeDir string, agents []string, layout int) map[string]time.Time {
	out := map[string]time.Time{}
	root, err := os.OpenRoot(claudeDir)
	if err != nil {
		return out
	}
	defer root.Close()
	if fi, err := root.Lstat("projects"); err != nil || !fi.IsDir() { // a link there is not a directory (Lstat): nothing is read through it
		return out
	}
	pr, err := root.OpenRoot("projects")
	if err != nil {
		return out
	}
	defer pr.Close()
	d, err := pr.Open(".")
	if err != nil {
		return out
	}
	defer d.Close()
	seen := 0
	for seen < maxTranscriptDirs {
		ents, err := d.ReadDir(128)
		for _, e := range ents {
			if seen++; seen > maxTranscriptDirs {
				break
			}
			n := e.Name()
			if !e.IsDir() || n != "-work" && !strings.HasPrefix(n, "-work-") {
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
			if t := newestTranscript(pr, n); t.After(out[who]) {
				out[who] = t
			}
		}
		if err != nil { // io.EOF or a failure: either way, no more
			break
		}
	}
	return out
}

// newestTranscript is the newest regular `.jsonl` file of one directory of the transcripts, read through the root in one bounded batch.
func newestTranscript(pr *os.Root, name string) time.Time {
	sub, err := pr.OpenRoot(name)
	if err != nil {
		return time.Time{}
	}
	defer sub.Close()
	d, err := sub.Open(".")
	if err != nil {
		return time.Time{}
	}
	defer d.Close()
	files, _ := d.ReadDir(maxTranscriptFiles)
	var newest time.Time
	for _, f := range files {
		if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".jsonl") {
			continue
		}
		if fi, err := f.Info(); err == nil && fi.ModTime().After(newest) {
			newest = fi.ModTime()
		}
	}
	return newest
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
		branchOf = agentBranch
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
		last := lastRuns(filepath.Join(e.state, string(rec.ID), "claude"), names, layout)
		row := dashboard.ProjectWorkspaceRow{Name: rec.Binding.Name(), State: string(rec.Status), ID: string(rec.ID)} // AGENT-ARCHIVE-BTN: the archive button's path
		for _, a := range agents {
			agent := "" // layout 1: the repository is work/ itself
			if layout == 2 {
				agent = a.Name
			}
			row.Agents = append(row.Agents, dashboard.ProjectAgentRow{Name: a.Name, Directory: a.Directory, Branch: branchOf(filepath.Join(e.state, string(rec.ID), "work"), agent), Running: a.Running, LastRun: last[a.Name]})
		}
		out = append(out, row)
	}
	return out
}

// projectHeld counts the workspaces of a project and their agents for the Projects list (CONSOLE-LIVE-28): the same records and the same catalog as projectWorkspaces, but no running state,
// no branch and no transcript is read, so the list stays cheap. nil when the project's workspaces cannot be listed.
func (e *workspaceEnsurer) projectHeld(ctx context.Context, project string) *dashboard.ProjectHeld {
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
	h := &dashboard.ProjectHeld{}
	for _, rec := range recs {
		h.Workspaces++
		h.Agents += len(e.catalogAgents(nil)(rec))
	}
	return h
}
