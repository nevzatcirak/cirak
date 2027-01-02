package main

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// WP2 (ADR-022 A1 section 5): the order is Create, seed, Start; the container never runs before the seed is done; a root that is not a project's is not touched.

type orderWS struct {
	*fakeWS
	mu       sync.Mutex
	log      []string
	startErr error
}

func (o *orderWS) rec(s string) { o.mu.Lock(); o.log = append(o.log, s); o.mu.Unlock() }
func (o *orderWS) events() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Join(o.log, ",")
}
func (o *orderWS) Create(ctx context.Context, s workspace.Spec) (workspace.Workspace, error) {
	o.rec("create")
	return o.fakeWS.Create(ctx, s)
}

// startErr is the state of the context the last Start was given.
func (o *orderWS) startCtxErr() error { o.mu.Lock(); defer o.mu.Unlock(); return o.startErr }

func (o *orderWS) Start(ctx context.Context, id workspace.ID) error {
	o.rec("start")
	o.mu.Lock()
	o.startErr = ctx.Err()
	o.mu.Unlock()
	return o.fakeWS.Start(ctx, id)
}

type seedRig struct {
	smu    sync.Mutex // the fake seeder's own state: a test that creates two agents at once reads `done` outside the root's lock, as the real seeded() reads the disk
	ws     *orderWS
	e      *workspaceEnsurer
	done   map[string]bool
	reqs   []seed.Request
	never  bool
	failBy error

	refreshed []string
}

func newSeedRig(t *testing.T) *seedRig {
	t.Helper()
	ws := &orderWS{fakeWS: newFakeWS()}
	reg := bindReg{"api": {Name: "api", Remote: "acme/api", State: projects.StateCloned}}
	b := wsbind.New(bindClone, []string{"acme"}, reg, bindRecs{ws: ws.fakeWS}, func(string, string) (uint64, uint64, error) { return 7, 99, nil })
	e := newWorkspaceEnsurer(ws, "b1", "/var/lib/cirak/ws-state", map[string]string{"/srv/py": "py-worker"})
	e.mkSub = func(string, string, docker.ACL) error { return nil }
	e.useACL(1000, func(context.Context, workspace.ID) (uint32, error) { return 437680, nil })
	e.useBindings(b, "untrusted", 4, "chat", func(context.Context, string, string, string) error { return nil })
	r := &seedRig{ws: ws, e: e, done: map[string]bool{}, never: true}
	e.setSeeder(&workspaceSeeder{
		seed: func(_ context.Context, q seed.Request) error {
			ws.rec("seed")
			r.smu.Lock()
			defer r.smu.Unlock()
			r.reqs = append(r.reqs, q)
			if r.failBy != nil {
				return r.failBy
			}
			r.done[q.Dir] = true
			return nil
		},
		neverStarted: func(context.Context, workspace.ID) (bool, error) { return r.never, nil },
		seeded:       func(dir string) (bool, error) { r.smu.Lock(); defer r.smu.Unlock(); return r.done[dir], nil },
	})
	return r
}

// the project of the rig: its clone is bindClone/api and its workspace is bound to it (the source of the seed is the admitted binding, never a second answer)
const seedProject = bindClone + "/api"

func TestAProjectsWorkspaceIsSeededBetweenItsCreateAndItsFirstStart(t *testing.T) {
	r := newSeedRig(t)
	if _, _, err := r.e.WorkDir(context.Background(), seedProject, ""); err != nil {
		t.Fatal(err)
	}
	if got := r.ws.events(); got != "create,seed,start" {
		t.Fatalf("the order is %q", got)
	}
	q := r.reqs[0]
	id := workspaceIDFor("b1", seedProject)
	if q.Dir != "/var/lib/cirak/ws-state/"+string(id) || q.Source != seedProject || q.Remote.URL() != "https://github.com/acme/api.git" || q.ContainerUID != 437680 || !q.NeverStarted {
		t.Fatalf("the request: %+v", q)
	}
	// a second call finds it seeded and running: nothing is seeded or started again
	if _, _, err := r.e.WorkDir(context.Background(), seedProject, ""); err != nil {
		t.Fatal(err)
	}
	if got := r.ws.events(); got != "create,seed,start" {
		t.Fatalf("a second call did more: %q", got)
	}
	if len(r.reqs) != 1 {
		t.Fatalf("%d seeds", len(r.reqs))
	}
}

