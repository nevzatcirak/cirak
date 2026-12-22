package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// WIRE-1b (task #1528, D95 item 1): one workspace per templated root, made lazily by the first create_session. The ensurer is tested against a fake provider that
// has the contract of Provider.Create (idempotent by ID) and counts what it is asked.

type fakeWS struct {
	mu       sync.Mutex
	byID     map[workspace.ID]workspace.Workspace
	creates  int32
	starts   int32
	failNext error // the next Create creates the workspace and then answers this error (a lost response)
	quota    bool
}

func newFakeWS() *fakeWS { return &fakeWS{byID: map[workspace.ID]workspace.Workspace{}} }

func (f *fakeWS) Create(_ context.Context, s workspace.Spec) (workspace.Workspace, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	atomic.AddInt32(&f.creates, 1)
	if w, ok := f.byID[s.ID]; ok {
		return w, nil
	}
	if f.quota {
		return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota}
	}
	w := workspace.Workspace{ID: s.ID, Root: s.Root, Template: s.Template, Status: workspace.StatusStopped}
	f.byID[s.ID] = w
	if f.failNext != nil {
		e := f.failNext
		f.failNext = nil
		return workspace.Workspace{}, e
	}
	return w, nil
}
func (f *fakeWS) Start(_ context.Context, id workspace.ID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	atomic.AddInt32(&f.starts, 1)
	w := f.byID[id]
	w.Status = workspace.StatusRunning
	f.byID[id] = w
	return nil
}
func (f *fakeWS) List(context.Context) ([]workspace.Workspace, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []workspace.Workspace
	for _, w := range f.byID {
		out = append(out, w)
	}
	return out, nil
}

const ensureState = "/var/lib/cirak/ws-state"

func newEnsurer(f *fakeWS, bridge string) *workspaceEnsurer {
	return newWorkspaceEnsurer(f, bridge, ensureState, map[string]string{"/srv/go": "go-worker", "/srv/py": "py-worker"})
}

func TestTheWorkspaceIDOfARootIsFixedByTheBridgeAndTheRoot(t *testing.T) {
	a := workspaceIDFor("b1", "/srv/go")
	if !workspace.ValidID(string(a)) {
		t.Fatalf("not a valid ID: %q", a)
	}
	if workspaceIDFor("b1", "/srv/go") != a {
		t.Error("not deterministic")
	}
	if workspaceIDFor("b1", "/srv/py") == a || workspaceIDFor("b2", "/srv/go") == a {
		t.Error("another root or another bridge gives the same ID")
	}
}

func TestTheFirstCreateMakesTheWorkspaceAndLaterOnesFindIt(t *testing.T) {
	f := newFakeWS()
	e := newEnsurer(f, "b1")
	id := workspaceIDFor("b1", "/srv/go")
	dir, got, err := e.WorkDir(context.Background(), "/srv/go", "")
	if err != nil || got != id || dir != ensureState+"/"+string(id)+"/work" {
		t.Fatalf("first: %q %q %v", dir, got, err)
	}
	if f.creates != 1 || f.starts != 1 {
		t.Errorf("creates %d starts %d", f.creates, f.starts)
	}
	dir2, _, err := e.WorkDir(context.Background(), "/srv/go", "proj/sub")
	if err != nil || dir2 != dir+"/proj/sub" {
		t.Fatalf("second: %q %v", dir2, err)
	}
	if f.creates != 1 || f.starts != 1 {
		t.Errorf("a running workspace was created or started again: creates %d starts %d", f.creates, f.starts)
	}
}

func TestConcurrentFirstCreatesMakeOneWorkspace(t *testing.T) {
	f := newFakeWS()
	e := newEnsurer(f, "b1")
	var wg sync.WaitGroup
	dirs := make(chan string, 32)
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			d, _, err := e.WorkDir(context.Background(), "/srv/go", "")
			if err != nil {
				t.Error(err)
			}
			dirs <- d
		}()
	}
	wg.Wait()
	close(dirs)
	seen := map[string]bool{}
	for d := range dirs {
		seen[d] = true
	}
	if len(seen) != 1 || f.creates != 1 || len(f.byID) != 1 {
		t.Errorf("dirs %v creates %d workspaces %d", seen, f.creates, len(f.byID))
	}
}

func TestALostCreateResponseNeverMakesASecondWorkspace(t *testing.T) {
	f := newFakeWS()
	f.failNext = errors.New("the answer was lost")
	e := newEnsurer(f, "b1")
	if _, _, err := e.WorkDir(context.Background(), "/srv/go", ""); err == nil {
		t.Fatal("the lost answer was not reported")
	}
	dir, id, err := e.WorkDir(context.Background(), "/srv/go", "")
	if err != nil || len(f.byID) != 1 || !strings.Contains(dir, string(id)) {
		t.Fatalf("retry: %q %v workspaces %d", dir, err, len(f.byID))
	}
	if f.creates != 1 {
		t.Errorf("the retry created again (%d Create calls): it must find the workspace in the list", f.creates)
	}
}

func TestAStoppedWorkspaceIsStartedAndAQuotaRefusalIsClosed(t *testing.T) {
	f := newFakeWS()
	e := newEnsurer(f, "b1")
	id := workspaceIDFor("b1", "/srv/go")
	f.byID[id] = workspace.Workspace{ID: id, Root: "/srv/go", Template: "go-worker", Status: workspace.StatusStopped}
	if _, _, err := e.WorkDir(context.Background(), "/srv/go", ""); err != nil || f.starts != 1 || f.creates != 0 {
		t.Fatalf("stopped: %v starts %d creates %d", err, f.starts, f.creates)
	}
	g := newFakeWS()
	g.quota = true
	_, _, err := newEnsurer(g, "b1").WorkDir(context.Background(), "/srv/py", "")
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonQuota {
		t.Fatalf("quota: %v", err)
	}
}

func TestOnlyATemplatedRootAndACleanRelativeSubdirectoryHaveAWorkDirectory(t *testing.T) {
	f := newFakeWS()
	e := newEnsurer(f, "b1")
	for _, tc := range []struct{ root, sub string }{
		{"/srv/other", ""}, {"/srv/go/", ""}, {"srv/go", ""}, {"/srv/go", "../x"}, {"/srv/go", "/abs"}, {"/srv/go", "a/../b"}, {"/srv/go", "a//b"}, {"/srv/go", "./a"},
		{"/srv/go", "a\x00b"}, {"/srv/go", "a\nb"}, {"/srv/go", ".."},
	} {
		if d, _, err := e.WorkDir(context.Background(), tc.root, tc.sub); err == nil {
			t.Errorf("%q %q accepted: %q", tc.root, tc.sub, d)
		}
	}
	if f.creates != 0 {
		t.Errorf("a refused request made a workspace (%d)", f.creates)
	}
}
