package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
)

// WP2 (ADR-022 A1 section 5): the order is Create, seed, Start; the container never runs before the seed is done; a root that is not a project's is not touched.

type orderWS struct {
	*fakeWS
	mu  sync.Mutex
	log []string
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
func (o *orderWS) Start(ctx context.Context, id workspace.ID) error {
	o.rec("start")
	return o.fakeWS.Start(ctx, id)
}

type seedRig struct {
	ws     *orderWS
	e      *workspaceEnsurer
	done   map[string]bool
	reqs   []seed.Request
	never  bool
	failBy error
}

func newSeedRig(t *testing.T) *seedRig {
	t.Helper()
	ws := &orderWS{fakeWS: newFakeWS()}
	e := newWorkspaceEnsurer(ws, "b1", "/var/lib/cirak/ws-state", map[string]string{"/srv/go": "go-worker", "/srv/py": "py-worker"})
	e.useACL(1000, func(context.Context, workspace.ID) (uint32, error) { return 437680, nil })
	r := &seedRig{ws: ws, e: e, done: map[string]bool{}, never: true}
	e.seeder = &workspaceSeeder{
		source: func(root string) (string, projects.Remote, bool) {
			if root == "/srv/go" {
				return "/clones/widgets", projects.Remote{Org: "acme", Repo: "widgets"}, true
			}
			return "", projects.Remote{}, false
		},
		seed: func(_ context.Context, q seed.Request) error {
			ws.rec("seed")
			r.reqs = append(r.reqs, q)
			if r.failBy != nil {
				return r.failBy
			}
			r.done[q.Dir] = true
			return nil
		},
		neverStarted: func(context.Context, workspace.ID) (bool, error) { return r.never, nil },
		seeded:       func(dir string) (bool, error) { return r.done[dir], nil },
	}
	return r
}

func TestAProjectsWorkspaceIsSeededBetweenItsCreateAndItsFirstStart(t *testing.T) {
	r := newSeedRig(t)
	if _, _, err := r.e.WorkDir(context.Background(), "/srv/go", ""); err != nil {
		t.Fatal(err)
	}
	if got := r.ws.events(); got != "create,seed,start" {
		t.Fatalf("the order is %q", got)
	}
	q := r.reqs[0]
	id := workspaceIDFor("b1", "/srv/go")
	if q.Dir != "/var/lib/cirak/ws-state/"+string(id) || q.Source != "/clones/widgets" || q.Remote.URL() != "https://github.com/acme/widgets.git" || q.ContainerUID != 437680 || !q.NeverStarted {
		t.Fatalf("the request: %+v", q)
	}
	// a second call finds it seeded and running: nothing is seeded or started again
	if _, _, err := r.e.WorkDir(context.Background(), "/srv/go", ""); err != nil {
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
	_, _, err := r.e.WorkDir(context.Background(), "/srv/go", "")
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
	if _, _, err := r.e.WorkDir(context.Background(), "/srv/go", ""); err != nil {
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
	if _, _, err := r.e.WorkDir(context.Background(), "/srv/go", ""); err == nil {
		t.Fatal("a workspace whose container may have run was handed out unseeded")
	}
	if r.reqs[0].NeverStarted || r.ws.fakeWS.starts != 0 {
		t.Fatalf("%+v starts %d", r.reqs[0], r.ws.fakeWS.starts)
	}
	// and a workspace that already runs and is not seeded is refused without a seed attempt
	r2 := newSeedRig(t)
	id := workspaceIDFor("b1", "/srv/go")
	r2.ws.byID[id] = workspace.Workspace{ID: id, Root: "/srv/go", Template: "go-worker", Status: workspace.StatusRunning}
	if _, _, err := r2.e.WorkDir(context.Background(), "/srv/go", ""); err == nil || len(r2.reqs) != 0 || r2.ws.fakeWS.starts != 0 {
		t.Fatalf("%v %d %d", err, len(r2.reqs), r2.ws.fakeWS.starts)
	}
}

func TestAnEnsurerWithoutADaemonUserNeverSeeds(t *testing.T) {
	r := newSeedRig(t)
	r.e.cuid = nil
	if _, _, err := r.e.WorkDir(context.Background(), "/srv/go", ""); err == nil || len(r.reqs) != 0 {
		t.Fatalf("%v %d", err, len(r.reqs))
	}
	if r.ws.fakeWS.starts != 0 {
		t.Fatal("started")
	}
}
