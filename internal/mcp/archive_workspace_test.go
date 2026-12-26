package mcp

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

// ADR-022 A1 WP4: archive_session and unarchive_session for a Claude session that runs in a workspace, for a configured templated root and for a root bound to a cloned project. The
// directory of such a session lies under no configured root; the root of its workspace is admitted instead, and Authorize is never called on the workspace path.

const wsSessDir = wsStateDir + "/" + wsID + "/work/proj"

// wsArchEnv is the Claude archive environment with the session in a workspace of the root e.root (a configured templated root with the archive mode) or, with bound, of boundRoot.
func wsArchEnv(t *testing.T, bound bool, mod func(*lifecycle.Config)) (*archEnv, *archClaude, *fakeWorkspaces, *fakeBindings) {
	t.Helper()
	e, ac := newClaudeArchEnv(t)
	root := e.root
	var b *fakeBindings
	if bound {
		root = boundRoot
		b = &fakeBindings{found: true, root: lifecycle.Root{Path: boundRoot, Modes: []string{lifecycle.ModeCreate, lifecycle.ModeArchive}, MaxSessions: lifecycle.DefaultMaxSessions, MaxDepth: 2, Template: "untrusted", Bound: true}}
		e.ac.SetBindings(b)
	} else {
		e.ac.cfg.Roots[0].Template = "go-worker"
	}
	if mod != nil {
		mod(e.ac.cfg)
	}
	w := &fakeWorkspaces{id: wsID, roots: map[string]string{wsStateDir + "/" + wsID + "/work": root}}
	e.ac.SetWorkspaces(w)
	ac.set(func(a *archClaude) { a.sess[0].Root = wsSessDir })
	return e, ac, w, b
}

func TestAWorkspacesSessionIsArchivedAndUnarchivedThroughItsRoot(t *testing.T) {
	for name, bound := range map[string]bool{"a configured templated root": false, "a root bound to a cloned project": true} {
		e, ac, _, b := wsArchEnv(t, bound, nil)
		out, err := e.call("archive_session", claudeGlobal)
		if err != nil || !out.Archived || !out.Changed {
			t.Fatalf("%s: archive %+v %v", name, out, err)
		}
		if ok, _ := e.store.Archived(context.Background(), claudeGlobal); !ok {
			t.Fatalf("%s: the overlay has no entry", name)
		}
		if len(ac.scans) != 2 || ac.scans[0][1] != wsSessDir {
			t.Fatalf("%s: scans %v", name, ac.scans)
		}
		if un, err := e.call("unarchive_session", claudeGlobal); err != nil || !un.Changed {
			t.Fatalf("%s: unarchive %+v %v", name, un, err)
		}
		if bound && len(b.asked) < 2 {
			t.Fatalf("%s: the binding layer was asked %d times; it must be asked at the admission and again before the write", name, len(b.asked))
		}
	}
}

func TestAWorkspacePathUnderNoRootIsStillRefused(t *testing.T) {
	e, ac, w, _ := wsArchEnv(t, false, nil)
	w.roots = map[string]string{} // the source knows no workspace of that directory
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
	e2, ac2, _, _ := wsArchEnv(t, false, nil)
	e2.ac.SetWorkspaces(nil) // no source at all: refused as before WP4
	e2.claudeRefusal(ac2, "archive_session", claudeGlobal, "FORBIDDEN", "")
}

func TestTheRootOfAWorkspaceMustAllowArchive(t *testing.T) {
	e, ac, _, _ := wsArchEnv(t, false, func(c *lifecycle.Config) { c.Roots[0].Modes = []string{lifecycle.ModeCreate} })
	err := e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
	if !strings.Contains(err.Error(), "does not allow archive") {
		t.Fatalf("%v", err)
	}
	e, ac, _, b := wsArchEnv(t, true, nil)
	b.root.Modes = []string{lifecycle.ModeCreate} // a binding that does not grant archive
	e.claudeRefusal(ac, "unarchive_session", claudeGlobal, "FORBIDDEN", "")
}

func TestARootThatIsNoLongerAdmittedRefusesItsWorkspacesSessions(t *testing.T) {
	// a project gone or paused: the binding layer answers with a closed word
	e, ac, _, b := wsArchEnv(t, true, nil)
	b.reason = "paused"
	err := e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
	if !strings.Contains(err.Error(), "paused") {
		t.Fatalf("%v", err)
	}
	// nothing is bound at that path
	e, ac, _, b = wsArchEnv(t, true, nil)
	b.found = false
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
	// an answer for another path than the one asked about is never trusted
	e, ac, _, b = wsArchEnv(t, true, nil)
	b.other = "/srv/clones/other"
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
	// a bound root with no bindings source installed
	e, ac, _, _ = wsArchEnv(t, true, nil)
	e.ac.SetBindings(nil)
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
	// a configured root without a template is not a workspace root, whatever the source says
	e, ac, _, _ = wsArchEnv(t, false, func(c *lifecycle.Config) { c.Roots[0].Template = "" })
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
}

// The admission is asked again right before the write: a project paused (or a binding replaced) between the two is refused and nothing is written.
func TestTheBindingIsAskedAgainRightBeforeTheWrite(t *testing.T) {
	e, ac, _, b := wsArchEnv(t, true, nil)
	archiveHook = func() { b.mu.Lock(); b.reason = "paused"; b.mu.Unlock() }
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
	// the workspace of the session changed to another root during the call
	e, ac, w, _ := wsArchEnv(t, false, nil)
	archiveHook = func() {
		w.mu.Lock()
		w.roots = map[string]string{wsStateDir + "/" + wsID + "/work": "/srv/else"}
		w.mu.Unlock()
	}
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "SESSION_BUSY", "")
}

// The holder scan, the Bridge's reservation and the cap still apply to a workspace's session.
func TestAWorkspacesSessionKeepsEveryOtherArchiveGuard(t *testing.T) {
	e, ac, _, _ := wsArchEnv(t, false, nil)
	ac.set(func(a *archClaude) { a.word, a.pids = "found", []int{1} })
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "SESSION_BUSY", "interactive_holder")
	ac.set(func(a *archClaude) { a.word, a.busy = "none", true })
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "SESSION_BUSY", "")
}

// This path runs no git and no program: the archive code of a workspace's session imports neither os/exec nor a git package (the closed git environment of WP2's record is for a host git
// that WP4 does not have).
func TestTheArchiveOfAWorkspacesSessionRunsNoHostGit(t *testing.T) {
	for _, f := range []string{"archive_workspace.go", "archive_claude.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{`"os/exec"`, "exec.Command", "internal/gitenv", "internal/gitx", `"git"`} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s uses %s", f, bad)
			}
		}
	}
}

// A configured templated root is still checked as a root (CheckRoot) at every call: a root that is no longer the configured directory refuses its workspaces' sessions.
func TestAConfiguredWorkspaceRootIsCheckedAsARootAtEveryCall(t *testing.T) {
	e, ac, _, _ := wsArchEnv(t, false, nil)
	if err := os.Rename(e.root, e.root+".moved"); err != nil { // the configured directory is gone: the root is not the one that was configured
		t.Fatal(err)
	}
	e.claudeRefusal(ac, "archive_session", claudeGlobal, "FORBIDDEN", "")
}
