package claudewire

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// SHOW-PROJ (D138): a session of a project's workspace is told as the project, the workspace's name in it, the agent and the path below the project (layout 1: the one agent `main` is the
// project's clone itself; layout 2: `work/<agent>` is the agent's clone). Never the clone root, never the state directory; a workspace of a configured root and a host directory are no project's.
const wsC = "ws_cccccccccccccccccccccccccc"

// ProjectPlace is what ClientPlace tells, gathered for the comparisons of this test.
type ProjectPlace struct{ Project, Workspace, Agent, Path string }

func placeOf(h *Harness, ctx context.Context, dir string) (ProjectPlace, bool) {
	p, w, a, r, ok := h.ClientPlace(ctx, dir)
	return ProjectPlace{p, w, a, r}, ok
}

func TestAProjectSessionIsToldItsProjectWorkspaceAgentAndPath(t *testing.T) {
	const clone = "/srv/cirak-clones/api"
	h, _, state := checkRig(t)
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) {
		return []WorkspaceDir{
			{ID: wsA, Work: filepath.Join(state, wsA, "work"), Claude: filepath.Join(state, wsA, "claude"), Root: clone, Project: "api", Layout: 1},
			{ID: wsB, Work: filepath.Join(state, wsB, "work"), Claude: filepath.Join(state, wsB, "claude"), Root: clone, Project: "api", Workspace: "second", Layout: 2},
			{ID: wsC, Work: filepath.Join(state, wsC, "work"), Claude: filepath.Join(state, wsC, "claude"), Root: "/srv/go"},
		}, nil
	})
	ctx := context.Background()
	a, b := filepath.Join(state, wsA, "work"), filepath.Join(state, wsB, "work")
	for dir, want := range map[string]ProjectPlace{
		a:                       {Project: "api", Workspace: "main", Agent: "main", Path: ""},
		a + "/pkg/sub":          {Project: "api", Workspace: "main", Agent: "main", Path: "pkg/sub"},
		b + "/builder":          {Project: "api", Workspace: "second", Agent: "builder", Path: ""},
		b + "/builder/cmd/tool": {Project: "api", Workspace: "second", Agent: "builder", Path: "cmd/tool"},
		b:                       {Project: "api", Workspace: "second"}, // work/ itself holds no agent
		b + "/Not_An_Agent/x":   {Project: "api", Workspace: "second"}, // not an agent's name: no agent and no path is told
	} {
		got, ok := placeOf(h, ctx, dir)
		if !ok || got != want {
			t.Errorf("ClientPlace(%q) = %+v %v, want %+v", dir, got, ok, want)
		}
		for _, v := range []string{got.Project, got.Workspace, got.Agent, got.Path} {
			if strings.Contains(v, clone) || strings.Contains(v, state) {
				t.Errorf("ClientPlace(%q) tells a path of Cirak's own: %+v", dir, got)
			}
		}
	}
	for _, dir := range []string{
		filepath.Join(state, wsC, "work") + "/proj", // a configured root: no project
		"/srv/host/app",                     // a host directory
		filepath.Join(state, wsA, "claude"), // inside a workspace but not its work directory
		filepath.Join(state, "ws_unknownunknownunknown00", "work"),
	} {
		if got, ok := placeOf(h, ctx, dir); ok {
			t.Errorf("ClientPlace(%q) = %+v, want none", dir, got)
		}
	}
	// a layout that could not be read: the project and the workspace are known, the agent and the path are not guessed
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) {
		return []WorkspaceDir{{ID: wsA, Work: filepath.Join(state, wsA, "work"), Claude: filepath.Join(state, wsA, "claude"), Root: clone, Project: "api"}}, nil
	})
	if got, ok := placeOf(h, ctx, a+"/pkg"); !ok || got != (ProjectPlace{Project: "api", Workspace: "main"}) {
		t.Errorf("an unknown layout: %+v %v", got, ok)
	}
	var none *Harness
	if _, ok := placeOf(none, ctx, a); ok {
		t.Error("a nil harness tells a place")
	}
}
