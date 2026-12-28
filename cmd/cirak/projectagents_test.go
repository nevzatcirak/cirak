package main

import (
	"strings"

	"context"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// SHARE-2 (task #2048): what the project page reads of a project's agents.

func touch(t *testing.T, path string, mod time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
}

func TestTheLastRunOfAnAgentIsItsNewestTranscriptAndTheLongestNameWins(t *testing.T) {
	cd := t.TempDir()
	d := filepath.Join(cd, "projects")
	t1, t2, t3, t4 := time.Unix(1_000_000, 0), time.Unix(2_000_000, 0), time.Unix(3_000_000, 0), time.Unix(4_000_000, 0)
	touch(t, filepath.Join(d, "-work-main", "u1.jsonl"), t1)
	touch(t, filepath.Join(d, "-work-main", "u2.jsonl"), t2)     // the newer one counts
	touch(t, filepath.Join(d, "-work-main-pkg", "u3.jsonl"), t3) // a session in a subdirectory of main
	touch(t, filepath.Join(d, "-work-a2", "u4.jsonl"), t1)
	touch(t, filepath.Join(d, "-work-a2-x", "u5.jsonl"), t4)  // agent a2-x exists: not a subdirectory x of a2
	touch(t, filepath.Join(d, "-work-ghost", "u6.jsonl"), t4) // no such agent
	touch(t, filepath.Join(d, "-home", "u7.jsonl"), t4)       // not a work directory
	touch(t, filepath.Join(d, "-work-a2", "notes.txt"), t4)   // not a transcript
	got := lastRunByAgent(cd, []string{"main", "a2", "a2-x"}, 2)
	if !got["main"].Equal(t3) || !got["a2"].Equal(t1) || !got["a2-x"].Equal(t4) || len(got) != 3 {
		t.Errorf("layout 2: %v", got)
	}
	// without agent a2-x the same directory is a subdirectory of a2
	if g := lastRunByAgent(cd, []string{"main", "a2"}, 2); !g["a2"].Equal(t4) {
		t.Errorf("without a2-x: %v", g)
	}
	// layout 1: every transcript under -work is the one agent's
	cd1 := t.TempDir()
	d1 := filepath.Join(cd1, "projects")
	touch(t, filepath.Join(d1, "-work", "u1.jsonl"), t1)
	touch(t, filepath.Join(d1, "-work-sub", "u2.jsonl"), t3)
	if g := lastRunByAgent(cd1, []string{"main"}, 1); !g["main"].Equal(t3) || len(g) != 1 {
		t.Errorf("layout 1: %v", g)
	}
	// unreadable: nothing, no error
	if g := lastRunByAgent(filepath.Join(cd, "nope"), []string{"main"}, 2); len(g) != 0 {
		t.Errorf("a missing directory: %v", g)
	}
	// a link is not followed
	d3 := filepath.Join(t.TempDir(), "projects")
	_ = os.MkdirAll(d3, 0o755)
	if err := os.Symlink(filepath.Join(d, "-work-main"), filepath.Join(d3, "-work-main")); err == nil {
		if g := lastRunByAgent(filepath.Dir(d3), []string{"main"}, 2); len(g) != 0 {
			t.Errorf("a link to a transcript directory was followed: %v", g)
		}
	}
}

func TestTheProjectsWorkspaceIsListedWithItsAgentsBranchesRunningAndLastRun(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ { // nakkas, demirci
		if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	id := workspaceIDFor("b1", seedProject)
	when := time.Unix(1_700_000_000, 0)
	var branches, runsDirs []string
	r.e.branchOf = func(work, agent string) string { branches = append(branches, work+"|"+agent); return "cirak/" + agent }
	r.e.lastRuns = func(dir string, agents []string, layout int) map[string]time.Time {
		runsDirs = append(runsDirs, dir)
		if layout != 2 || len(agents) != 2 {
			t.Errorf("last runs asked with layout %d and agents %v", layout, agents)
		}
		return map[string]time.Time{"demirci": when}
	}
	running := func(w workspace.ID, dir string) bool { return w == id && dir == "/work/nakkas" }
	rows := r.e.projectWorkspaces(ctx, "api", running)
	if len(rows) != 1 || rows[0].Name != "main" || len(rows[0].Agents) != 2 || rows[0].ID != string(id) { // AGENT-ARCHIVE-BTN: the archive button's path carries the ID
		t.Fatalf("rows %+v", rows)
	}
	a2, main := rows[0].Agents[0], rows[0].Agents[1] // the agents are listed by name: demirci, nakkas
	if a2.Name != "demirci" || a2.Directory != "/work/demirci" || a2.Branch != "cirak/demirci" || a2.Running || !a2.LastRun.Equal(when) ||
		main.Name != "nakkas" || main.Directory != "/work/nakkas" || main.Branch != "cirak/nakkas" || !main.Running || !main.LastRun.IsZero() {
		t.Errorf("agents %+v %+v", a2, main)
	}
	if want := ensureState + "/" + string(id) + "/claude"; len(runsDirs) != 1 || runsDirs[0] != want {
		t.Errorf("the transcripts were read in %v, want %s", runsDirs, want)
	}
	if len(branches) != 2 || branches[0] != ensureState+"/"+string(id)+"/work|demirci" {
		t.Errorf("the branches were read in %v", branches)
	}
	// a project that has no workspace, an unknown name and a binder that cannot say: none
	if rows := r.e.projectWorkspaces(ctx, "db", running); len(rows) != 0 {
		t.Errorf("a project without a workspace: %+v", rows)
	}
	if rows := r.e.projectWorkspaces(ctx, "../x", running); len(rows) != 0 {
		t.Errorf("a bad name: %+v", rows)
	}
}

// A workspace made before agents is layout 1: its one agent is main, its repository is work/ itself, and every transcript is its.
func TestAWorkspaceMadeBeforeAgentsIsListedWithTheOneAgentMain(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
		t.Fatal(err)
	}
	delete(r.layout, r.dirOf())
	var repos []string
	r.e.branchOf = func(work, agent string) string { repos = append(repos, work+"|"+agent); return "main" }
	rows := r.e.projectWorkspaces(ctx, "api", nil)
	if len(rows) != 1 || len(rows[0].Agents) != 1 || rows[0].Agents[0].Name != "main" || rows[0].Agents[0].Directory != "/work" || rows[0].Agents[0].Running {
		t.Fatalf("%+v", rows)
	}
	if len(repos) != 1 || repos[0] != ensureState+"/"+string(workspaceIDFor("b1", seedProject))+"/work|" { // layout 1: no agent, the repository is work/ itself
		t.Errorf("the repository of layout 1: %v", repos)
	}
}

// The page reader hands each project's rows to the page, and without a source of workspaces lists none.
func TestTheProjectPagesCarryEachProjectsWorkspaces(t *testing.T) {
	p := policyOf(t, 6144, 12288)
	var asked []string
	pp := &projectPages{reg: listRegStub{{Name: "api", Remote: "acme/api", State: "cloned"}, {Name: "db", Remote: "acme/db", State: "cloned"}}, tpls: p.templates, template: "go-worker",
		workspaces: func(_ context.Context, name string) []dashboard.ProjectWorkspaceRow {
			asked = append(asked, name)
			if name == "api" {
				return []dashboard.ProjectWorkspaceRow{{Name: "main", State: "running"}}
			}
			return nil
		}}
	m, err := pp.ProjectPagesOf(context.Background(), "api")
	if err != nil || len(m.Rows) != 2 || len(m.Rows[0].Workspaces) != 1 || m.Rows[0].Workspaces[0].Name != "main" || len(m.Rows[1].Workspaces) != 0 || len(asked) != 1 {
		t.Fatalf("%+v %v asked %v", m.Rows, err, asked)
	}
	pp.workspaces = nil
	if m, _ = pp.ProjectPagesOf(context.Background(), "api"); len(m.Rows[0].Workspaces) != 0 {
		t.Error("workspaces without a source")
	}
	// AGENT-ARCHIVE-BTN: the switch of the archive button travels with the model, on the page of one project and on the list
	if m.ArchiveOn {
		t.Error("the archive offered while it is off")
	}
	pp.archiveOn = true
	if m, _ = pp.ProjectPagesOf(context.Background(), "api"); !m.ArchiveOn {
		t.Error("the archive switch is not in the model")
	}
}

// Source pin: the page's source is given the ensurer's reader and the provider's run slots, or the page would list no agent and say nothing.
func TestTheProjectPagesSourceIsGivenTheEnsurersReaderAndTheRunSlots(t *testing.T) {
	b, err := os.ReadFile("projectpages.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "ens.projectWorkspaces(ctx, project, prov.AgentRunning)") {
		t.Error("projectpages.go does not give the page the agents of a project's workspaces")
	}
	if !strings.Contains(string(b), "\tp.archiveOn = agentArchiveOn(env, rt)\n") { // AGENT-ARCHIVE-BTN: the archive switch is the socket's and the artifact directory's (agentArchiveOn, tested above)
		t.Error("projectpages.go does not give the page the archive switch")
	}
}

// task #2075 (SPLIT-1 is in main): the page lists every workspace of the project, `main` first and then the further names in order, each with its own agents in its own directory.
func TestTheProjectPageListsEveryWorkspaceOfTheProjectMainFirst(t *testing.T) {
	r := newAgentRig(t)
	r.e.setProjectMaxWorkspaces(func(string) int { return 3 })
	ctx := context.Background()
	for _, n := range []string{"", "", "c", "b", "b"} { // main with 2 agents, c with 1, b with 2 (made after c: the order of the page is by name)
		if _, _, _, err := r.e.workDirNamed(ctx, seedProject, n, "", ""); err != nil {
			t.Fatalf("%q: %v", n, err)
		}
	}
	r.e.branchOf = func(work, agent string) string { return "cirak/" + agent }
	r.e.lastRuns = func(string, []string, int) map[string]time.Time { return nil }
	rows := r.e.projectWorkspaces(ctx, "api", func(workspace.ID, string) bool { return false })
	if len(rows) != 3 || rows[0].Name != "main" || rows[1].Name != "b" || rows[2].Name != "c" {
		t.Fatalf("workspaces %+v", rows)
	}
	for i, want := range []int{2, 2, 1} {
		if len(rows[i].Agents) != want {
			t.Errorf("%s has %d agents, want %d", rows[i].Name, len(rows[i].Agents), want)
		}
	}
	// the directories are each workspace's own: the names repeat, the workspaces differ
	if rows[0].Agents[0].Name != rows[1].Agents[0].Name {
		t.Errorf("main and b should each have an a2 and a main: %+v %+v", rows[0].Agents, rows[1].Agents)
	}
}

// task #2079, review #2076 P2-1: `claude/` is the container's (it is /home/ws/.claude there); a link in place of `projects`, or in place of a transcript directory, is read through by nothing.
func TestTheTranscriptScanFollowsNoLinkInATreeTheContainerWrites(t *testing.T) {
	other := t.TempDir() // another workspace's transcripts, which a link must not make the page read
	touch(t, filepath.Join(other, "projects", "-work-main", "u.jsonl"), time.Unix(5_000_000, 0))
	cd := t.TempDir()
	if err := os.Symlink(filepath.Join(other, "projects"), filepath.Join(cd, "projects")); err != nil {
		t.Skip("no symlinks here")
	}
	if g := lastRunByAgent(cd, []string{"main"}, 2); len(g) != 0 {
		t.Errorf("claude/projects as a link was read through: %v", g)
	}
	// a transcript directory that is a link to another directory outside projects
	cd2 := t.TempDir()
	pr := filepath.Join(cd2, "projects")
	_ = os.MkdirAll(pr, 0o755)
	if err := os.Symlink(filepath.Join(other, "projects", "-work-main"), filepath.Join(pr, "-work-main")); err != nil {
		t.Fatal(err)
	}
	if g := lastRunByAgent(cd2, []string{"main"}, 2); len(g) != 0 {
		t.Errorf("a transcript directory that is a link was read through: %v", g)
	}
	// a transcript file that is a link is not a transcript
	cd3 := t.TempDir()
	real := filepath.Join(other, "projects", "-work-main", "u.jsonl")
	if err := os.MkdirAll(filepath.Join(cd3, "projects", "-work-main"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(cd3, "projects", "-work-main", "x.jsonl")); err != nil {
		t.Fatal(err)
	}
	if g := lastRunByAgent(cd3, []string{"main"}, 2); len(g) != 0 {
		t.Errorf("a transcript that is a link counts: %v", g)
	}
}

// Source pin: the readers of the container's trees never use os.ReadDir (it reads a directory whole and sorts it, however many entries the container made): they read in bounded batches.
func TestTheReadersOfTheContainersTreesReadInBoundedBatches(t *testing.T) {
	b, err := os.ReadFile("projectagents.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "os.ReadDir(") {
		t.Error("projectagents.go reads a directory the container writes with os.ReadDir")
	}
}

// task #2079, review #2076 P3-2: the branch of an agent is read through a root of work/, so a name that was a directory when the agents were listed and is a link now is not followed.
func TestTheBranchOfAnAgentIsReadThroughARootAndAFollowedLinkIsNone(t *testing.T) {
	work := filepath.Join(t.TempDir(), "work")
	other := filepath.Join(t.TempDir(), "other")
	for _, d := range []string{filepath.Join(work, "a1", ".git"), filepath.Join(other, ".git")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	touch(t, filepath.Join(work, "a1", ".git", "HEAD"), time.Now())
	if err := os.WriteFile(filepath.Join(work, "a1", ".git", "HEAD"), []byte("ref: refs/heads/cirak/a1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, ".git", "HEAD"), []byte("ref: refs/heads/secret-project-branch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := agentBranch(work, "a1"); got != "cirak/a1" {
		t.Errorf("a real agent: %q", got)
	}
	if err := os.Symlink(other, filepath.Join(work, "a2")); err != nil {
		t.Fatal(err)
	}
	if got := agentBranch(work, "a2"); got != "" {
		t.Errorf("an agent name that is a link to another repository: %q", got)
	}
	if got := agentBranch(work, "nope"); got != "" {
		t.Errorf("a missing agent: %q", got)
	}
}

// task #2079, review #2076 P2-2 (a): the list of projects never reads a workspace; the page of one project reads its own and no other's.
func TestOnlyTheOneProjectsPageReadsItsWorkspaces(t *testing.T) {
	p := policyOf(t, 6144, 12288)
	var asked []string
	pp := &projectPages{reg: listRegStub{{Name: "api", Remote: "acme/api", State: "cloned"}, {Name: "db", Remote: "acme/db", State: "cloned"}}, tpls: p.templates, template: "go-worker",
		workspaces: func(_ context.Context, name string) []dashboard.ProjectWorkspaceRow {
			asked = append(asked, name)
			return []dashboard.ProjectWorkspaceRow{{Name: "main", State: "running"}}
		}}
	if m, err := pp.ProjectPages(context.Background()); err != nil || len(asked) != 0 || len(m.Rows[0].Workspaces) != 0 {
		t.Fatalf("the list read workspaces: %v %v", asked, err)
	}
	m, err := pp.ProjectPagesOf(context.Background(), "db")
	if err != nil || len(asked) != 1 || asked[0] != "db" || len(m.Rows) != 2 || len(m.Rows[0].Workspaces) != 0 || len(m.Rows[1].Workspaces) != 1 {
		t.Fatalf("the page of db: %v %v rows %+v", asked, err, m.Rows)
	}
}
