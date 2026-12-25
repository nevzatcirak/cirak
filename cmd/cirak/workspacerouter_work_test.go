package main

import (
	"errors"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WS-WRITE (task #1858, D119): the router tells the runner the rights of a workspace from the provider's spawner, and never sends a run that may write and run commands to the host.

type rightsSpawner struct {
	markSpawner
	rights string
}

func (s rightsSpawner) Rights() string { return s.rights }

func TestTheRouterViewCarriesTheRightsOfTheWorkspacesSpawner(t *testing.T) {
	const state = "/var/lib/cirak/ws-state"
	const id = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	for _, want := range []string{"read", "work"} {
		r := newWorkspaceRouter(state, markSpawner{"host"}, func(workspace.ID) (runner.Spawner, error) {
			return rightsSpawner{markSpawner{"ws"}, want}, nil
		})
		v, ok := r.ContainerView(state + "/" + id + "/work/sub")
		if !ok || v.Rights != want || v.Dir != "/work/sub" {
			t.Errorf("%s: view %+v %v", want, v, ok)
		}
	}
	// a spawner that states no rights is the read rights; a workspace whose spawner is refused has no view at all (the run is refused)
	r := newWorkspaceRouter(state, markSpawner{"host"}, func(workspace.ID) (runner.Spawner, error) { return markSpawner{"ws"}, nil })
	if v, ok := r.ContainerView(state + "/" + id + "/work"); !ok || v.Rights != "" {
		t.Errorf("a spawner with no rights: %+v %v", v, ok)
	}
	r = newWorkspaceRouter(state, markSpawner{"host"}, func(workspace.ID) (runner.Spawner, error) { return nil, errors.New("refused") })
	if _, ok := r.ContainerView(state + "/" + id + "/work"); ok {
		t.Error("a refused workspace has a view")
	}
}

func TestTheRouterNeverStartsAWorkArgvOnTheHost(t *testing.T) {
	const state = "/var/lib/cirak/ws-state"
	r := newWorkspaceRouter(state, markSpawner{"host"}, func(workspace.ID) (runner.Spawner, error) { return markSpawner{"ws"}, nil })
	argv, err := claudecode.BuildContainerWorkArgv(claudecode.ContainerWorkArgvConfig{UUID: "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f", MaxTurns: 3, Root: "/work/p",
		Transcript: claudecode.ContainerClaude + "/projects/-work-p/0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f.jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(runner.Spec{Path: "/x", Dir: "/srv/repos/proj", Argv: argv}); err == nil || err.Error() == "host" || !isReasonErr(err, workspace.ReasonWorkOff) {
		t.Fatalf("a work argv in a host directory: %v", err)
	}
	if _, err := r.Start(runner.Spec{Path: "/x", Dir: "/srv/repos/proj", Argv: []string{"-p"}}); err == nil || err.Error() != "host" {
		t.Fatalf("a read-only argv in a host directory is the host's as before: %v", err)
	}
}

func isReasonErr(err error, reason string) bool {
	var we *workspace.Error
	return errors.As(err, &we) && we.Reason == reason
}
