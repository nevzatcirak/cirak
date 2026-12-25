package mcp

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-022 A1 WP1 (task #1810): create_session admits, next to the configured roots, the root of a workspace bound to a cloned project. The decision is the binding layer's, at every call.

type fakeBindings struct {
	mu     sync.Mutex
	asked  []string
	root   lifecycle.Root
	found  bool
	reason string
}

func (f *fakeBindings) Bound(_ context.Context, root string) (lifecycle.Root, bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, root)
	if !f.found || root != f.root.Path {
		return lifecycle.Root{}, false, ""
	}
	return f.root, true, f.reason
}

func (f *fakeBindings) ProjectRoot(name string) (string, bool) {
	if projects.ValidName(name) != nil {
		return "", false
	}
	return "/srv/clones/" + name, true
}

const boundRoot = "/srv/clones/api"

func boundEnv(t *testing.T, reason string) (*createEnv, *fakeCreator, *fakeWorkspaces, *fakeBindings) {
	t.Helper()
	e, f := newClaudeCreateEnv(t, nil)
	w := &fakeWorkspaces{id: wsID, roots: map[string]string{wsStateDir + "/" + wsID + "/work": boundRoot}}
	e.cc.SetWorkspaces(w)
	b := &fakeBindings{found: true, reason: reason, root: lifecycle.Root{Path: boundRoot, Modes: []string{lifecycle.ModeCreate}, MaxSessions: lifecycle.DefaultMaxSessions, MaxDepth: 2, Template: "untrusted", Bound: true}}
	e.cc.SetBindings(b)
	return e, f, w, b
}

func TestACreateOnABoundRootRunsInTheWorkspaceOfTheProject(t *testing.T) {
	e, f, w, _ := boundEnv(t, "")
	out, err := e.create(args{Harness: "claudecode", Root: boundRoot, Subdirectory: "pkg", IdempotencyKey: "key-bound-0001"})
	if err != nil {
		t.Fatal(err)
	}
	if f.n() != 1 || f.calls[0].Dir != wsStateDir+"/"+wsID+"/work/pkg" || w.n() != 1 || w.calls[0] != boundRoot+"|pkg" {
		t.Fatalf("bootstrap %+v, workspace %v", f.calls, w.calls)
	}
	if out.Root != boundRoot || out.Directory != boundRoot+"/pkg" || !out.Created {
		t.Errorf("%+v", out)
	}
}

func TestABoundRootThatIsNotAdmittedNowStartsNothingAndTellsTheReason(t *testing.T) {
	e, f, w, _ := boundEnv(t, "root_replaced")
	_, err := e.create(args{Harness: "claudecode", Root: boundRoot, IdempotencyKey: "key-bound-0002"})
	if codeOf(err) != "FORBIDDEN" || !strings.Contains(err.Error(), "root_replaced") {
		t.Fatalf("%v", err)
	}
	if f.n() != 0 || w.n() != 0 {
		t.Errorf("an inert binding started %d bootstraps and %d workspace calls", f.n(), w.n())
	}
}

func TestAPathNobodyBoundIsStillNotAConfiguredRootAndWithoutBindingsEveryPathIs(t *testing.T) {
	e, f, w, b := boundEnv(t, "")
	for _, root := range []string{"/srv/clones/other", "/srv/clones/api/sub", "/etc", boundRoot + "/"} {
		_, err := e.create(args{Harness: "claudecode", Root: root, IdempotencyKey: "key-bound-0003"})
		if codeOf(err) != "FORBIDDEN" || !strings.Contains(err.Error(), "not a configured lifecycle root") {
			t.Errorf("%q: %v", root, err)
		}
	}
	if f.n() != 0 || w.n() != 0 {
		t.Error("something started")
	}
	_ = b
	e.cc.SetBindings(nil)
	_, err := e.create(args{Harness: "claudecode", Root: boundRoot, IdempotencyKey: "key-bound-0004"})
	if codeOf(err) != "FORBIDDEN" || !strings.Contains(err.Error(), "not a configured lifecycle root") {
		t.Errorf("without bindings: %v", err)
	}
}

func TestABindingLayerThatAnswersAnotherPathOrAnUntemplatedRootIsNotTrusted(t *testing.T) {
	e, f, _, b := boundEnv(t, "")
	b.root.Template = ""
	if _, err := e.create(args{Harness: "claudecode", Root: boundRoot, IdempotencyKey: "key-bound-0005"}); err == nil || f.n() != 0 {
		t.Errorf("a bound root with no template was used: %v", err)
	}
	b.root.Template, b.root.Bound = "untrusted", false
	if _, err := e.create(args{Harness: "claudecode", Root: boundRoot, IdempotencyKey: "key-bound-0006"}); err == nil || f.n() != 0 || !strings.Contains(err.Error(), "not a configured lifecycle root") {
		t.Errorf("a root that is not marked bound was not refused as an unconfigured root: %v", err)
	}
}

func TestABoundRootNeverReachesTheAuthorizerAndOpenCodeStaysRefused(t *testing.T) {
	e, f, _, _ := boundEnv(t, "")
	// the root does not exist on this host: only a root that skipped CheckRoot can get through
	if _, err := e.create(args{Root: boundRoot, IdempotencyKey: "key-bound-0007"}); err == nil || !strings.Contains(err.Error(), "workspace_opencode_not_wired") {
		t.Errorf("opencode on a bound root: %v", err)
	}
	if f.n() != 0 {
		t.Error("a bootstrap ran")
	}
}

func TestACapCountsTheSessionsOfABoundWorkspaceAndStopsBeforeAWorkspaceIsMade(t *testing.T) {
	e, f, w, b := boundEnv(t, "")
	b.root.MaxSessions = 1
	f.list = []claudecode.Session{{ID: "claudecode:" + createdUUID, Root: wsStateDir + "/" + wsID + "/work/other"}}
	_, err := e.create(args{Harness: "claudecode", Root: boundRoot, IdempotencyKey: "key-bound-0008"})
	if err == nil || !strings.Contains(err.Error(), "max_sessions") || w.n() != 0 {
		t.Fatalf("%v, %d workspace calls", err, w.n())
	}
}

func TestTheTotalCapCountsTheSessionsOfABoundWorkspace(t *testing.T) {
	e, f, w, _ := boundEnv(t, "")
	e.cc.cfg.MaxTotalSessions = 1
	f.list = []claudecode.Session{{ID: "claudecode:" + createdUUID, Root: wsStateDir + "/" + wsID + "/work/other"}}
	_, err := e.create(args{Harness: "claudecode", Root: boundRoot, IdempotencyKey: "key-bound-0009"})
	if err == nil || !strings.Contains(err.Error(), "max_total_sessions") || w.n() != 0 {
		t.Fatalf("%v, %d workspace calls", err, w.n())
	}
}
