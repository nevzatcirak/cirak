package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FIX-2859-2 (E's P2 of #2882): the cost of Home's rows is measured over real files, not over a fake source. A tree of fake transcripts, 24 projects x 3 workspaces x 3 agents, read through the
// real projectWorkspaces (the real last-run, last-work, run-start and branch readers).

type costBinder struct {
	projectBinder
	recs map[string][]workspace.Record
}

func (b costBinder) RootOf(name string) (string, error) { return "/root/" + name, nil }
func (b costBinder) LookupAll(_ context.Context, root string) ([]workspace.Record, error) {
	return append([]workspace.Record(nil), b.recs[strings.TrimPrefix(root, "/root/")]...), nil
}

// costTree makes the tree: every agent has transcripts files of about fileKiB each, a branch, and one agent per project works now.
func costTree(t *testing.T, projects, wss, agents, files, fileKiB int) (*workspaceEnsurer, []string, func(workspace.ID, string) bool) {
	t.Helper()
	state := t.TempDir()
	b := costBinder{recs: map[string][]workspace.Record{}}
	var names []string
	agentNames := []string{"arf", "biruni", "euler", "gauss", "lovelace"}[:agents]
	line := `{"type":"user","timestamp":"2026-12-30T10:00:00.000Z","message":{"role":"user","content":"` + strings.Repeat("x", 900) + `"}}` + "\n"
	body := strings.Repeat(line, fileKiB)
	for i := 0; i < projects; i++ {
		p := fmt.Sprintf("proj%02d", i)
		names = append(names, p)
		for w := 0; w < wss; w++ {
			wsName := ""
			if w > 0 {
				wsName = fmt.Sprintf("w%d", w)
			}
			id := workspace.ID(fmt.Sprintf("ws_%s%s", strings.Repeat("a", 24), fmt.Sprintf("%02d", i*wss+w)))
			status := workspace.StatusStopped
			if w == 0 {
				status = workspace.StatusRunning
			}
			b.recs[p] = append(b.recs[p], workspace.Record{ID: id, Template: "go-worker", Status: status, Binding: workspace.Binding{Project: p, Workspace: wsName}})
			for _, a := range agentNames {
				claude := filepath.Join(state, string(id), "claude", "projects", "-work-"+a)
				if err := os.MkdirAll(claude, 0o700); err != nil {
					t.Fatal(err)
				}
				for f := 0; f < files; f++ {
					if err := os.WriteFile(filepath.Join(claude, fmt.Sprintf("s%02d.jsonl", f)), []byte(body), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				g := filepath.Join(state, string(id), "work", a, ".git")
				if err := os.MkdirAll(g, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(g, "HEAD"), []byte("ref: refs/heads/cirak/"+a+"\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	e := &workspaceEnsurer{state: state, binder: b, seeder: &workspaceSeeder{layout2: true,
		layout: func(string) (int, error) { return 2, nil },
		agents: func(string) ([]string, error) { return agentNames, nil }}}
	running := func(_ workspace.ID, dir string) bool { return strings.HasSuffix(dir, "/arf") }
	return e, names, running
}

// homeRowsBudget is the bound the cost is judged by: the whole of Home's per-project reads over 24 projects x 3 workspaces x 3 agents (8 transcripts of 64 KiB an agent) must take under it. On the
// development host, warm cache, the figure is about 45 ms (one reading); the bound is 40 times that, so that a slow disk or a loaded runner does not fail it and a read that grows with the size of a
// transcript (or a walk that repeats) does. A cold cache is not measured.
const homeRowsBudget = 2 * time.Second

func TestTwentyFourProjectsOverRealTranscriptsAreReadWithinTheBound(t *testing.T) {
	e, names, running := costTree(t, 24, 3, 3, 8, 64)
	start := time.Now()
	rows, agents := 0, 0
	for _, p := range names {
		for _, r := range e.projectWorkspaces(context.Background(), p, running) {
			rows++
			agents += len(r.Agents)
			for _, a := range r.Agents {
				if a.Branch == "" || a.Name == "" {
					t.Fatalf("an agent of %s without its branch: %+v", p, a)
				}
			}
		}
	}
	took := time.Since(start)
	if rows != 72 || agents != 216 {
		t.Fatalf("%d workspace rows and %d agent rows, want 72 and 216", rows, agents)
	}
	t.Logf("24 projects x 3 workspaces x 3 agents, 8 transcripts of 64 KiB each: %v", took)
	if took > homeRowsBudget {
		t.Errorf("the reads took %v, over the bound %v", took, homeRowsBudget)
	}
}
