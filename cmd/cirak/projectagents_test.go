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
	d := t.TempDir()
	t1, t2, t3, t4 := time.Unix(1_000_000, 0), time.Unix(2_000_000, 0), time.Unix(3_000_000, 0), time.Unix(4_000_000, 0)
	touch(t, filepath.Join(d, "-work-main", "u1.jsonl"), t1)
	touch(t, filepath.Join(d, "-work-main", "u2.jsonl"), t2)     // the newer one counts
	touch(t, filepath.Join(d, "-work-main-pkg", "u3.jsonl"), t3) // a session in a subdirectory of main
	touch(t, filepath.Join(d, "-work-a2", "u4.jsonl"), t1)
	touch(t, filepath.Join(d, "-work-a2-x", "u5.jsonl"), t4)  // agent a2-x exists: not a subdirectory x of a2
	touch(t, filepath.Join(d, "-work-ghost", "u6.jsonl"), t4) // no such agent
	touch(t, filepath.Join(d, "-home", "u7.jsonl"), t4)       // not a work directory
	touch(t, filepath.Join(d, "-work-a2", "notes.txt"), t4)   // not a transcript
	got := lastRunByAgent(d, []string{"main", "a2", "a2-x"}, 2)
	if !got["main"].Equal(t3) || !got["a2"].Equal(t1) || !got["a2-x"].Equal(t4) || len(got) != 3 {
		t.Errorf("layout 2: %v", got)
	}
	// without agent a2-x the same directory is a subdirectory of a2
	if g := lastRunByAgent(d, []string{"main", "a2"}, 2); !g["a2"].Equal(t4) {
		t.Errorf("without a2-x: %v", g)
	}
	// layout 1: every transcript under -work is the one agent's
	d1 := t.TempDir()
	touch(t, filepath.Join(d1, "-work", "u1.jsonl"), t1)
	touch(t, filepath.Join(d1, "-work-sub", "u2.jsonl"), t3)
	if g := lastRunByAgent(d1, []string{"main"}, 1); !g["main"].Equal(t3) || len(g) != 1 {
		t.Errorf("layout 1: %v", g)
	}
	// unreadable: nothing, no error
	if g := lastRunByAgent(filepath.Join(d, "nope"), []string{"main"}, 2); len(g) != 0 {
		t.Errorf("a missing directory: %v", g)
	}
	// a link is not followed
	d3 := t.TempDir()
	if err := os.Symlink(d, filepath.Join(d3, "-work-main")); err == nil {
		if g := lastRunByAgent(d3, []string{"main"}, 2); len(g) != 0 {
			t.Errorf("a link was followed: %v", g)
		}
	}
}

func TestTheProjectsWorkspaceIsListedWithItsAgentsBranchesRunningAndLastRun(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ { // main, a2
		if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	id := workspaceIDFor("b1", seedProject)
	when := time.Unix(1_700_000_000, 0)
	var branches, runsDirs []string
	r.e.branchOf = func(repo string) string { branches = append(branches, repo); return "cirak/" + filepath.Base(repo) }
	r.e.lastRuns = func(dir string, agents []string, layout int) map[string]time.Time {
		runsDirs = append(runsDirs, dir)
		if layout != 2 || len(agents) != 2 {
			t.Errorf("last runs asked with layout %d and agents %v", layout, agents)
		}
		return map[string]time.Time{"a2": when}
	}
	running := func(w workspace.ID, dir string) bool { return w == id && dir == "/work/main" }
	rows := r.e.projectWorkspaces(ctx, "api", running)
	if len(rows) != 1 || rows[0].Name != "main" || len(rows[0].Agents) != 2 {
		t.Fatalf("rows %+v", rows)
	}
	a2, main := rows[0].Agents[0], rows[0].Agents[1]
	if a2.Name != "a2" || a2.Directory != "/work/a2" || a2.Branch != "cirak/a2" || a2.Running || !a2.LastRun.Equal(when) ||
		main.Name != "main" || main.Directory != "/work/main" || main.Branch != "cirak/main" || !main.Running || !main.LastRun.IsZero() {
		t.Errorf("agents %+v %+v", a2, main)
	}
	if want := ensureState + "/" + string(id) + "/claude/projects"; len(runsDirs) != 1 || runsDirs[0] != want {
		t.Errorf("the transcripts were read in %v, want %s", runsDirs, want)
	}
	if len(branches) != 2 || branches[0] != ensureState+"/"+string(id)+"/work/a2" {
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
	r.e.branchOf = func(repo string) string { repos = append(repos, repo); return "main" }
	rows := r.e.projectWorkspaces(ctx, "api", nil)
	if len(rows) != 1 || len(rows[0].Agents) != 1 || rows[0].Agents[0].Name != "main" || rows[0].Agents[0].Directory != "/work" || rows[0].Agents[0].Running {
		t.Fatalf("%+v", rows)
	}
	if len(repos) != 1 || repos[0] != ensureState+"/"+string(workspaceIDFor("b1", seedProject))+"/work" {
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
	m, err := pp.ProjectPages(context.Background())
	if err != nil || len(m.Rows) != 2 || len(m.Rows[0].Workspaces) != 1 || m.Rows[0].Workspaces[0].Name != "main" || len(m.Rows[1].Workspaces) != 0 || len(asked) != 2 {
		t.Fatalf("%+v %v asked %v", m.Rows, err, asked)
	}
	pp.workspaces = nil
	if m, _ = pp.ProjectPages(context.Background()); len(m.Rows[0].Workspaces) != 0 {
		t.Error("workspaces without a source")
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
	r.e.branchOf = func(repo string) string { return "cirak/" + filepath.Base(repo) }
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
