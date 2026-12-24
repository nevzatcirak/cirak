package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Task #1556 (P3-ROLLUP-3): the container wiring findings of reviews #1542 and #1553 that close before W7 runs live.

// #1542 P3-1: a state directory that resolves to / (here through a link) is refused at startup, on the resolved path: the lexical check alone let it through.
func TestStartupRefusesAStateDirectoryThatResolvesToTheRoot(t *testing.T) {
	link := filepath.Join(t.TempDir(), "state")
	if err := os.Symlink("/", link); err != nil {
		t.Fatal(err)
	}
	env, _, sock := wireEnv(t, map[string]string{"CIRAK_WORKSPACE_STATE_DIR": link, "CIRAK_OVERLAY_DIR": ""})
	_, err := workspaceStartupWith(env, os.Geteuid(), workspaceDeps{fs: goodSocketFS(sock, 1005), procNet: netFor("", "")})
	if err == nil || !strings.Contains(err.Error(), "must not be /") {
		t.Errorf("a state_dir that is a link to /: %v", err)
	}
}

// #1542 P3-1: a router whose state directory (or an alias of it) is / fails closed: every directory, the host's and a workspace's alike, is refused, none reaches the host.
func TestARouterOverTheRootStartsNothing(t *testing.T) {
	ws := func(workspace.ID) (runner.Spawner, error) { return markSpawner{"ws"}, nil }
	id := string(workspaceIDFor("b1", "/srv/go"))
	for name, r := range map[string]*workspaceRouter{
		"state /":        newWorkspaceRouter("/", markSpawner{"host"}, ws),
		"state // ":      newWorkspaceRouter("//", markSpawner{"host"}, ws),
		"an alias of /":  newWorkspaceRouter("/var/lib/cirak/ws-state", markSpawner{"host"}, ws, "/"),
		"an empty state": newWorkspaceRouter("", markSpawner{"host"}, ws),
	} {
		for _, dir := range []string{"/srv/repo", "/" + id + "/work", "/" + id + "/claude", "/", "/var/lib/cirak/ws-state/" + id + "/work"} {
			if c, err := r.Start(runner.Spec{Path: "/x", Dir: dir}); err == nil || err.Error() != errRouterRefused.Error() {
				t.Errorf("%s, Dir %q: %v %v", name, dir, c, err)
			}
		}
	}
}

// #1542 P3-2 / #1553 P3-3: a start that crashed between the link and the removal of the temporary name left the identity with a second name; the next start removes only
// that stale temporary name and keeps the identity (a new one would change every workspace ID and orphan the labelled containers).
func TestAStaleTemporaryNameOfTheIdentityIsRemovedAndTheIdentityKept(t *testing.T) {
	dir := realDir(t)
	id, err := ensureBridgeID(dir)
	if err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(dir, ".bridge-id.0123456789ab.tmp")
	if err := os.Link(filepath.Join(dir, bridgeIDFile), stale); err != nil {
		t.Fatal(err)
	}
	// a temporary file of a crash before the link is another file: it is not the identity's name and stays
	other := filepath.Join(dir, ".bridge-id.ba9876543210.tmp")
	if err := os.WriteFile(other, []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := ensureBridgeID(dir)
	if err != nil || got != id {
		t.Fatalf("after a crash between link and remove: %q %v, want the same identity %q", got, err, id)
	}
	if _, err := os.Lstat(stale); !os.IsNotExist(err) {
		t.Errorf("the stale temporary name is still there: %v", err)
	}
	if _, err := os.Lstat(other); err != nil {
		t.Errorf("a file that is not the identity was removed: %v", err)
	}
}

// A second name that is not a temporary name of the identity is an operator's link: refused as before, and nothing is removed.
func TestAnotherSecondNameOfTheIdentityIsStillRefusedAndKept(t *testing.T) {
	dir := realDir(t)
	if _, err := ensureBridgeID(dir); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"other", ".bridge-id.tmp", ".bridge-id.0123456789AB.tmp", ".bridge-id.0123456789ab.tmp.x"} {
		p := filepath.Join(dir, name)
		if err := os.Link(filepath.Join(dir, bridgeIDFile), p); err != nil {
			t.Fatal(err)
		}
		if _, err := ensureBridgeID(dir); err == nil || !strings.Contains(err.Error(), ".bridge-id.") {
			t.Errorf("%s: %v (the refusal names the stale temporary file to look for)", name, err)
		}
		if _, err := os.Lstat(p); err != nil {
			t.Errorf("%s was removed: %v", name, err)
		}
		_ = os.Remove(p)
	}
}

// #1553 P3-2: the ensurer refuses a root key that is not absolute and clean, whatever the map it was given holds (pinned: the check is defence in depth).
func TestTheEnsurerRefusesARootThatIsNotAbsoluteAndClean(t *testing.T) {
	for _, root := range []string{"srv/go", "/srv/go/", "/srv//go", "/srv/./go", ""} {
		f := newFakeWS()
		e := newWorkspaceEnsurer(f, "b1", ensureState, map[string]string{root: "go-worker"})
		if _, _, err := e.WorkDir(context.Background(), root, ""); err == nil {
			t.Errorf("root %q: accepted", root)
		}
		if f.creates != 0 {
			t.Errorf("root %q: %d creates", root, f.creates)
		}
	}
}

// The recovery text says what the code does: a stale temporary name needs nothing, a new identity changes every workspace ID; DQ-1 names its decisions and is no open question of its own (#1553 P3-4).
func TestTheRecoveryTextMatchesTheIdentityCode(t *testing.T) {
	for _, f := range []string{w7Runbook, "../../docs/CONTRACTS.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := strings.Join(strings.Fields(string(b)), " ")
		for _, want := range []string{"`.bridge-id.<12 hex>.tmp`", "changes the ID of every", "a router over `/` starts nothing"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s lacks %q", f, want)
			}
		}
	}
	b, _ := os.ReadFile(w7Runbook)
	s := strings.Join(strings.Fields(string(b)), " ")
	// WIRE-1e-2 (task #1621): the open part of #1528 is closed by D101 and the create path; DQ-1 now names both decisions
	if strings.Contains(s, "DQ-1, no way to create a workspace") || !strings.Contains(s, "DQ-1 (decided by D95 item 1 and D101)") {
		t.Error("the runbook's DQ-1 still reads as an open question of its own")
	}
}
