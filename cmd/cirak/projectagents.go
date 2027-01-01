package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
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
	t, _ := lastRunsAndSessions(claudeDir, agents, layout)
	return t
}

// lastRunsAndSessions is lastRunByAgent with the session of that newest transcript too (LIVE-1, #3001): the name of the file without `.jsonl`, when it is a uuid, so that the console's live view can
// read the end of the Bridge's record of that session for an agent it has not seen work. The same walk, the same bounds: no further read.
func lastRunsAndSessions(claudeDir string, agents []string, layout int) (map[string]time.Time, map[string]string) {
	out, sess := map[string]time.Time{}, map[string]string{}
	walkTranscripts(claudeDir, agents, layout, func(who string, pr *os.Root, dir string) {
		if t, file := newestTranscriptFile(pr, dir); t.After(out[who]) {
			out[who] = t
			if u := strings.TrimSuffix(file, ".jsonl"); claudecode.ValidUUID(u) {
				sess[who] = u
			} else {
				delete(sess, who)
			}
		}
	})
	return out, sess
}

// walkTranscripts is the bounded walk of lastRunByAgent (same roots, same bounds, same naming rule): visit is called once for each transcript directory that is an agent's, with the agent's
// name, the `projects` root and the directory's name.
func walkTranscripts(claudeDir string, agents []string, layout int, visit func(who string, pr *os.Root, dir string)) {
	root, err := os.OpenRoot(claudeDir)
	if err != nil {
		return
	}
	defer root.Close()
	if fi, err := root.Lstat("projects"); err != nil || !fi.IsDir() { // a link there is not a directory (Lstat): nothing is read through it
		return
	}
	pr, err := root.OpenRoot("projects")
	if err != nil {
		return
	}
	defer pr.Close()
	d, err := pr.Open(".")
	if err != nil {
		return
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
			visit(who, pr, n)
		}
		if err != nil { // io.EOF or a failure: either way, no more
			break
		}
	}
}

// newestTranscript is the newest regular `.jsonl` file of one directory of the transcripts, read through the root in one bounded batch.
func newestTranscript(pr *os.Root, name string) time.Time {
	t, _ := newestTranscriptFile(pr, name)
	return t
}

// newestTranscriptFile is newestTranscript with the name of that file.
func newestTranscriptFile(pr *os.Root, name string) (time.Time, string) {
	sub, err := pr.OpenRoot(name)
	if err != nil {
		return time.Time{}, ""
	}
	defer sub.Close()
	d, err := sub.Open(".")
	if err != nil {
		return time.Time{}, ""
	}
	defer d.Close()
	files, _ := d.ReadDir(maxTranscriptFiles)
	var newest time.Time
	var file string
	for _, f := range files {
		if !f.Type().IsRegular() || !strings.HasSuffix(f.Name(), ".jsonl") {
			continue
		}
		if fi, err := f.Info(); err == nil && fi.ModTime().After(newest) {
			newest, file = fi.ModTime(), f.Name()
		}
	}
	return newest, file
}

// maxRunTail is how much of the end of a transcript is read to find where the newest run began: one read of at most this many bytes, for an agent that works now, never for the others.
const maxRunTail = 256 << 10

// runStartByAgent is, for the agents in `running`, the time of the newest prompt a person gave in the agent's newest transcript (the start of the run that works now), read from the last
// maxRunTail bytes only and through the same root and bounds as lastRunByAgent. A prompt is a `user` line whose message is text, not a tool result, and that is neither a sidechain (a subagent's) nor a meta line. Anything not found, unreadable or
// not a time gives no entry: the page then says "Working" and no minutes (HOME-MINUTES).
func runStartByAgent(claudeDir string, agents []string, layout int, running map[string]bool) map[string]time.Time {
	out := map[string]time.Time{}
	if len(running) == 0 {
		return out
	}
	newest := map[string]time.Time{}
	walkTranscripts(claudeDir, agents, layout, func(who string, pr *os.Root, dir string) {
		if !running[who] {
			return
		}
		mt, file := newestTranscriptFile(pr, dir)
		if file == "" || !mt.After(newest[who]) {
			return
		}
		newest[who] = mt
		sub, err := pr.OpenRoot(dir)
		if err != nil {
			return
		}
		defer sub.Close()
		delete(out, who)
		if t := promptTimeInTail(sub, file); !t.IsZero() {
			out[who] = t
		}
	})
	return out
}

// tailLine is the one shape of a transcript line that the tail readers (the run's start, the last words of a stopped agent) look at. A subagent's lines (isSidechain) and the harness's own
// (isMeta) are not the agent's thread: neither is what a person asked it nor what it said, so both readers skip them by the same rule (R2650-A P2-1, R2665-A P2-1; the rule of
// internal/adapters/claudecode/nativetail.go).
type tailLine struct {
	Type      string          `json:"type"`
	Sidechain bool            `json:"isSidechain"`
	Meta      bool            `json:"isMeta"`
	Timestamp string          `json:"timestamp"`
	Message   json.RawMessage `json:"message"`
}

