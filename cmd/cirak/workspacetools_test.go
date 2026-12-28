package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// TOOLCHAIN-3 (task #2050, ADR-038 A11 slice 2 (a)): the Bridge runs the first-open installer after it started the container and before the call that opens the workspace returns.

func TestTheInstallerRunsAfterAStartAndBeforeTheOpenReturns(t *testing.T) {
	f := newFakeWS()
	e := newEnsurer(f, "b1")
	var mu sync.Mutex
	var seq []string
	release := make(chan struct{})
	e.useTools(func(ctx context.Context, id workspace.ID, _ string) (docker.ToolsReport, error) {
		mu.Lock()
		seq = append(seq, "tools:"+string(id)+":starts="+string(rune('0'+atomic.LoadInt32(&f.starts))))
		mu.Unlock()
		<-release
		return docker.ToolsReport{}, nil
	})
	done := make(chan error, 1)
	go func() { _, _, _, err := e.workDir(context.Background(), "/srv/go", ""); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("the open returned (%v) while the installer was still running", err)
	case <-time.After(150 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if want := "tools:" + string(workspaceIDFor("b1", "/srv/go")) + ":starts=1"; len(seq) != 1 || seq[0] != want {
		t.Errorf("seq %q, want [%q] (called once, after the one start)", seq, want)
	}
}

func TestTheInstallerRunsOncePerOpenNotPerCallAndAgainAfterARestart(t *testing.T) {
	f := newFakeWS()
	e := newEnsurer(f, "b1")
	var n int32
	e.useTools(func(context.Context, workspace.ID, string) (docker.ToolsReport, error) {
		atomic.AddInt32(&n, 1)
		return docker.ToolsReport{}, nil
	})
	for i := 0; i < 3; i++ {
		if _, _, err := e.WorkDir(context.Background(), "/srv/go", ""); err != nil {
			t.Fatal(err)
		}
	}
	if atomic.LoadInt32(&n) != 1 {
		t.Errorf("%d runs for three calls on a running workspace", n)
	}
	id := workspaceIDFor("b1", "/srv/go")
	f.mu.Lock()
	w := f.byID[id]
	w.Status = workspace.StatusStopped
	f.byID[id] = w
	f.mu.Unlock()
	if _, _, err := e.WorkDir(context.Background(), "/srv/go", ""); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&n) != 2 {
		t.Errorf("%d runs after a restart, want 2", n)
	}
}

func TestTheInstallerIsOffForTheUntrustedTemplateAndWhenNotWired(t *testing.T) {
	f := newFakeWS()
	e := newWorkspaceEnsurer(f, "b1", ensureState, map[string]string{"/srv/u": workspace.UntrustedTemplate, "/srv/go": "go-worker"})
	e.mkSub = func(string, string, docker.ACL) error { return nil }
	var n int32
	if _, _, err := e.WorkDir(context.Background(), "/srv/go", ""); err != nil { // nothing wired: no call, no panic
		t.Fatal(err)
	}
	e.useTools(func(context.Context, workspace.ID, string) (docker.ToolsReport, error) {
		atomic.AddInt32(&n, 1)
		return docker.ToolsReport{}, nil
	})
	if _, _, err := e.WorkDir(context.Background(), "/srv/u", ""); err != nil {
		t.Fatal(err)
	}
	if atomic.LoadInt32(&n) != 0 {
		t.Error("the installer ran in an untrusted workspace (A1 3.7: the whole step is off)")
	}
}

func TestAProblemIsASentenceAndNeverRefusesTheOpen(t *testing.T) {
	for name, c := range map[string]struct {
		rep  docker.ToolsReport
		err  error
		want []string
	}{
		"a problem": {docker.ToolsReport{Problems: []docker.ToolProblem{{Tool: "node", Want: "22.99.0", Reason: "unknown_version"}}}, nil,
			[]string{"Node 22.99.0 was not installed: the vendor lists no such version."}},
		"an older wrapper": {docker.ToolsReport{Skipped: "no_command"}, nil, nil},
		"an error":         {docker.ToolsReport{}, errors.New("DAEMONSECRET boom"), nil},
	} {
		e := newEnsurer(newFakeWS(), "b1")
		e.useTools(func(context.Context, workspace.ID, string) (docker.ToolsReport, error) { return c.rep, c.err })
		_, _, got, err := e.workDir(context.Background(), "/srv/go", "")
		if err != nil {
			t.Errorf("%s: the open was refused: %v", name, err)
			continue
		}
		if strings.Join(got.toolProblems, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: %q", name, got.toolProblems)
		}
	}
}

// FIX-2057 (task #2060): with layout 2 a project's repository is /work/<agent>, so the installer is asked about the agent's own directory: at the open, and for a new agent in a running
// workspace (it may ask for another version); a layout 1 workspace is asked about /work as before; a call that changes nothing asks nothing.
func TestTheInstallerIsAskedAboutTheAgentsOwnDirectoryAtTheOpenAndForANewAgent(t *testing.T) {
	r := newAgentRig(t)
	r.e.bindTemplate = "go-worker" // the rig binds with the untrusted template, where the step is off
	var mu sync.Mutex
	var dirs []string
	r.e.useTools(func(_ context.Context, _ workspace.ID, dir string) (docker.ToolsReport, error) {
		mu.Lock()
		dirs = append(dirs, dir)
		mu.Unlock()
		return docker.ToolsReport{}, nil
	})
	ctx := context.Background()
	steps := []struct {
		agent string
		want  []string
	}{
		{"", []string{"/work/main"}},                                        // the open: the workspace is made, started and seeded with its first agent
		{"main", []string{"/work/main"}},                                    // an existing agent in a running workspace: nothing new
		{"", []string{"/work/main", "/work/nightingale"}},                   // a new agent (nightingale) in the running workspace: its own directory
		{"nightingale", []string{"/work/main", "/work/nightingale"}},        // nightingale again: nothing
		{"docs", []string{"/work/main", "/work/nightingale", "/work/docs"}}, // a new agent by name
	}
	for i, s := range steps {
		if _, _, _, err := r.e.workDirAgent(ctx, seedProject, s.agent, ""); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
		mu.Lock()
		got := strings.Join(dirs, ",")
		mu.Unlock()
		if got != strings.Join(s.want, ",") {
			t.Fatalf("step %d (agent %q): asked about %s, want %v", i, s.agent, got, s.want)
		}
	}
}

func TestTheInstallerOfALayout1WorkspaceIsAskedAboutWork(t *testing.T) {
	r := newAgentRig(t)
	r.e.bindTemplate = "go-worker"
	ctx := context.Background()
	if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
		t.Fatal(err)
	}
	delete(r.layout, r.dirOf()) // as a workspace made before: no layout file
	delete(r.agents, r.dirOf())
	f := r.ws.fakeWS
	f.mu.Lock()
	id := workspaceIDFor("b1", seedProject)
	w := f.byID[id]
	w.Status = workspace.StatusStopped // so that this call is an open
	f.byID[id] = w
	f.mu.Unlock()
	var dirs []string
	r.e.useTools(func(_ context.Context, _ workspace.ID, dir string) (docker.ToolsReport, error) {
		dirs = append(dirs, dir)
		return docker.ToolsReport{}, nil
	})
	if _, _, got, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil || got.layout != 1 || strings.Join(dirs, ",") != "/work" {
		t.Errorf("layout %d, asked about %v, err %v", got.layout, dirs, err)
	}
}

