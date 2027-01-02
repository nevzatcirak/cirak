package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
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
	// barrier, when set, makes a List wait until a second List is in flight (or a timeout): without a lock around list-then-create, two callers are then both past
	// List before either Create, which is the interleaving the lock exists to prevent (review #1539 P2-1).
	barrier *listBarrier
	// createHook runs inside Create before the workspace is made (used to hold one root's create while another root is ensured).
	createHook func(workspace.Spec)
	listHook   func(context.Context)
}

type listBarrier struct {
	mu      sync.Mutex
	n       int
	ch      chan struct{}
	timeout time.Duration
}

func newListBarrier() *listBarrier {
	return &listBarrier{ch: make(chan struct{}), timeout: 150 * time.Millisecond}
}

func (b *listBarrier) arrive() {
	b.mu.Lock()
	b.n++
	if b.n == 2 {
		close(b.ch)
	}
	b.mu.Unlock()
	select {
	case <-b.ch:
	case <-time.After(b.timeout):
	}
}

func newFakeWS() *fakeWS { return &fakeWS{byID: map[workspace.ID]workspace.Workspace{}} }

func (f *fakeWS) Create(_ context.Context, s workspace.Spec) (workspace.Workspace, error) {
	if f.createHook != nil {
		f.createHook(s)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	atomic.AddInt32(&f.creates, 1)
	if w, ok := f.byID[s.ID]; ok && w.Status != workspace.StatusDeleted { // as the Docker provider: a deleted workspace is a tombstone, a create over it makes a new one (WS-DELETE)
		return w, nil
	}
	if f.quota {
		return workspace.Workspace{}, &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota}
	}
	w := workspace.Workspace{ID: s.ID, Root: s.Root, Template: s.Template, Status: workspace.StatusStopped, Binding: s.Binding}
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

// Stop is the provider's: a running workspace becomes stopped (FIX-3248: a failed OpenCode create leaves nothing that runs).
func (f *fakeWS) Stop(_ context.Context, id workspace.ID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	w := f.byID[id]
	w.Status = workspace.StatusStopped
	f.byID[id] = w
	return nil
}
func (f *fakeWS) List(ctx context.Context) ([]workspace.Workspace, error) {
	if f.listHook != nil {
		f.listHook(ctx)
	}
	f.mu.Lock()
	var out []workspace.Workspace
	for _, w := range f.byID {
		out = append(out, w)
	}
	f.mu.Unlock()
	if f.barrier != nil {
		f.barrier.arrive() // the snapshot is taken BEFORE the wait: a second caller then holds an equally stale (empty) list, and both would Create
	}
	return out, nil
}

const ensureState = "/var/lib/cirak/ws-state"

func newEnsurer(f *fakeWS, bridge string) *workspaceEnsurer {
	e := newWorkspaceEnsurer(f, bridge, ensureState, map[string]string{"/srv/go": "go-worker", "/srv/py": "py-worker"})
	e.mkSub = func(string, string, docker.ACL) error { return nil } // the state directory of these tests does not exist
	return e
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
	f.barrier = newListBarrier()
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

// Review #1539 P3-1: the lock is per root. A slow create of one root's workspace does not hold the ensure of another root.
func TestASlowCreateOfOneRootDoesNotHoldAnotherRoot(t *testing.T) {
	f := newFakeWS()
	hold, entered := make(chan struct{}), make(chan struct{}, 1)
	f.createHook = func(s workspace.Spec) {
		if s.Root == "/srv/go" {
			entered <- struct{}{}
			<-hold
		}
	}
	e := newEnsurer(f, "b1")
	done := make(chan error, 1)
	go func() { _, _, err := e.WorkDir(context.Background(), "/srv/go", ""); done <- err }()
	<-entered
	other := make(chan error, 1)
	go func() { _, _, err := e.WorkDir(context.Background(), "/srv/py", ""); other <- err }()
	select {
	case err := <-other:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the ensure of another root waited for a create that holds only its own root")
	}
	close(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// Review #1539 P3-1: the provider calls of one ensure are bounded by a deadline of the ensurer's own, whatever the caller's context is.
func TestAnEnsureHasADeadlineOfItsOwn(t *testing.T) {
	f := newFakeWS()
	var got time.Time
	f.createHook = func(workspace.Spec) {}
	e := newEnsurer(f, "b1")
	e.timeout = 50 * time.Millisecond
	f.listHook = func(ctx context.Context) {
		d, ok := ctx.Deadline()
		if !ok {
			t.Error("the provider was called with a context that has no deadline")
		}
		got = d
	}
	if _, _, err := e.WorkDir(context.Background(), "/srv/go", ""); err != nil {
		t.Fatal(err)
	}
	if got.IsZero() || time.Until(got) > time.Second {
		t.Errorf("deadline %v", got)
	}
}

// Review #1539 P3-2: a workspace found under the fixed ID must be the root's own: another root or template there is refused, never used.
func TestAFoundWorkspaceOfAnotherRootOrTemplateIsRefused(t *testing.T) {
	for name, w := range map[string]workspace.Workspace{
		"another root":     {Root: "/srv/elsewhere", Template: "go-worker", Status: workspace.StatusRunning},
		"another template": {Root: "/srv/go", Template: "py-worker", Status: workspace.StatusRunning},
	} {
		f := newFakeWS()
		w.ID = workspaceIDFor("b1", "/srv/go")
		f.byID[w.ID] = w
		_, _, err := newEnsurer(f, "b1").WorkDir(context.Background(), "/srv/go", "")
		var we *workspace.Error
		if !errors.As(err, &we) || we.Reason != workspace.ReasonSpecConflict {
			t.Errorf("%s: %v", name, err)
		}
		if f.starts != 0 {
			t.Errorf("%s: a mismatched workspace was started", name)
		}
	}
}

// ---- WIRE-1e (task #1587) ----

// #1553 P3-1: the wait for a root's lock honours the caller's context. A create that is stuck holds the root's lock for at most the ensure's own timeout, and a second caller whose
// context ends first gives up with that context's error instead of waiting for the first.
func TestACallerWhoseContextEndsGivesUpWaitingForTheRootsLock(t *testing.T) {
	f := newFakeWS()
	hold, entered := make(chan struct{}), make(chan struct{}, 1)
	f.createHook = func(workspace.Spec) { entered <- struct{}{}; <-hold }
	e := newEnsurer(f, "b1")
	first := make(chan error, 1)
	go func() { _, _, err := e.WorkDir(context.Background(), "/srv/go", ""); first <- err }()
	<-entered
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	second := make(chan error, 1)
	go func() { _, _, err := e.WorkDir(ctx, "/srv/go", ""); second <- err }()
	var err error
	select {
	case err = <-second:
	case <-time.After(3 * time.Second): // a wait that ignores the context must fail here, not at the go test timeout
		close(hold)
		t.Fatal("the second caller was still waiting for the root's lock after its context ended")
	}
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("the second caller: %v after %v", err, time.Since(start))
	}
	close(hold)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	// the lock is free again: a later caller is served
	if _, _, err := e.WorkDir(context.Background(), "/srv/go", ""); err != nil {
		t.Fatal(err)
	}
}

// RootOf maps a session directory in a workspace back to the lifecycle root whose workspace it is (the caps of create_session count by root).
func TestRootOfMapsAWorkspaceDirectoryToItsRootAndNothingElse(t *testing.T) {
	e := newEnsurer(newFakeWS(), "b1")
	id := workspaceIDFor("b1", "/srv/go")
	work := ensureState + "/" + string(id) + "/work"
	for dir, want := range map[string]string{
		work:                           "/srv/go",
		work + "/proj/sub":             "/srv/go",
		work + "x/proj":                "",
		ensureState + "/" + string(id): "",
		ensureState + "/" + string(id) + "/claude/projects":                     "",
		ensureState + "/" + string(workspaceIDFor("b1", "/srv/py")) + "/work/p": "/srv/py",
		ensureState + "/ws_other/work/p":                                        "",
		"/srv/go/proj":                                                          "",
		"":                                                                      "",
	} {
		got, ok := e.RootOf(dir)
		if got != want || ok != (want != "") {
			t.Errorf("%q: %q %v, want %q", dir, got, ok, want)
		}
	}
}

// The session directory exists before the child starts (a missing working directory fails the exec), is made without ever following a link the container may have planted in the
// work directory, and inherits what the work directory's default list gives (the lists are checked in TestASubdirectoryMustInheritExactlyTheWorkDirectorysList).
func TestTheSubdirectoryIsMadeInsideTheWorkDirectoryAndNeverThroughALink(t *testing.T) {
	state := realDir(t)
	f := newFakeWS()
	e := newWorkspaceEnsurer(f, "b1", state, map[string]string{"/srv/go": "go-worker"})
	e.verify = func(*os.File, docker.ACL) error { return nil } // the lists are the subject of TestASubdirectoryMustInheritExactlyTheWorkDirectorysList
	id := workspaceIDFor("b1", "/srv/go")
	work := filepath.Join(state, string(id), "work")
	if err := os.MkdirAll(work, 0o770); err != nil {
		t.Fatal(err)
	}
	dir, _, err := e.WorkDir(context.Background(), "/srv/go", "proj/sub")
	if err != nil || dir != work+"/proj/sub" {
		t.Fatalf("%q %v", dir, err)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() || fi.Mode().Perm()&0o700 != 0o700 {
		t.Errorf("the session directory: %v %v", fi, err)
	}
	// a second call finds it
	if _, _, err := e.WorkDir(context.Background(), "/srv/go", "proj/sub"); err != nil {
		t.Errorf("again: %v", err)
	}
	// a link planted in the work directory: the Bridge never creates anything through it
	outside := filepath.Join(realDir(t), "victim")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(work, "evil")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.WorkDir(context.Background(), "/srv/go", "evil/made"); err == nil {
		t.Error("a subdirectory was made through a link")
	}
	if _, err := os.Lstat(filepath.Join(outside, "made")); !os.IsNotExist(err) {
		t.Errorf("something was created outside the work directory: %v", err)
	}
	// a link that stays inside the work directory is no better: the session directory is never made through one
	if err := os.MkdirAll(filepath.Join(work, "real"), 0o770); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(work, "real"), filepath.Join(work, "ln")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.WorkDir(context.Background(), "/srv/go", "ln/x"); err == nil {
		t.Error("a subdirectory was made through a link inside the work directory")
	}
	if _, err := os.Lstat(filepath.Join(work, "real", "x")); !os.IsNotExist(err) {
		t.Errorf("something was created behind the link: %v", err)
	}
	// a file in the way is refused too
	if err := os.WriteFile(filepath.Join(work, "afile"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.WorkDir(context.Background(), "/srv/go", "afile/x"); err == nil {
		t.Error("a subdirectory was made under a file")
	}
}

// WIRE-1e: what create_session is told about a refused workspace is the provider's closed word, never the daemon's text.
func TestTheCreateSourceTellsTheClosedReasonAndNotTheDaemonsText(t *testing.T) {
	f := newFakeWS()
	f.quota = true
	c := createWorkspaces{newEnsurer(f, "b1")}
	_, _, err := c.WorkDir(context.Background(), "/srv/go", "")
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Reason != workspace.ReasonQuota {
		t.Fatalf("%v", err)
	}
	if got := we.Error(); strings.Contains(got, "daemon") {
		t.Errorf("%q", got)
	}
	dir, id, err := createWorkspaces{newEnsurer(newFakeWS(), "b1")}.WorkDir(context.Background(), "/srv/go", "p")
	if err != nil || id != string(workspaceIDFor("b1", "/srv/go")) || !strings.HasSuffix(dir, "/work/p") {
		t.Errorf("%q %q %v", dir, id, err)
	}
	if r, ok := (createWorkspaces{newEnsurer(newFakeWS(), "b1")}).RootOf(dir); !ok || r != "/srv/go" {
		t.Errorf("RootOf %q %v", r, ok)
	}
}

// WIRE-1e-2 (task #1621 item 2): serve gives create_session the workspaces of the running runtime, through the lifecycle wiring; a wiring without the create tool (read-only)
// or without a runtime (the host provider) sets nothing and keeps a templated root refused. OpenCode on a templated root stays refused whatever is set (D95 item 3: the mcp
// tests pin the closed reason).
func TestMainGivesCreateSessionTheWorkspaces(t *testing.T) {
	src := readSource(t, "main.go")
	if !strings.Contains(src, "lc.setWorkspaces(wsrt)") {
		t.Error("serve does not hand the runtime's workspaces to create_session")
	}
	if !strings.Contains(readSource(t, "lifecycle.go"), "w.create.SetWorkspaces(createWorkspaces{rt.Ensurer()})") {
		t.Error("the lifecycle wiring does not give create_session the runtime's ensurer")
	}
}

func TestTheLifecycleWiringSetsTheWorkspacesOnlyWithACreateToolAndARuntime(t *testing.T) {
	var nilWiring *lifecycleWiring
	nilWiring.setWorkspaces(&workspaceRuntime{}) // no panic
	(&lifecycleWiring{}).setWorkspaces(&workspaceRuntime{})
	root := realDir(t)
	cc, err := mcp.NewCreateConfig(&lifecycle.Config{Roots: []lifecycle.Root{{Path: root, Modes: []string{lifecycle.ModeCreate}, MaxSessions: 1, Template: "go-worker"}}, MaxTotalSessions: 1, CreatePerHour: 1})
	if err != nil {
		t.Fatalf("a create config for the wiring test: %v", err)
	}
	w := &lifecycleWiring{create: cc}
	w.setWorkspaces(nil) // the host provider: no runtime
	if cc.HasWorkspaces() {
		t.Fatal("a wiring without a runtime set a workspace source")
	}
	w.setWorkspaces(&workspaceRuntime{ensurer: newWorkspaceEnsurer(newFakeWS(), "b1", "/var/lib/cirak/ws", map[string]string{root: "go-worker"})})
	if !cc.HasWorkspaces() {
		t.Fatal("the runtime's ensurer was not set")
	}
}

// WIRE-1e-2 (task #1621 item 3, #1614 P3-2): os.Root follows a RELATIVE link that stays inside the work directory, so the Lstat check alone keeps the session directory from
// being made behind one; and a name the container swaps for such a link between that check and the open is caught by comparing the device and inode of what was opened
// with what was checked.
func TestTheSubdirectoryIsNeverMadeBehindARelativeLinkInsideTheWorkDirectory(t *testing.T) {
	work := filepath.Join(realDir(t), "work")
	if err := os.MkdirAll(filepath.Join(work, "real"), 0o770); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("real", filepath.Join(work, "rel")); err != nil {
		t.Fatal(err)
	}
	if err := makeSubdir(work, "rel/x", noVerify); err == nil {
		t.Error("a subdirectory was made through a relative link")
	}
	if _, err := os.Lstat(filepath.Join(work, "real", "x")); !os.IsNotExist(err) {
		t.Errorf("something was made behind the relative link: %v", err)
	}
}

func TestANameSwappedForALinkAfterItsCheckIsRefused(t *testing.T) {
	work := filepath.Join(realDir(t), "work")
	for _, d := range []string{"proj", "other"} {
		if err := os.MkdirAll(filepath.Join(work, d), 0o770); err != nil {
			t.Fatal(err)
		}
	}
	old := makeSubdirBetween
	t.Cleanup(func() { makeSubdirBetween = old })
	makeSubdirBetween = func(part string) { // the container swaps the checked directory for a relative link to another one
		if part != "proj" {
			return
		}
		if err := os.Rename(filepath.Join(work, "proj"), filepath.Join(work, "proj.gone")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("other", filepath.Join(work, "proj")); err != nil {
			t.Fatal(err)
		}
	}
	if err := makeSubdir(work, "proj/x", noVerify); err == nil {
		t.Error("the swapped name was followed")
	}
	if _, err := os.Lstat(filepath.Join(work, "other", "x")); !os.IsNotExist(err) {
		t.Errorf("something was made behind the swapped link: %v", err)
	}
}

// noVerify accepts every new directory: the tests of the link and inode checks are not about the lists (TestASubdirectoryMustInheritExactlyTheWorkDirectorysList is).
func noVerify(*os.File) error { return nil }

// WS-DELETE, review #1983 P2-1 (ADR-038 A5 section 3: "a name is never reused after a delete"): the workspace made for a root after a removal has a NEW id, so the old host name, cookie
// scope, container and network names and artifact directory are never met by a new workspace; the first workspace of a root keeps today's id; the old id stays a tombstone.
func TestTheIDOfARemovedWorkspaceIsNeverIssuedAgain(t *testing.T) {
	f := newFakeWS()
	e := newEnsurer(f, "b1")
	ctx := context.Background()
	first := workspaceIDFor("b1", "/srv/go")
	if got := workspaceIDForGen("b1", "/srv/go", 1); got != first {
		t.Fatalf("generation 1 changed the id of every existing workspace: %s vs %s", got, first)
	}
	seen := map[workspace.ID]bool{first: true}
	tombstone := func(id workspace.ID) {
		f.mu.Lock()
		w := f.byID[id]
		w.Status = workspace.StatusDeleted
		f.byID[id] = w
		f.mu.Unlock()
	}
	cur := first
	for gen := 1; gen <= 4; gen++ {
		dir, id, _, err := e.workDir(ctx, "/srv/go", "")
		if err != nil {
			t.Fatalf("generation %d: %v", gen, err)
		}
		if id != cur && gen > 1 {
			if seen[id] {
				t.Fatalf("generation %d reuses the id %s", gen, id)
			}
			seen[id] = true
			cur = id
		}
		if gen == 1 && id != first {
			t.Fatalf("the first workspace changed its id: %s", id)
		}
		if want := ensureState + "/" + string(id) + "/work"; dir != want {
			t.Fatalf("dir %q want %q", dir, want)
		}
		// the same open again finds the same workspace: no new id without a removal
		if _, again, _, err := e.workDir(ctx, "/srv/go", ""); err != nil || again != id {
			t.Fatalf("a second open of generation %d: %s %v", gen, again, err)
		}
		// the workspace's own directory maps back to the root (its sessions are found, archived and counted)
		if root, ok := e.RootOf(ensureState + "/" + string(id) + "/work"); !ok || root != "/srv/go" {
			t.Fatalf("generation %d: %q %v", gen, root, ok)
		}
		tombstone(id)
	}
	if len(seen) != 4 {
		t.Fatalf("%d distinct ids", len(seen))
	}
	// every tombstone still maps to its root (a session of the dead workspace is still its root's), and no tombstone was handed out
	for id := range seen {
		if f.byID[id].Status != workspace.StatusDeleted {
			t.Errorf("%s is not a tombstone: %s", id, f.byID[id].Status)
		}
		if root, ok := e.RootOf(ensureState + "/" + string(id) + "/work"); !ok || root != "/srv/go" {
			t.Errorf("%s: %q %v", id, root, ok)
		}
	}
}

func TestARootWithEveryGenerationRemovedIsRefusedWithAClosedWord(t *testing.T) {
	f := newFakeWS()
	e := newEnsurer(f, "b1")
	for g := 1; g <= maxGenerations; g++ {
		id := workspaceIDForGen("b1", "/srv/go", g)
		f.byID[id] = workspace.Workspace{ID: id, Root: "/srv/go", Template: "go-worker", Status: workspace.StatusDeleted}
	}
	_, _, _, err := e.workDir(context.Background(), "/srv/go", "")
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonQuota {
		t.Fatalf("the generations ran out: %v", err)
	}
	if atomic.LoadInt32(&f.creates) != 0 {
		t.Error("a workspace was made")
	}
}