func TestARootThatIsNotAProjectsIsNeverSeeded(t *testing.T) {
	r := newSeedRig(t)
	if _, _, err := r.e.WorkDir(context.Background(), "/srv/py", ""); err != nil {
		t.Fatal(err)
	}
	if got := r.ws.events(); got != "create,start" || len(r.reqs) != 0 {
		t.Fatalf("%q %d", got, len(r.reqs))
	}
}

func TestAFailedSeedNeverStartsTheContainerAndTheNextCallSeedsAgain(t *testing.T) {
	r := newSeedRig(t)
	r.failBy = &seed.Error{Reason: seed.ReasonFailed}
	_, _, err := r.e.WorkDir(context.Background(), seedProject, "")
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonStorage {
		t.Fatalf("%v", err)
	}
	if strings.Contains(err.Error(), "seed_failed") || strings.Contains(err.Error(), "widgets") {
		t.Errorf("the caller was told more than a closed word: %v", err)
	}
	if got := r.ws.events(); got != "create,seed" {
		t.Fatalf("a container was started after a failed seed: %q", got)
	}
	r.failBy = nil
	if _, _, err := r.e.WorkDir(context.Background(), seedProject, ""); err != nil {
		t.Fatal(err)
	}
	if got := r.ws.events(); got != "create,seed,seed,start" {
		t.Fatalf("%q", got)
	}
}

func TestAContainerThatMayHaveRunIsNeverSeededAndNeverHandedOut(t *testing.T) {
	r := newSeedRig(t)
	r.never = false
	r.failBy = &seed.Error{Reason: seed.ReasonStarted} // what the real seeder answers when it is told the container ran
	if _, _, err := r.e.WorkDir(context.Background(), seedProject, ""); err == nil {
		t.Fatal("a workspace whose container may have run was handed out unseeded")
	}
	if r.reqs[0].NeverStarted || r.ws.fakeWS.starts != 0 {
		t.Fatalf("%+v starts %d", r.reqs[0], r.ws.fakeWS.starts)
	}
	// and a workspace that already runs and is not seeded is refused without a seed attempt
	r2 := newSeedRig(t)
	id := workspaceIDFor("b1", seedProject)
	r2.ws.byID[id] = workspace.Workspace{ID: id, Root: seedProject, Template: "untrusted", Status: workspace.StatusRunning, Binding: workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 99}}
	if _, _, err := r2.e.WorkDir(context.Background(), seedProject, ""); err == nil || len(r2.reqs) != 0 || r2.ws.fakeWS.starts != 0 {
		t.Fatalf("%v %d %d", err, len(r2.reqs), r2.ws.fakeWS.starts)
	}
}

func TestAnEnsurerWithoutADaemonUserNeverSeeds(t *testing.T) {
	r := newSeedRig(t)
	r.e.cuid = nil
	if _, _, err := r.e.WorkDir(context.Background(), seedProject, ""); err == nil || len(r.reqs) != 0 {
		t.Fatalf("%v %d", err, len(r.reqs))
	}
	if r.ws.fakeWS.starts != 0 {
		t.Fatal("started")
	}
}

// FIX-1821 (R1821-C P2-1): the request carries the question again, and it asks the daemon, not a copy of the first answer.
func TestTheSeedIsGivenTheQuestionAgain(t *testing.T) {
	r := newSeedRig(t)
	if _, _, err := r.e.WorkDir(context.Background(), seedProject, ""); err != nil {
		t.Fatal(err)
	}
	q := r.reqs[0]
	if q.Recheck == nil {
		t.Fatal("no Recheck in the request")
	}
	if never, err := q.Recheck(context.Background()); err != nil || !never {
		t.Fatalf("%v %v", never, err)
	}
	r.never = false // the container has run since
	if never, err := q.Recheck(context.Background()); err != nil || never {
		t.Fatalf("a started container was still never started: %v %v", never, err)
	}
}

