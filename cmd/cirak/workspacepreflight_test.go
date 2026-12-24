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

// WIRE-1e-2 (task #1621, D101 items 2 and 3): the router tells the runner how a container run sees its paths, with Start's own routing: a workspace's work directory is
// /work (and below) in the container, and the transcript of such a run lives in that workspace's claude directory; nothing else has a view. Inside is the whole state
// directory (and its other spellings): a host run never resumes a transcript there.
func TestTheRouterGivesAWorkspaceRunItsContainerView(t *testing.T) {
	const state = "/var/lib/cirak/ws-state"
	const id = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	r := newWorkspaceRouter(state, markSpawner{"host"}, func(workspace.ID) (runner.Spawner, error) { return markSpawner{"ws"}, nil }, "/srv/alias-of-state")
	var _ runner.ContainerMapper = r
	for dir, want := range map[string]string{state + "/" + id + "/work": "/work", state + "/" + id + "/work/proj": "/work/proj", state + "/" + id + "/work/a/b": "/work/a/b"} {
		v, ok := r.ContainerView(dir)
		if !ok || v.Dir != want || v.ClaudeHost != state+"/"+id+"/claude" {
			t.Errorf("%s: %+v %v", dir, v, ok)
		}
	}
	for _, dir := range []string{"/srv/repos/proj", state, state + "/" + id, state + "/" + id + "/claude", state + "/" + id + "/workx", state + "/junk/work", state + "/" + id + "/work/../claude",
		state + "/" + id + "/work/", "relative/dir", "", "/srv/alias-of-state/" + id + "/work"} {
		if v, ok := r.ContainerView(dir); ok {
			t.Errorf("%q has a view: %+v", dir, v)
		}
	}
	for p, want := range map[string]bool{state + "/" + id + "/claude/projects/-work/u.jsonl": true, state: true, state + "x/y": false, "/home/u/.claude/projects/n/u.jsonl": false,
		"/srv/alias-of-state/x": true, state + "/a/../../etc": true} {
		if got := r.Inside(p); got != want {
			t.Errorf("Inside(%q) = %v, want %v", p, got, want)
		}
	}
	if root := newWorkspaceRouter("/", markSpawner{"host"}, nil); !root.Inside("/anything") {
		t.Error("a router over the root must count every path as inside (it starts nothing anyway)")
	}
}
