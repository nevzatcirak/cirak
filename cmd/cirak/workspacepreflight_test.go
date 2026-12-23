package main

import (
	"errors"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// D97 item 2 (task #1585): the router tells the runner which runs go into a container, with the same routing as Start, and their preflight is the provider's own spawner
// check (the workspace known, the apps volume as pinned, the rootless daemon, the run cap, the token, the pinned settings mounted read-only). A host directory is the
// runner's own (its host checks are unchanged); a directory of the state directory that is not a work directory is refused, never a host run.
func TestTheRouterGivesAWorkspaceRunTheProvidersPreflight(t *testing.T) {
	const state = "/var/lib/cirak/ws-state"
	const id = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	asked := 0
	var refuse error
	r := newWorkspaceRouter(state, markSpawner{"host"}, func(w workspace.ID) (runner.Spawner, error) {
		asked++
		if w != id {
			t.Errorf("asked for %s", w)
		}
		return markSpawner{"ws"}, refuse
	})
	var _ runner.ContainerPreflighter = r
	if _, ok := r.ContainerPreflight("/srv/repos/proj"); ok {
		t.Error("a host root is a container run")
	}
	if _, ok := r.ContainerPreflight("/var/lib/cirak/ws-state-other/x"); ok {
		t.Error("a sibling of the state directory is a container run")
	}
	check, ok := r.ContainerPreflight(state + "/" + id + "/work/proj")
	if !ok || check == nil {
		t.Fatal("a work directory is not a container run")
	}
	if err := check(); err != nil || asked != 1 {
		t.Fatalf("the preflight: %v (asked %d)", err, asked)
	}
	refuse = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonAppsVolume}
	var we *workspace.Error
	if err := check(); !errors.As(err, &we) || we.Reason != workspace.ReasonAppsVolume {
		t.Errorf("the provider's refusal is lost: %v", err)
	}
	// inside the state directory, not a work directory: a container run that is always refused (never the host's checks)
	for _, dir := range []string{state, state + "/" + id + "/claude", state + "/junk/work", "relative/dir"} {
		check, ok := r.ContainerPreflight(dir)
		if dir == "relative/dir" {
			if !ok || check() == nil {
				t.Errorf("%q: a relative directory is not refused", dir)
			}
			continue
		}
		if !ok || check == nil || check() == nil {
			t.Errorf("%q: not refused", dir)
		}
	}
	// a router over the root decides nothing: every directory is refused
	root := newWorkspaceRouter("/", markSpawner{"host"}, nil)
	if c, ok := root.ContainerPreflight("/srv/repos/proj"); !ok || c() == nil {
		t.Error("a router over / let a run take the host's checks")
	}
}
