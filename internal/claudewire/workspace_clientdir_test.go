package claudewire

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// Task #1842: what a client is told for a session directory. A registered workspace's directory is its lifecycle root plus the path below the work directory; a host directory is itself;
// everything inside a workspace's state directory that cannot be translated is "" and never the state path.

func TestAWorkspaceSessionDirectoryIsToldAsItsRootPlusTheRelativePath(t *testing.T) {
	h, _, state := checkRig(t)
	ctx := context.Background()
	work := filepath.Join(state, wsA, "work")
	for dir, want := range map[string]string{
		work:                 "/srv/go",
		work + "/proj":       "/srv/go/proj",
		work + "/proj/sub":   "/srv/go/proj/sub",
		"/srv/host/app":      "/srv/host/app", // a host directory is itself
		"/srv/host/app/deep": "/srv/host/app/deep",
	} {
		if got := h.ClientDir(ctx, dir); got != want {
			t.Errorf("ClientDir(%q) = %q, want %q", dir, got, want)
		}
	}
}

func TestADirectoryInsideAWorkspaceThatCannotBeTranslatedIsToldAsNothing(t *testing.T) {
	h, _, state := checkRig(t)
	h.SetWorkspaceStateDirs(state)
	ctx := context.Background()
	for _, dir := range []string{
		filepath.Join(state, wsA, "claude"),
		filepath.Join(state, wsA, "claude", "projects"),
		filepath.Join(state, wsA),
		filepath.Join(state, wsA, "workx"),
		filepath.Join(state, wsA, "work") + "/../claude",
		filepath.Join(state, wsA, "work") + "/proj/",
		filepath.Join(state, wsA, "work") + "//proj",
		filepath.Join(state, wsB, "work", "proj"),                             // a record without a root
		filepath.Join(state, "ws_cccccccccccccccccccccccccc", "work", "proj"), // not registered, but under the state directory
		"relative/work",
		"",
	} {
		if got := h.ClientDir(ctx, dir); got != "" {
			t.Errorf("ClientDir(%q) = %q, want nothing", dir, got)
		}
	}
	// the registry cannot be read: nothing is told, whatever the directory
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) { return nil, errors.New("registry gone") })
	if got := h.ClientDir(ctx, filepath.Join(state, wsA, "work", "p")); got != "" {
		t.Errorf("an unreadable registry told %q", got)
	}
	// a harness with no workspaces behaves as before: every directory is itself
	var none Harness
	if got := none.ClientDir(ctx, "/srv/host/app"); got != "/srv/host/app" {
		t.Errorf("without workspaces: %q", got)
	}
}

// Task #1882: a bound workspace's Root is the Bridge's clone of the project (`<projects.clone_root>/<name>`), operator configuration that ADR-022 A1 says a client is never told. Its
// sessions are told as the path below the project, relative, and nothing else; a configured templated root keeps `<root>[/<rel>]`.
func TestABoundWorkspacesSessionDirectoryIsRelativeAndNeverTheCloneRoot(t *testing.T) {
	const clone = "/srv/cirak-clones/api"
	h, _, state := checkRig(t)
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) {
		return []WorkspaceDir{
			{ID: wsA, Work: filepath.Join(state, wsA, "work"), Claude: filepath.Join(state, wsA, "claude"), Root: clone, Project: "api"},
			{ID: wsB, Work: filepath.Join(state, wsB, "work"), Claude: filepath.Join(state, wsB, "claude"), Root: "/srv/go"},
		}, nil
	})
	ctx := context.Background()
	for dir, want := range map[string]string{
		filepath.Join(state, wsA, "work"):               "",    // the project's own root: nothing below it
		filepath.Join(state, wsA, "work") + "/pkg":      "pkg", // a path below it, relative
		filepath.Join(state, wsA, "work") + "/pkg/sub":  "pkg/sub",
		filepath.Join(state, wsB, "work") + "/proj/sub": "/srv/go/proj/sub", // a configured root: unchanged (task #1842)
	} {
		got := h.ClientDir(ctx, dir)
		if got != want || (want != "" && strings.Contains(got, clone)) || strings.Contains(got, state) {
			t.Errorf("ClientDir(%q) = %q, want %q", dir, got, want)
		}
	}
	// the Policy is still asked as the record's root plus the path: the translation is for what a client reads, not for what is allowed
	var asked rootCall
	h.SetWorkspaceRootCheck(func(_ context.Context, session, root, rel string) (bool, error) {
		asked = rootCall{session: session, root: root, rel: rel}
		return true, nil
	})
	if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, filepath.Join(state, wsA, "work")+"/pkg"); err != nil || !ok || asked.root != clone || asked.rel != "pkg" {
		t.Errorf("CheckRoot of a bound workspace: %v %v %+v", ok, err, asked)
	}
}