// FIX-1821 (R1821-A P3-2): the ensure's two minutes do not bound the seed, and what follows the seed has a fresh bound.
func TestASeedLongerThanTheEnsureTimeoutIsNotCutAndTheStartAfterItHasAFreshBound(t *testing.T) {
	r := newSeedRig(t)
	r.e.timeout = 80 * time.Millisecond
	r.e.seedTimeout = 5 * time.Second
	inner := r.e.seeder.seed
	r.e.seeder.seed = func(ctx context.Context, q seed.Request) error {
		select {
		case <-time.After(250 * time.Millisecond): // three times the ensure's bound
		case <-ctx.Done():
			return ctx.Err()
		}
		return inner(ctx, q)
	}
	if _, _, err := r.e.WorkDir(context.Background(), seedProject, ""); err != nil {
		t.Fatalf("a slow seed was cut by the ensure's bound: %v", err)
	}
	if got := r.ws.events(); got != "create,seed,start" || r.ws.startCtxErr() != nil {
		t.Fatalf("events %q, the start's context: %v", got, r.ws.startCtxErr())
	}
	// and the seed has a bound of its own
	r2 := newSeedRig(t)
	r2.e.seedTimeout = 60 * time.Millisecond
	r2.e.seeder.seed = func(ctx context.Context, q seed.Request) error { <-ctx.Done(); return ctx.Err() }
	if _, _, err := r2.e.WorkDir(context.Background(), seedProject, ""); err == nil || r2.ws.events() != "create" {
		t.Fatalf("a hung seed: %v %q", err, r2.ws.events())
	}
}

// FIX-1821 (R1821-C P2-1, R1820-E P2-1): the production guard of the lifecycle's start, on real marker files.
func TestTheSeedStartGuardRefusesACopyingOrUnreadableMarkerAndNothingElse(t *testing.T) {
	state := t.TempDir()
	id := workspaceIDFor("b1", seedProject)
	dir := filepath.Join(state, string(id))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	g := seedStartGuard(state, nil)
	ctx := context.Background()
	for _, tc := range []struct {
		name, marker string
		want         bool // refused
	}{{"no marker", "", false}, {"done", "done\n", false}, {"copying", "copying\n", true}, {"garbage", "garbage\n", true}} {
		os.Remove(filepath.Join(dir, "seed"))
		if tc.marker != "" {
			os.WriteFile(filepath.Join(dir, "seed"), []byte(tc.marker), 0o600)
		}
		if err := g(ctx, id); (err != nil) != tc.want {
			t.Errorf("%s: %v, refused want %v", tc.name, err, tc.want)
		}
	}
	// a marker that is a link is not read through
	os.Remove(filepath.Join(dir, "seed"))
	os.Symlink("/etc/hostname", filepath.Join(dir, "seed"))
	if err := g(ctx, id); err == nil {
		t.Error("a link as the marker was not refused")
	}
	// an ID that is not an ID is never joined to the state directory: a sibling directory with a `done` marker must not be read through "../"
	sib := state + "-sibling"
	if err := os.Mkdir(sib, 0o700); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(sib)
	os.WriteFile(filepath.Join(sib, "seed"), []byte("done\n"), 0o600)
	for _, bad := range []workspace.ID{workspace.ID("../" + filepath.Base(sib)), "../../etc", "", "ws_short"} {
		if err := g(ctx, bad); err == nil {
			t.Errorf("the invalid ID %q was not refused", bad)
		}
	}
	if err := g(ctx, workspaceIDFor("b1", "/srv/py")); err == nil {
		t.Error("a workspace with no directory was not refused")
	}
}

// The runtime gives the lifecycle the guard (source pin: the runtime needs a daemon).
func TestTheRuntimeGivesTheLifecycleTheSeedStartGuard(t *testing.T) {
	b, err := os.ReadFile("workspaceruntime.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "startGuard: seedStartGuard(s.StateDir, ens.boundIDs)") {
		t.Error("workspaceruntime.go does not pass seedStartGuard(s.StateDir, ens.boundIDs) to the lifecycle")
	}
	l, err := os.ReadFile("workspacelife.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(l), "StartGuard: d.startGuard") {
		t.Error("workspacelife.go does not give wslife.Deps the StartGuard")
	}
}

