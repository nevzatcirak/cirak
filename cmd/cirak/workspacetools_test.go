package main

import (
	"context"
	"errors"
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
	e.useTools(func(ctx context.Context, id workspace.ID) (docker.ToolsReport, error) {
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
	e.useTools(func(context.Context, workspace.ID) (docker.ToolsReport, error) {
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
	e.useTools(func(context.Context, workspace.ID) (docker.ToolsReport, error) {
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
		e.useTools(func(context.Context, workspace.ID) (docker.ToolsReport, error) { return c.rep, c.err })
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
