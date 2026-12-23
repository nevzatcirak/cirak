package mcp

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
)

// WIRE-1e (task #1587, D95 item 1): create_session for Claude Code on a templated root makes the root's one workspace lazily and runs the bootstrap in the session directory inside
// it (`<state_dir>/<id>/work[/<subdir>]`), never in the root's own host directory. Input shapes are unchanged. The tool is tested against a fake workspace source here; the Docker
// provider, the registry and the runner are tested in their own packages (and what is still open for a real container run is in the report of #1587).

const wsStateDir = "/var/lib/cirak/ws"

type fakeWorkspaces struct {
	mu    sync.Mutex
	calls []string // "root|subdir"
	err   error
	id    string
	roots map[string]string // the roots of the workspaces it knows (RootOf)
}

func (f *fakeWorkspaces) WorkDir(_ context.Context, root, subdir string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, root+"|"+subdir)
	if f.err != nil {
		return "", "", f.err
	}
	dir := wsStateDir + "/" + f.id + "/work"
	if subdir != "" {
		dir += "/" + subdir
	}
	return dir, f.id, nil
}

func (f *fakeWorkspaces) RootOf(dir string) (string, bool) {
	for d, r := range f.roots {
		if dir == d || strings.HasPrefix(dir, d+"/") {
			return r, true
		}
	}
	return "", false
}

func (f *fakeWorkspaces) n() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

const wsID = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"

func newWSCreateEnv(t *testing.T, mod func(*lifecycle.Config)) (*createEnv, *fakeCreator, *fakeWorkspaces) {
	t.Helper()
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) {
		c.Roots[0].Template = "go-worker"
		c.Roots[0].MaxDepth = 2
		if mod != nil {
			mod(c)
		}
	})
	w := &fakeWorkspaces{id: wsID, roots: map[string]string{wsStateDir + "/" + wsID + "/work": e.rootA}}
	e.cc.SetWorkspaces(w)
	return e, f, w
}

func TestACreateOnATemplatedRootRunsTheBootstrapInTheWorkspaceNeverInTheHostDirectory(t *testing.T) {
	e, f, w := newWSCreateEnv(t, nil)
	out, err := e.create(args{Harness: "claudecode", Root: e.rootA, Subdirectory: "proj/sub", IdempotencyKey: "key-ws-000001"})
	if err != nil {
		t.Fatal(err)
	}
	if f.n() != 1 || f.calls[0].Dir != wsStateDir+"/"+wsID+"/work/proj/sub" {
		t.Fatalf("the bootstrap ran in %+v", f.calls)
	}
	if strings.HasPrefix(f.calls[0].Dir, e.rootA) {
		t.Errorf("the host directory of the root was used: %s", f.calls[0].Dir)
	}
	if w.n() != 1 || w.calls[0] != e.rootA+"|proj/sub" {
		t.Errorf("the workspace source was asked %v", w.calls)
	}
	// the client is told the directory in its own terms, never the Bridge's state directory
	if out.Root != e.rootA || strings.Contains(out.Directory, wsStateDir) || out.Directory != e.rootA+"/proj/sub" || !out.Created || out.SessionID == "" {
		t.Errorf("output %+v", out)
	}
}

func TestTheSameKeyOnATemplatedRootMakesOneWorkspaceCallAndOneSession(t *testing.T) {
	e, f, w := newWSCreateEnv(t, nil)
	a := args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-000002"}
	first, err := e.create(a)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.create(a)
	if err != nil || !again.Replay || again.SessionID != first.SessionID {
		t.Fatalf("replay: %+v %v", again, err)
	}
	if f.n() != 1 || w.n() != 1 {
		t.Errorf("a replay started work: %d bootstraps, %d workspace calls", f.n(), w.n())
	}
	var wg sync.WaitGroup
	b := args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-000003"}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := e.create(b); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if f.n() != 2 || w.n() != 2 {
		t.Errorf("eight concurrent creates of one key: %d bootstraps and %d workspace calls in all, want 2 and 2", f.n(), w.n())
	}
}

