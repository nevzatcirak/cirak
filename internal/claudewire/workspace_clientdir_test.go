package claudewire

import (
	"context"
	"errors"
	"path/filepath"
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