// JOIN-SEED, D120 (closed by default): a bound workspace is started by the lifecycle only with the marker `done`; no marker, `copying`, garbage and an unreadable bound set refuse; a workspace
// that is not bound keeps the older rule (no marker is not held).
func TestTheSeedStartGuardHoldsABoundWorkspaceToADoneMarker(t *testing.T) {
	state := t.TempDir()
	bound := workspaceIDFor("b1", seedProject)
	plain := workspaceIDFor("b1", "/srv/py")
	for _, id := range []workspace.ID{bound, plain} {
		if err := os.Mkdir(filepath.Join(state, string(id)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	set := map[workspace.ID]bool{bound: true}
	var setErr error
	g := seedStartGuard(state, func(context.Context) (map[workspace.ID]bool, error) { return set, setErr })
	ctx := context.Background()
	marker := func(id workspace.ID, m string) {
		p := filepath.Join(state, string(id), "seed")
		os.Remove(p)
		if m != "" {
			os.WriteFile(p, []byte(m), 0o600)
		}
	}
	for _, tc := range []struct {
		name, marker       string
		boundWant, plainOK bool // bound refused?, plain refused?
	}{
		{"no marker", "", true, false}, {"done", "done\n", false, false}, {"copying", "copying\n", true, true}, {"garbage", "garbage\n", true, true},
	} {
		marker(bound, tc.marker)
		marker(plain, tc.marker)
		if err := g(ctx, bound); (err != nil) != tc.boundWant {
			t.Errorf("bound, %s: %v, refused want %v", tc.name, err, tc.boundWant)
		}
		if err := g(ctx, plain); (err != nil) != tc.plainOK {
			t.Errorf("plain, %s: %v, refused want %v", tc.name, err, tc.plainOK)
		}
	}
	// an unreadable bound set refuses every start, even of a seeded workspace
	marker(bound, "done\n")
	setErr = errors.New("records")
	if err := g(ctx, bound); err == nil {
		t.Error("an unreadable bound set did not refuse")
	}
	if err := g(ctx, plain); err == nil {
		t.Error("an unreadable bound set let a workspace start")
	}
}

// The guard's set is what the binder reads from the records: every bound, not-deleted record, whatever its root is now; the ensurer has none without a binder.
func TestTheEnsurersBoundIDsAreTheBoundRecordsAndNothingElse(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	ctx := context.Background()
	if _, _, err := x.e.WorkDir(ctx, bindClone+"/api", ""); err != nil {
		t.Fatal(err)
	}
	gone := workspace.ID("ws_dddddddddddddddddddddddddd")
	x.ws.byID[gone] = workspace.Workspace{ID: gone, Root: bindClone + "/old", Template: "untrusted", Status: workspace.StatusDeleted, Binding: workspace.Binding{Project: "old", Remote: "acme/old", Dev: 1, Ino: 1}}
	moved := workspace.ID("ws_eeeeeeeeeeeeeeeeeeeeeeeeee")
	x.ws.byID[moved] = workspace.Workspace{ID: moved, Root: "/not/under/the/clone/root", Template: "untrusted", Status: workspace.StatusStopped, Binding: workspace.Binding{Project: "api", Remote: "acme/api", Dev: 1, Ino: 1}}
	plain := workspace.ID("ws_ffffffffffffffffffffffffff")
	x.ws.byID[plain] = workspace.Workspace{ID: plain, Root: "/srv/go", Template: "go-worker", Status: workspace.StatusStopped}
	ids, err := x.e.boundIDs(ctx)
	if err != nil || !ids[workspaceIDFor("b1", bindClone+"/api")] || !ids[moved] || ids[gone] || ids[plain] || len(ids) != 2 {
		t.Errorf("%v %v", ids, err)
	}
	if got, err := (&workspaceEnsurer{}).boundIDs(ctx); got != nil || err != nil {
		t.Errorf("no binder: %v %v", got, err)
	}
}

// WP5 (ADR-033 A1, D117): the Bridge's clone is refreshed before the FIRST seed of a project's workspace and never otherwise; a refresh that fails never stops the workspace, and the answer
// says so with the age of the copy.

func (r *seedRig) withRefresh(fn func(ctx context.Context, name string, rem projects.Remote) (time.Duration, error)) *seedRig {
	r.e.seeder.refresh = func(ctx context.Context, name string, rem projects.Remote) (time.Duration, error) {
		r.ws.rec("refresh")
		r.refreshed = append(r.refreshed, name+"|"+rem.String())
		return fn(ctx, name, rem)
	}
	return r
}

func TestTheCloneIsRefreshedBeforeTheFirstSeedAndNotAfter(t *testing.T) {
	r := newSeedRig(t).withRefresh(func(context.Context, string, projects.Remote) (time.Duration, error) { return 0, nil })
	_, _, got, err := r.e.workDir(context.Background(), seedProject, "")
	if err != nil {
		t.Fatal(err)
	}
	if ev := r.ws.events(); ev != "create,refresh,seed,start" {
		t.Fatalf("the order is %q", ev)
	}
	if len(r.refreshed) != 1 || r.refreshed[0] != "api|acme/api" {
		t.Fatalf("refreshed %q", r.refreshed)
	}
	if got.refreshFailed || got.staleAge != 0 {
		t.Errorf("a refresh that worked says %+v", got)
	}
	// a second call finds the workspace seeded: no refresh, no seed, no start, and no sentence
	_, _, got, err = r.e.workDir(context.Background(), seedProject, "")
	if err != nil || len(r.refreshed) != 1 || r.ws.events() != "create,refresh,seed,start" || got.refreshFailed {
		t.Fatalf("a second call: %v %q %+v", err, r.ws.events(), got)
	}
}

func TestARefreshThatFailsStillSeedsAndStartsAndSaysSoWithTheAge(t *testing.T) {
	var logged strings.Builder
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	r := newSeedRig(t).withRefresh(func(context.Context, string, projects.Remote) (time.Duration, error) {
		return 50 * time.Hour, &projects.Error{Code: "UPSTREAM_FAILURE", Reason: projects.ReasonRefreshFailed, Message: "git fetch failed: https://github.com/acme/api.git token=SECRET"}
	})
	_, _, got, err := r.e.workDir(context.Background(), seedProject, "")
	if err != nil {
		t.Fatalf("a refresh that failed stopped the workspace: %v", err)
	}
	if ev := r.ws.events(); ev != "create,refresh,seed,start" {
		t.Fatalf("the order is %q", ev)
	}
	if !got.refreshFailed || got.staleAge != 50*time.Hour {
		t.Errorf("%+v", got)
	}
	// the journal gets no text of the error (no URL, no token): the closed reason when the error is the refresh's own, a fixed line otherwise
	if strings.Contains(logged.String(), "SECRET") || strings.Contains(logged.String(), "github.com") || !strings.Contains(logged.String(), "the clone was not refreshed: "+projects.ReasonRefreshFailed) {
		t.Errorf("the journal line: %q", logged.String())
	}
	// the sentence is built from the closed values only: not from the error's text
	_, _, v, err := (createWorkspaces{e: r.e}).ProjectWorkDir(context.Background(), seedProject, "")
	if err != nil {
		t.Fatal(err)
	}
	if v.RefreshFailed || v.RepoAgeSeconds != 0 { // the first call is gone: this is a second call on a seeded workspace, which says nothing
		t.Errorf("a second call says %+v", v)
	}
}

func TestTheFirstOpenOfAProjectCarriesTheStaleSentenceInItsView(t *testing.T) {
	r := newSeedRig(t).withRefresh(func(context.Context, string, projects.Remote) (time.Duration, error) {
		return 50 * time.Hour, errors.New("lost")
	})
	_, _, v, err := (createWorkspaces{e: r.e}).ProjectWorkDir(context.Background(), seedProject, "")
	if err != nil {
		t.Fatal(err)
	}
	if !v.RefreshFailed || v.RepoAgeSeconds != int64((50*time.Hour)/time.Second) || !v.Seeded {
		t.Errorf("%+v", v)
	}
}

func TestNoRefreshForARootThatIsNotAProjectsOrForASeedThatIsDoneOrRefused(t *testing.T) {
	r := newSeedRig(t).withRefresh(func(context.Context, string, projects.Remote) (time.Duration, error) { return 0, nil })
	if _, _, err := r.e.WorkDir(context.Background(), "/srv/py", ""); err != nil || len(r.refreshed) != 0 {
		t.Fatalf("a root that is not a project's: %v %q", err, r.refreshed)
	}
	// the container may have run: nothing is seeded, so nothing is refreshed either
	r2 := newSeedRig(t).withRefresh(func(context.Context, string, projects.Remote) (time.Duration, error) { return 0, nil })
	r2.never = false
	r2.failBy = &seed.Error{Reason: seed.ReasonStarted}
	if _, _, err := r2.e.WorkDir(context.Background(), seedProject, ""); err == nil {
		t.Fatal("a workspace that may have run was seeded")
	}
	if len(r2.refreshed) != 0 {
		t.Errorf("refreshed for a seed that cannot be made: %q", r2.refreshed)
	}
	// a seed that is already done: the existing workspace's work/ is never touched and the clone is not fetched for it
	r3 := newSeedRig(t).withRefresh(func(context.Context, string, projects.Remote) (time.Duration, error) { return 0, nil })
	id := workspaceIDFor("b1", seedProject)
	r3.done["/var/lib/cirak/ws-state/"+string(id)] = true
	if _, _, err := r3.e.WorkDir(context.Background(), seedProject, ""); err != nil || len(r3.refreshed) != 0 || len(r3.reqs) != 0 {
		t.Errorf("a done seed: %v %q %d", err, r3.refreshed, len(r3.reqs))
	}
}

func TestAnEnsurerWithNoRefreshStillSeeds(t *testing.T) {
	r := newSeedRig(t)
	if _, _, got, err := r.e.workDir(context.Background(), seedProject, ""); err != nil || got.refreshFailed || len(r.reqs) != 1 {
		t.Fatalf("%v %+v %d", err, got, len(r.reqs))
	}
}

// WS-DELETE (task #1973): the workspace of a project that a person removed is released: the next open makes a new one, seeds it again and starts it, and does not hand out the tombstone.
func TestAProjectWhoseWorkspaceWasRemovedGetsAFreshOneSeededAgain(t *testing.T) {
	r := newSeedRig(t)
	ctx := context.Background()
	if _, _, _, err := r.e.workDir(ctx, seedProject, ""); err != nil {
		t.Fatal(err)
	}
	id := workspaceIDFor("b1", seedProject)
	dir := "/var/lib/cirak/ws-state/" + string(id)
	// the removal: the record is a tombstone, the state directory (and with it the seed marker) is gone, the container never ran
	r.ws.mu.Lock()
	w := r.ws.byID[id]
	w.Status = workspace.StatusDeleted
	r.ws.byID[id] = w
	r.ws.mu.Unlock()
	delete(r.done, dir)
	r.never = true
	_, _, got, err := r.e.workDir(ctx, seedProject, "")
	if err != nil {
		t.Fatalf("an open after a removal: %v", err)
	}
	if !got.created {
		t.Error("the tombstone was handed out as the workspace")
	}
	// review #1983 P2-1 (ADR-038 A5 section 3): the new workspace has another id; the old one stays a tombstone
	newID := workspaceIDFor("b1", seedProject)
	for k := range r.ws.byID {
		if k != id {
			newID = k
		}
	}
	if newID == id || r.ws.byID[id].Status != workspace.StatusDeleted {
		t.Errorf("the id of the removed workspace was issued again: new %s old %s (%s)", newID, id, r.ws.byID[id].Status)
	}
	if ev := r.ws.events(); ev != "create,seed,start,create,seed,start" {
		t.Fatalf("the order is %q", ev)
	}
	if len(r.reqs) != 2 {
		t.Fatalf("%d seeds, want 2", len(r.reqs))
	}
}