func TestACapCountsTheSessionsOfAWorkspaceUnderTheirRootAndStopsBeforeAWorkspaceIsMade(t *testing.T) {
	e, f, w := newWSCreateEnv(t, func(c *lifecycle.Config) { c.Roots[0].MaxSessions = 1 })
	f.list = []claudecode.Session{{ID: "claudecode:" + createdUUID, Root: wsStateDir + "/" + wsID + "/work/other"}}
	_, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-000004"})
	if err == nil || !strings.Contains(err.Error(), "max_sessions") {
		t.Fatalf("a root already at its cap through a workspace session: %v", err)
	}
	if w.n() != 0 || f.n() != 0 {
		t.Errorf("a refused create made a workspace or started a child: %d %d", w.n(), f.n())
	}
}

func TestATemplatedRootRefusesWhatIsNotYetBuiltAndDoesNotStartAnything(t *testing.T) {
	e, f, w := newWSCreateEnv(t, nil)
	// OpenCode in a docker workspace: the closed reason of D95 item 3, even with the source set
	_, err := e.create(args{Harness: "opencode", Root: e.rootA, IdempotencyKey: "key-ws-000005"})
	if err == nil || !strings.Contains(err.Error(), "workspace_opencode_not_wired") {
		t.Errorf("opencode: %v", err)
	}
	// a subdirectory deeper than max_depth is refused before a workspace is made
	_, err = e.create(args{Harness: "claudecode", Root: e.rootA, Subdirectory: "a/b/c", IdempotencyKey: "key-ws-000006"})
	if codeOf(err) != "FORBIDDEN" {
		t.Errorf("a deep subdirectory: %v", err)
	}
	// a workspace source that refuses: closed, nothing started, the key is free again
	w.err = &WorkspaceError{Reason: "workspace_quota", Err: errors.New("daemon text that must not be told")}
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-000007"}); err == nil || !strings.Contains(err.Error(), "workspace_quota") || strings.Contains(err.Error(), "daemon text") {
		t.Errorf("a refused workspace: %v", err)
	}
	w.err = nil
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-000007"}); err != nil {
		t.Errorf("the key is not free after a definite refusal: %v", err)
	}
	if f.n() != 1 {
		t.Errorf("%d bootstraps, want exactly the last one", f.n())
	}
}

func TestWithoutAWorkspaceSourceATemplatedRootStaysRefusedAndAHostRootIsUntouched(t *testing.T) {
	e, f := newClaudeCreateEnv(t, func(c *lifecycle.Config) { c.Roots[0].Template = "go-worker" })
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-000008"}); err == nil || !strings.Contains(err.Error(), "workspace_create_not_wired") {
		t.Errorf("no source: %v", err)
	}
	if f.n() != 0 {
		t.Error("a child started")
	}
	w := &fakeWorkspaces{id: wsID}
	e.cc.SetWorkspaces(w)
	out, err := e.create(args{Harness: "claudecode", Root: e.rootB, IdempotencyKey: "key-ws-000009"})
	if err != nil || out.Directory != e.rootB || w.n() != 0 || f.n() != 1 || f.calls[0].Dir != e.rootB {
		t.Errorf("a host root with a source set: %+v %v, workspace calls %d, bootstraps %+v", out, err, w.n(), f.calls)
	}
}

// A templated root that does not grant create is refused before any workspace is made (the root's own modes decide, as for a host root).
func TestATemplatedRootThatDoesNotAllowCreateIsRefusedBeforeAWorkspaceIsMade(t *testing.T) {
	e, f, w := newWSCreateEnv(t, func(c *lifecycle.Config) { c.Roots[0].Modes = []string{lifecycle.ModeArchive} })
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-000010"}); codeOf(err) != "FORBIDDEN" {
		t.Errorf("a root without the create mode: %v", err)
	}
	if w.n() != 0 || f.n() != 0 {
		t.Errorf("a workspace was made or a child started: %d %d", w.n(), f.n())
	}
}
