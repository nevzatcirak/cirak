package claudewire

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// WIRE-1e-2 (task #1621, D101 item 1 = DQ-12 of #1587): the runner's identity check of a root-admitted start. A directory under a REGISTERED workspace's work directory is
// translated to the record's root and the relative path, and the Policy's workspace check decides on that; the workspace's other files, an unregistered workspace and any
// entry that is not the fixed shape are refused; a host directory goes to the Policy's own check unchanged.

type rootCall struct{ session, dir, root, rel string }

func checkRig(t *testing.T) (*Harness, *[]rootCall, string) {
	t.Helper()
	h := &Harness{}
	state := "/var/lib/cirak/ws"
	var calls []rootCall
	h.SetRootCheck(func(_ context.Context, session, dir string) (bool, error) {
		calls = append(calls, rootCall{session: session, dir: dir})
		return true, nil
	})
	h.SetWorkspaceRootCheck(func(_ context.Context, session, root, rel string) (bool, error) {
		calls = append(calls, rootCall{session: session, root: root, rel: rel})
		return true, nil
	})
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) {
		return []WorkspaceDir{
			{ID: wsA, Work: filepath.Join(state, wsA, "work"), Claude: filepath.Join(state, wsA, "claude"), Root: "/srv/go"},
			{ID: wsB, Work: filepath.Join(state, wsB, "work"), Claude: filepath.Join(state, wsB, "claude")}, // a record without a root: never allowed
		}, nil
	})
	return h, &calls, state
}

func TestAWorkspaceDirectoryIsCheckedAsItsRootPlusTheRelativePath(t *testing.T) {
	h, calls, state := checkRig(t)
	ctx := context.Background()
	work := filepath.Join(state, wsA, "work")
	for dir, rel := range map[string]string{work: "", work + "/proj": "proj", work + "/proj/sub": "proj/sub"} {
		*calls = nil
		ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, dir)
		if err != nil || !ok || len(*calls) != 1 || (*calls)[0] != (rootCall{session: "claudecode:" + wsU1, root: "/srv/go", rel: rel}) {
			t.Errorf("%s: %v %v %+v", dir, ok, err, *calls)
		}
	}
	// a host directory goes to the Policy's own check, unchanged
	*calls = nil
	if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, "/srv/host/app"); err != nil || !ok || len(*calls) != 1 || (*calls)[0].dir != "/srv/host/app" {
		t.Errorf("a host directory: %v %v %+v", ok, err, *calls)
	}
}

func TestEverythingElseUnderAWorkspaceIsRefusedWithoutAskingThePolicy(t *testing.T) {
	h, calls, state := checkRig(t)
	ctx := context.Background()
	for _, dir := range []string{
		filepath.Join(state, wsA, "claude"),             // the workspace's claude directory
		filepath.Join(state, wsA, "claude", "projects"), // below it
		filepath.Join(state, wsA),                       // the workspace's own directory
		filepath.Join(state, wsA, "workx"),              // a sibling whose name starts like work
		filepath.Join(state, wsA, "work") + "/../claude",
		filepath.Join(state, wsA, "work") + "/proj/",
		filepath.Join(state, wsA, "work") + "//proj",
		filepath.Join(state, wsB, "work", "proj"), // a registered workspace whose record has no root
		"relative/work",
		"",
	} {
		*calls = nil
		if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, dir); ok || err != nil || len(*calls) != 0 {
			t.Errorf("%q: %v %v %+v", dir, ok, err, *calls)
		}
	}
	// an unregistered workspace's directory is no workspace's: it goes to the Policy's own check as a host path (which allows no state directory)
	*calls = nil
	other := filepath.Join(state, "ws_cccccccccccccccccccccccccc", "work", "proj")
	if _, _ = h.CheckRoot(ctx, "claudecode:"+wsU1, other); len(*calls) != 1 || (*calls)[0].dir != other {
		t.Errorf("an unregistered workspace: %+v", *calls)
	}
}

