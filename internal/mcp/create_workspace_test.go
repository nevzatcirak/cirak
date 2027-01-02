package mcp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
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

// ---- WIRE-1e-2 (task #1621 item 3): the open P3s of #1614 and #1615 that matter once the route is wired ----

// #1614 P3-1a / #1615 P3-3: the root of a templated create must still be the configured directory (the identity of startup); another directory at its path is refused
// before any workspace is made.
func TestATemplatedRootThatIsNoLongerItsDirectoryIsRefusedBeforeAWorkspaceIsMade(t *testing.T) {
	e, f, w := newWSCreateEnv(t, nil)
	if err := os.Rename(e.rootA, e.rootA+".moved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(e.rootA, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-p3-0001"}); codeOf(err) != "FORBIDDEN" {
		t.Errorf("another directory at the root's path: %v", err)
	}
	if w.n() != 0 || f.n() != 0 {
		t.Errorf("a workspace was made or a child started: %d %d", w.n(), f.n())
	}
}

// #1614 P3-1b: a workspace that is not ready by the caller's deadline is a RETRYABLE timeout, and the key is free again.
func TestAWorkspaceThatIsNotReadyInTimeIsARetryableTimeout(t *testing.T) {
	for _, cause := range []error{context.DeadlineExceeded, context.Canceled, fmt.Errorf("wrapped: %w", context.DeadlineExceeded)} {
		e, f, w := newWSCreateEnv(t, nil)
		w.err = cause
		_, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-p3-0002"})
		var ee *execution.Error
		if !errors.As(err, &ee) || ee.Code != "UPSTREAM_TIMEOUT" || !ee.Retryable {
			t.Errorf("%v: %#v", cause, err)
		}
		w.err = nil
		if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-p3-0002"}); err != nil || f.n() != 1 {
			t.Errorf("%v: the key is not free after the timeout: %v (%d bootstraps)", cause, err, f.n())
		}
	}
}

// #1615 P3-4: a plain error of the workspace source (not a closed reason) is told as a fixed upstream failure: none of its text reaches the client.
func TestAPlainWorkspaceErrorCarriesNoTextOfTheSource(t *testing.T) {
	const canary = "CANARY-daemon-text-7f3a"
	e, f, w := newWSCreateEnv(t, nil)
	for _, cause := range []error{errors.New(canary), &WorkspaceError{Reason: "", Err: errors.New(canary)}, fmt.Errorf("x: %w", errors.New(canary))} {
		w.err = cause
		_, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-p3-0003"})
		if codeOf(err) != "UPSTREAM_FAILURE" || strings.Contains(fmt.Sprint(err), canary) {
			t.Errorf("%v: %v", cause, err)
		}
	}
	if f.n() != 0 {
		t.Errorf("%d bootstraps", f.n())
	}
}

// slowWorkspaces holds every WorkDir until released.
type slowWorkspaces struct {
	*fakeWorkspaces
	entered chan struct{}
	release chan struct{}
}