// The rig's own template is the untrusted one: the step is off there even for a layout 2 workspace.
func TestTheInstallerIsOffForAProjectOfTheUntrustedTemplate(t *testing.T) {
	r := newAgentRig(t)
	n := 0
	r.e.useTools(func(context.Context, workspace.ID, string) (docker.ToolsReport, error) {
		n++
		return docker.ToolsReport{}, nil
	})
	if _, _, _, err := r.e.workDirAgent(context.Background(), seedProject, "", ""); err != nil || n != 0 {
		t.Errorf("calls %d err %v", n, err)
	}
}

// The production wiring gives the ensurer the provider's installer (a rig that builds its own ensurer, as the real-Docker one does, must say so too: a pin so that the step cannot be left unwired).
func TestTheRuntimeWiresTheInstallerIntoTheEnsurer(t *testing.T) {
	b, err := os.ReadFile("workspaceruntime.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "ens.useTools(p.PrepareTools)") {
		t.Error("workspaceruntime.go does not give the ensurer the provider's PrepareTools")
	}
}

// MERGE-2057 (task #2073): with named workspaces of a project (#2054) the question is per workspace AND agent: each workspace is asked about its own id and its own /work/<agent>.
func TestTheInstallerIsAskedPerWorkspaceAndAgent(t *testing.T) {
	r := newAgentRig(t)
	r.e.bindTemplate = "go-worker"
	type ask struct {
		id  workspace.ID
		dir string
	}
	r.e.setProjectMaxWorkspaces(func(string) int { return 2 })
	var asks []ask
	r.e.useTools(func(_ context.Context, id workspace.ID, dir string) (docker.ToolsReport, error) {
		asks = append(asks, ask{id, dir})
		return docker.ToolsReport{}, nil
	})
	ctx := context.Background()
	_, id1, _, err := r.e.workDirNamed(ctx, seedProject, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	_, id2, _, err := r.e.workDirNamed(ctx, seedProject, "second", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if id1 == id2 {
		t.Fatal("two names, one workspace")
	}
	if len(asks) != 2 || asks[0] != (ask{id1, "/work/main"}) || asks[1] != (ask{id2, "/work/main"}) {
		t.Errorf("asked %v, want (%s /work/main) then (%s /work/main)", asks, id1, id2)
	}
}