// ofTheAgent says the line belongs to the agent's own thread.
func (l tailLine) ofTheAgent() bool { return !l.Sidechain && !l.Meta }

// promptTimeInTail reads the last maxRunTail bytes of one transcript and returns the time of its last prompt, or zero.
func promptTimeInTail(sub *os.Root, file string) time.Time {
	f, err := sub.Open(file)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return time.Time{}
	}
	off := int64(0)
	if fi.Size() > maxRunTail {
		off = fi.Size() - maxRunTail
	}
	buf := make([]byte, fi.Size()-off)
	n, _ := f.ReadAt(buf, off)
	lines := bytes.Split(buf[:n], []byte("\n"))
	if off > 0 && len(lines) > 0 {
		lines = lines[1:] // the first line of a tail may be cut
	}
	for i := len(lines) - 1; i >= 0; i-- {
		var l tailLine
		if json.Unmarshal(lines[i], &l) != nil || l.Type != "user" || !l.ofTheAgent() || !isPromptMessage(l.Message) {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, l.Timestamp); err == nil {
			return t
		}
		return time.Time{}
	}
	return time.Time{}
}

// isPromptMessage says a `user` message is a prompt: its content is a string, or a list that has a text item and no tool result.
func isPromptMessage(raw json.RawMessage) bool {
	var m struct {
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &m) != nil || len(m.Content) == 0 {
		return false
	}
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return s != ""
	}
	var items []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(m.Content, &items) != nil {
		return false
	}
	text := false
	for _, it := range items {
		switch it.Type {
		case "tool_result":
			return false
		case "text":
			text = true
		}
	}
	return text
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
	var sessions map[string]string // LIVE-1 (#3001): the newest session of each agent of the workspace being read, from the same walk as the times
	if lastRuns == nil {
		lastRuns = func(claudeDir string, agents []string, layout int) map[string]time.Time {
			t, s := lastRunsAndSessions(claudeDir, agents, layout)
			sessions = s
			return t
		}
	}
	lastWorks := e.lastWork
	if lastWorks == nil {
		lastWorks = lastWorkByAgent
	}
	runStarts := e.runStarts
	if runStarts == nil {
		runStarts = runStartByAgent
	}
	var firsts map[string]map[string]string
	if e.firstRequests != nil {
		firsts = e.firstRequests() // HOME-WORDS: one read for the project's workspaces
	}
	var ranModels map[string]map[string]string
	if e.models != nil {
		_, ranModels = e.models() // MODEL-PER-AGENT-2: what the last run of each agent really used (one read)
	}
	var shortJobs map[string]map[string]string
	if e.shortJobs != nil {
		shortJobs = e.shortJobs() // one read of the record for the project's workspaces (STORE-3041)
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
		sessions = nil
		last := lastRuns(filepath.Join(e.state, string(rec.ID), "claude"), names, layout)
		jobs := shortJobs[string(rec.ID)]
		runningNow := map[string]bool{}
		for _, a := range agents {
			if a.Running {
				runningNow[a.Name] = true
			}
		}
		starts := runStarts(filepath.Join(e.state, string(rec.ID), "claude"), names, layout, runningNow) // HOME-MINUTES: one bounded tail read per agent that works now
		var lastWork map[string]dashboard.AgentLast                                                      // CONSOLE-LIVE-28: a stopped workspace has no session for the Bridge to read: what its agents did last is read from the host
		if readsFromHost(rec.Status) {
			all := map[string]bool{}
			for _, n := range names {
				all[n] = true
			}
			lastWork = lastWorks(filepath.Join(e.state, string(rec.ID), "claude"), names, layout, all)
		}
		row := dashboard.ProjectWorkspaceRow{Name: rec.Binding.Name(), State: string(rec.Status), ID: string(rec.ID)} // AGENT-ARCHIVE-BTN: the archive button's path
		for _, a := range agents {
			agent := "" // layout 1: the repository is work/ itself
			if layout == 2 {
				agent = a.Name
			}
			var lw *dashboard.AgentLast
			if l, ok := lastWork[a.Name]; ok {
				lw = &l
			}
			row.Agents = append(row.Agents, dashboard.ProjectAgentRow{Last: lw, Name: a.Name, Directory: a.Directory, Branch: branchOf(filepath.Join(e.state, string(rec.ID), "work"), agent), Running: a.Running, LastRun: last[a.Name], RunStarted: starts[a.Name], Session: sessions[a.Name], ShortJob: jobs[a.Name], ModelRanShort: claudecode.ShortModelName(ranModels[string(rec.ID)][a.Name]), FirstRequest: firsts[string(rec.ID)][a.Name]})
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

// readsFromHost says the agents of a workspace in this state have no session the Bridge can read, so what they did last is read from the host (CONSOLE-LIVE-28).
func readsFromHost(s workspace.Status) bool {
	return s == workspace.StatusStopped || s == workspace.StatusDormant
}