func (s *slowWorkspaces) WorkDir(ctx context.Context, root, subdir string) (string, string, error) {
	s.entered <- struct{}{}
	select {
	case <-s.release:
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
	return s.fakeWorkspaces.WorkDir(ctx, root, subdir)
}

// #1614 P3-5: a workspace that is slow to make does not hold the one create slot: a create on a host root goes on meanwhile, and the slow create still ends.
func TestASlowWorkspaceDoesNotHoldTheCreateSlotOfTheHostRoots(t *testing.T) {
	e, f, w := newWSCreateEnv(t, nil)
	slow := &slowWorkspaces{fakeWorkspaces: w, entered: make(chan struct{}, 1), release: make(chan struct{})}
	e.cc.SetWorkspaces(slow)
	done := make(chan error, 1)
	go func() {
		_, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-p3-0004"})
		done <- err
	}()
	select {
	case <-slow.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the templated create never reached the workspace source")
	}
	host := make(chan error, 1)
	go func() {
		_, err := e.create(args{Harness: "claudecode", Root: e.rootB, IdempotencyKey: "key-ws-p3-0005"})
		host <- err
	}()
	select {
	case err := <-host:
		if err != nil {
			t.Errorf("the host create: %v", err)
		}
	case <-time.After(5 * time.Second):
		close(slow.release)
		t.Fatal("a host create waited for a workspace that is slow to make")
	}
	close(slow.release)
	if err := <-done; err != nil {
		t.Errorf("the templated create: %v", err)
	}
	if f.n() != 2 {
		t.Errorf("%d bootstraps, want 2", f.n())
	}
}

// The caps still hold under concurrency with the workspace made before the slot: they are checked again under the slot, so two creates of a root at max_sessions 1 make one
// session even when both made (or found) the workspace first.
func TestTheCapsAreCheckedAgainUnderTheSlotAfterTheWorkspaceIsMade(t *testing.T) {
	e, f, w := newWSCreateEnv(t, func(c *lifecycle.Config) { c.Roots[0].MaxSessions = 1 })
	slow := &slowWorkspaces{fakeWorkspaces: w, entered: make(chan struct{}, 2), release: make(chan struct{})}
	e.cc.SetWorkspaces(slow)
	ll := &lockedList{fakeCreator: f}
	e.s.Claude = ll // the first bootstrap makes a session the next caps check sees
	errs := make(chan error, 2)
	for i := 0; i < 2; i++ {
		k := fmt.Sprintf("key-ws-p3-001%d", i)
		go func() {
			_, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: k})
			errs <- err
		}()
	}
	for i := 0; i < 2; i++ {
		select {
		case <-slow.entered:
		case <-time.After(5 * time.Second):
			t.Fatal("both creates must reach the workspace source before either takes the slot")
		}
	}
	close(slow.release)
	var ok, capped int
	for i := 0; i < 2; i++ {
		switch err := <-errs; {
		case err == nil:
			ok++
		case strings.Contains(err.Error(), "max_sessions"):
			capped++
		default:
			t.Errorf("unexpected: %v", err)
		}
	}
	if ok != 1 || capped != 1 || f.n() != 1 {
		t.Errorf("ok %d, capped %d, bootstraps %d", ok, capped, f.n())
	}
}

// lockedList is a creator whose listing grows with every bootstrap it ran, safe for the concurrent listings of the caps.
type lockedList struct {
	*fakeCreator
	mu   sync.Mutex
	made []claudecode.Session
}

func (l *lockedList) ListByRoot(context.Context) ([]claudecode.Session, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]claudecode.Session(nil), l.made...), nil
}

func (l *lockedList) CreateSession(ctx context.Context, p claudecode.CreateParams) (claudecode.CreateResult, error) {
	res, err := l.fakeCreator.CreateSession(ctx, p)
	l.mu.Lock()
	l.made = append(l.made, claudecode.Session{ID: "claudecode:" + createdUUID, Root: p.Dir})
	l.mu.Unlock()
	return res, err
}

// OC-C1 (ADR-038 A19 parts 3 and 4): with workspace.opencode_in_workspaces on, an OpenCode create on a templated root is refused in other words (one OpenCode agent has a container of its own: opening it by
// itself is part 4); with it off, the old closed reason stays. A Claude Code create is not touched by the switch, and nothing is started either way.
func TestTheOpenCodeSwitchChangesTheWordsOfTheRefusalAndNothingElse(t *testing.T) {
	e, f, w := newWSCreateEnv(t, nil)
	e.cc.SetOpenCodeInWorkspaces(true)
	_, err := e.create(args{Harness: "opencode", Root: e.rootA, IdempotencyKey: "key-ws-000015"})
	if err == nil || !strings.Contains(err.Error(), "workspace_opencode_one_agent") || strings.Contains(err.Error(), "workspace_opencode_not_wired") || codeOf(err) != "FORBIDDEN" {
		t.Fatalf("switch on: %v", err)
	}
	if !strings.Contains(err.Error(), "container of its own") {
		t.Errorf("not in plain words: %v", err)
	}
	if f.n() != 0 || w.n() != 0 {
		t.Errorf("a refused create started something: %d %d", f.n(), w.n())
	}
	if _, err := e.create(args{Harness: "claudecode", Root: e.rootA, IdempotencyKey: "key-ws-000016"}); err != nil {
		t.Errorf("a Claude Code create with the switch on: %v", err)
	}
	e.cc.SetOpenCodeInWorkspaces(false)
	_, err = e.create(args{Harness: "opencode", Root: e.rootA, IdempotencyKey: "key-ws-000017"})
	if err == nil || !strings.Contains(err.Error(), "workspace_opencode_not_wired") {
		t.Errorf("switch off: %v", err)
	}
	var nilCfg *CreateConfig
	nilCfg.SetOpenCodeInWorkspaces(true) // a nil config is a no-op (a read-only ingress)
}