func TestAWorkspaceCheckFailsClosed(t *testing.T) {
	ctx := context.Background()
	// no workspace check installed: a workspace directory is refused (default deny), a host directory still asks the Policy
	h, calls, state := checkRig(t)
	h.SetWorkspaceRootCheck(nil)
	if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, filepath.Join(state, wsA, "work", "p")); ok || err != nil || len(*calls) != 0 {
		t.Errorf("without a workspace check: %v %v %+v", ok, err, *calls)
	}
	// the registry cannot be read: a closed failure, never a host decision
	h, calls, _ = checkRig(t)
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) { return nil, errors.New("registry gone") })
	if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, "/srv/host/app"); ok || err == nil || len(*calls) != 0 {
		t.Errorf("an unreadable registry: %v %v %+v", ok, err, *calls)
	}
	// an entry that is not the fixed shape
	h, calls, _ = checkRig(t)
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) {
		return []WorkspaceDir{{ID: wsA, Work: "/x/work", Claude: "/y/claude", Root: "/srv/go"}}, nil
	})
	if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, "/x/work"); ok || err == nil || len(*calls) != 0 {
		t.Errorf("a malformed entry: %v %v %+v", ok, err, *calls)
	}
	// a root that is not absolute and clean is no root
	h, calls, state = checkRig(t)
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) {
		return []WorkspaceDir{{ID: wsA, Work: filepath.Join(state, wsA, "work"), Claude: filepath.Join(state, wsA, "claude"), Root: "srv/go/"}}, nil
	})
	if ok, _ := h.CheckRoot(ctx, "claudecode:"+wsU1, filepath.Join(state, wsA, "work")); ok || len(*calls) != 0 {
		t.Errorf("an unclean root: %v %+v", ok, *calls)
	}
	// the Policy's own refusal stands
	h, _, state = checkRig(t)
	h.SetWorkspaceRootCheck(func(context.Context, string, string, string) (bool, error) { return false, nil })
	if ok, _ := h.CheckRoot(ctx, "claudecode:"+wsU1, filepath.Join(state, wsA, "work")); ok {
		t.Error("the Policy's refusal was overridden")
	}
	// no source at all: the host's check alone, exactly as before
	h = &Harness{}
	n := 0
	h.SetRootCheck(func(context.Context, string, string) (bool, error) { n++; return true, nil })
	if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, "/srv/host"); !ok || err != nil || n != 1 {
		t.Errorf("without workspaces: %v %v %d", ok, err, n)
	}
}

// Task #1657 (#1647 P3-1): with the state directories installed, a directory under one that is no registered workspace's work directory is refused without asking any Policy
// (it never reaches the host's check, whatever the allowed roots are); both spellings of the state directory (the configured one and the resolved one) count.
func TestADirectoryUnderTheStateDirectoryOfNoRegisteredWorkspaceIsRefused(t *testing.T) {
	h, calls, state := checkRig(t)
	h.SetWorkspaceStateDirs(state, "/data/ws-link")
	ctx := context.Background()
	for _, dir := range []string{
		filepath.Join(state, "ws_cccccccccccccccccccccccccc", "work", "proj"), // an unregistered workspace
		filepath.Join(state, "ws_cccccccccccccccccccccccccc"),
		filepath.Join(state, "stray"),
		state,
		"/data/ws-link/" + wsA + "/work/proj", // the configured spelling of a registered one: not the spelling the registry gives
	} {
		*calls = nil
		if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, dir); ok || err != nil || len(*calls) != 0 {
			t.Errorf("%q: %v %v %+v", dir, ok, err, *calls)
		}
	}
	// a registered one is still checked as its root, and a host directory beside the state directory still goes to the host's check
	*calls = nil
	if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, filepath.Join(state, wsA, "work", "proj")); !ok || err != nil || len(*calls) != 1 || (*calls)[0].root != "/srv/go" {
		t.Errorf("a registered workspace: %v %v %+v", ok, err, *calls)
	}
	*calls = nil
	if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, state+"x/app"); !ok || err != nil || len(*calls) != 1 || (*calls)[0].dir != state+"x/app" {
		t.Errorf("a sibling of the state directory: %v %v %+v", ok, err, *calls)
	}
}

// Task #1657 (#1647 P3-2): with the state directories installed, one malformed registry entry no longer fails the check of a host directory or of another workspace; that
// entry's own directory is under the state directory and so refused. An unreadable registry still fails the call.
func TestAMalformedEntryRefusesOnlyItsOwnDirectory(t *testing.T) {
	h, calls, state := checkRig(t)
	h.SetWorkspaceStateDirs(state)
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) {
		return []WorkspaceDir{
			{ID: "ws_bad", Work: filepath.Join(state, "ws_bad", "work"), Claude: filepath.Join(state, "ws_bad", "claude"), Root: "/srv/go"},
			{ID: wsA, Work: filepath.Join(state, wsA, "work"), Claude: filepath.Join(state, wsA, "claude"), Root: "/srv/go"},
		}, nil
	})
	ctx := context.Background()
	if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, "/srv/host/app"); !ok || err != nil {
		t.Errorf("a host directory beside a malformed entry: %v %v", ok, err)
	}
	*calls = nil
	if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, filepath.Join(state, wsA, "work", "p")); !ok || err != nil || len(*calls) != 1 || (*calls)[0].root != "/srv/go" {
		t.Errorf("a sound workspace beside a malformed entry: %v %v %+v", ok, err, *calls)
	}
	*calls = nil
	if ok, err := h.CheckRoot(ctx, "claudecode:"+wsU1, filepath.Join(state, "ws_bad", "work", "p")); ok || err != nil || len(*calls) != 0 {
		t.Errorf("the malformed entry's own directory: %v %v %+v", ok, err, *calls)
	}
	h.SetWorkspaces(func(context.Context) ([]WorkspaceDir, error) { return nil, errors.New("unreadable") })
	if _, err := h.CheckRoot(ctx, "claudecode:"+wsU1, "/srv/host/app"); err == nil {
		t.Error("an unreadable registry no longer fails the call")
	}
}
