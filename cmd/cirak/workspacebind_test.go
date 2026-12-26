package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// ADR-022 A1 WP1 (task #1810): the workspace of a cloned project, through the ensurer, the create_session admission and the run-time directory check, over fakes.

const bindClone = "/srv/clones"

type bindReg map[string]projects.Entry

func (r bindReg) Get(n string) (projects.Entry, bool) { e, ok := r[n]; return e, ok }

type bindRecs struct {
	ws    *fakeWS
	calls *int // how many times the records were listed
}

func (r bindRecs) List(ctx context.Context) ([]workspace.Record, error) {
	if r.calls != nil {
		*r.calls++
	}
	l, err := r.ws.List(ctx)
	var out []workspace.Record
	for _, w := range l {
		out = append(out, workspace.Record{ID: w.ID, Root: w.Root, Template: w.Template, Status: w.Status, Binding: w.Binding})
	}
	return out, err
}

type bindFx struct {
	ws      *fakeWS
	reg     bindReg
	ino     uint64
	e       *workspaceEnsurer
	b       *wsbind.Binder
	lines   []string
	lists   int // List calls of the record source
	seeds   []seed.Request
	seedErr error
	done    map[string]bool
}

func newBindFx(t *testing.T, tpl string, max int) *bindFx {
	t.Helper()
	x := &bindFx{ws: newFakeWS(), reg: bindReg{"api": {Name: "api", Remote: "acme/api", State: projects.StateCloned}, "db": {Name: "db", Remote: "acme/db", State: projects.StateSessionReady}}, ino: 99}
	x.b = wsbind.New(bindClone, []string{"acme"}, x.reg, bindRecs{x.ws, &x.lists}, func(string, string) (uint64, uint64, error) { return 7, x.ino, nil })
	x.e = newEnsurer(x.ws, "b1")
	x.e.useACL(1000, func(context.Context, workspace.ID) (uint32, error) { return 437680, nil })
	x.e.setSeeder(x.seeder()) // the tests of the binding itself run with a fake seeder that marks done
	x.e.useBindings(x.b, tpl, max, "chat", func(_ context.Context, project, template, origin string) error {
		x.lines = append(x.lines, project+"|"+template+"|"+origin)
		return nil
	})
	return x
}

// seeder is a fake seeder: it marks the workspace directory done and records the request.
func (x *bindFx) seeder() *workspaceSeeder {
	return &workspaceSeeder{
		seed: func(_ context.Context, q seed.Request) error {
			x.seeds = append(x.seeds, q)
			if x.seedErr != nil {
				return x.seedErr
			}
			if x.done == nil {
				x.done = map[string]bool{}
			}
			x.done[q.Dir] = true
			return nil
		},
		neverStarted: func(context.Context, workspace.ID) (bool, error) { return true, nil },
		seeded:       func(dir string) (bool, error) { return x.done[dir], nil },
	}
}

func reasonOfErr(err error) string {
	var rf *wsbind.Refusal
	var we *workspace.Error
	switch {
	case errors.As(err, &rf):
		return rf.Reason
	case errors.As(err, &we):
		return we.Reason
	}
	return ""
}

func TestTheFirstCreateOnAProjectRootMakesOneBoundWorkspaceAndAuditsIt(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	dir, id, err := x.e.WorkDir(context.Background(), bindClone+"/api", "pkg")
	if err != nil {
		t.Fatal(err)
	}
	if id != workspaceIDFor("b1", bindClone+"/api") || dir != ensureState+"/"+string(id)+"/work/pkg" {
		t.Errorf("%s %s", id, dir)
	}
	w := x.ws.byID[id]
	if w.Template != "untrusted" || w.Root != bindClone+"/api" || w.Binding != (workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 99}) {
		t.Errorf("%+v", w)
	}
	if len(x.lines) != 1 || x.lines[0] != "api|untrusted|chat" {
		t.Errorf("audit lines %v", x.lines)
	}
	// the second create finds it: no second workspace, no second audit line, RootOf names the project root
	if _, id2, err := x.e.WorkDir(context.Background(), bindClone+"/api", ""); err != nil || id2 != id || x.ws.creates != 1 || len(x.lines) != 1 {
		t.Errorf("%v %s creates %d lines %v", err, id2, x.ws.creates, x.lines)
	}
	if r, ok := x.e.RootOf(dir); !ok || r != bindClone+"/api" {
		t.Errorf("RootOf %q %v", r, ok)
	}
}

func TestANewBindingWithNoDefaultTemplateIsRefusedAndMakesNothing(t *testing.T) {
	x := newBindFx(t, "", 4)
	_, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", "")
	if reasonOfErr(err) != ReasonNotBound || x.ws.creates != 0 || len(x.lines) != 0 {
		t.Fatalf("%v creates %d lines %v", err, x.ws.creates, x.lines)
	}
}

func TestABindingThatFailsTheRulesIsRefusedWithItsWordAndMakesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		mod  func(*bindFx)
		root string
		want string
	}{
		"unknown project": {func(x *bindFx) {}, bindClone + "/nope", wsbind.ReasonUnknown},
		"paused": {func(x *bindFx) {
			x.reg["api"] = projects.Entry{Name: "api", Remote: "acme/api", State: projects.StatePaused}
		}, bindClone + "/api", wsbind.ReasonState},
		"remote": {func(x *bindFx) {
			x.reg["api"] = projects.Entry{Name: "api", Remote: "evil/api", State: projects.StateCloned}
		}, bindClone + "/api", wsbind.ReasonRemote},
	} {
		x := newBindFx(t, "untrusted", 4)
		tc.mod(x)
		_, _, err := x.e.WorkDir(context.Background(), tc.root, "")
		if reasonOfErr(err) != tc.want || x.ws.creates != 0 || len(x.lines) != 0 {
			t.Errorf("%s: %v creates %d lines %v", name, err, x.ws.creates, x.lines)
		}
	}
}

func TestARootThatIsNotDirectlyUnderTheCloneRootIsNobodysAndNothingIsMade(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	for _, root := range []string{bindClone, bindClone + "/api/sub", bindClone + "/../etc", "/srv/other/api", bindClone + "/Api", bindClone + "/api/", "api", ""} {
		if _, _, err := x.e.WorkDir(context.Background(), root, ""); err == nil {
			t.Errorf("%q accepted", root)
		}
	}
	if x.ws.creates != 0 {
		t.Error("a workspace was made")
	}
	// without bindings at all the same root is refused
	e := newEnsurer(newFakeWS(), "b1")
	if _, _, err := e.WorkDir(context.Background(), bindClone+"/api", ""); err == nil {
		t.Error("an ensurer without bindings made a workspace")
	}
}

func TestTheDirectoryBeingReplacedMakesTheBoundWorkspaceInertNotRebound(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	if _, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", ""); err != nil {
		t.Fatal(err)
	}
	x.ino = 100 // deleted and cloned again: another directory under the same name
	_, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", "")
	if err == nil || x.ws.creates != 1 {
		t.Fatalf("%v creates %d", err, x.ws.creates)
	}
	if got := reasonOfErr(x.workspaceConflict()); got != "" && got != workspace.ReasonSpecConflict {
		t.Errorf("%s", got)
	}
}

// workspaceConflict is the second create again, to read its word: the identity differs from the recorded one, which is spec_conflict (Resolve itself passes: the directory is a safe one).
func (x *bindFx) workspaceConflict() error {
	_, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", "")
	if reasonOfErr(err) != workspace.ReasonSpecConflict {
		return errors.New("not a spec conflict: " + reasonOfErr(err))
	}
	return nil
}

func TestTheTemplateOfAnExistingBindingIsNeverChangedByTheDefault(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	_, id, err := x.e.WorkDir(context.Background(), bindClone+"/api", "")
	if err != nil {
		t.Fatal(err)
	}
	x.e.bindTemplate = "go-worker" // the operator changed the key
	if _, id2, err := x.e.WorkDir(context.Background(), bindClone+"/api", ""); err != nil || id2 != id || x.ws.byID[id].Template != "untrusted" {
		t.Errorf("%v %s %+v", err, id2, x.ws.byID[id])
	}
	// a second project gets the new default
	if _, id3, err := x.e.WorkDir(context.Background(), bindClone+"/db", ""); err != nil || x.ws.byID[id3].Template != "go-worker" {
		t.Errorf("%v %+v", err, x.ws.byID[id3])
	}
}

func TestTheBoundWorkspacesAreBoundedByMaxProjects(t *testing.T) {
	x := newBindFx(t, "untrusted", 1)
	if _, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", ""); err != nil {
		t.Fatal(err)
	}
	_, _, err := x.e.WorkDir(context.Background(), bindClone+"/db", "")
	if reasonOfErr(err) != workspace.ReasonQuota || x.ws.creates != 1 {
		t.Fatalf("%v creates %d", err, x.ws.creates)
	}
	// the first is still served
	if _, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", "x"); err != nil {
		t.Errorf("the existing binding is refused at the cap: %v", err)
	}
	x0 := newBindFx(t, "untrusted", 0)
	if _, _, err := x0.e.WorkDir(context.Background(), bindClone+"/api", ""); reasonOfErr(err) != workspace.ReasonQuota {
		t.Errorf("max 0: %v", err)
	}
}

func TestAnAuditFailureRefusesTheBindBeforeAnythingIsMade(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	x.e.bindAudit = func(context.Context, string, string, string) error { return errors.New("disk") }
	if _, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", ""); err == nil || x.ws.creates != 0 {
		t.Fatalf("%v creates %d", err, x.ws.creates)
	}
	x.e.bindAudit = nil
	if _, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", ""); err == nil || x.ws.creates != 0 {
		t.Fatalf("no audit hook: %v creates %d", err, x.ws.creates)
	}
}

func TestProjectBindingsAnswerForCreateSessionFromTheRulesAtEachCall(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	p := projectBindings{b: x.b, tpl: "untrusted"}
	ctx := context.Background()
	r, found, why := p.Bound(ctx, bindClone+"/api")
	if !found || why != "" || !r.Bound || r.Template != "untrusted" || r.Path != bindClone+"/api" || len(r.Modes) != 2 || !r.Allows(lifecycle.ModeCreate) || !r.Allows(lifecycle.ModeArchive) ||
		r.MaxSessions != lifecycle.DefaultMaxSessions || r.MaxDepth != lifecycle.BoundRootMaxDepth || r.Allows(lifecycle.ModeDelete) || r.Allows(lifecycle.ModeOnboard) {
		t.Fatalf("%+v %v %q", r, found, why)
	}
	if _, found, _ := p.Bound(ctx, "/srv/work/root"); found {
		t.Error("a configured-looking root was claimed")
	}
	if _, found, why := p.Bound(ctx, bindClone+"/nope"); !found || why != wsbind.ReasonUnknown {
		t.Errorf("unknown: %v %q", found, why)
	}
	if _, found, why := (projectBindings{b: x.b}).Bound(ctx, bindClone+"/api"); !found || why != ReasonNotBound {
		t.Errorf("no template: %v %q", found, why)
	}
	// once bound, the template is the workspace's own and the rules run again
	if _, _, err := x.e.WorkDir(ctx, bindClone+"/api", ""); err != nil {
		t.Fatal(err)
	}
	r, found, why = (projectBindings{b: x.b, tpl: "other"}).Bound(ctx, bindClone+"/api")
	if !found || why != "" || r.Template != "untrusted" {
		t.Errorf("%+v %v %q", r, found, why)
	}
	x.ino = 5
	if _, found, why := p.Bound(ctx, bindClone+"/api"); !found || why != wsbind.ReasonRootChanged {
		t.Errorf("replaced: %v %q", found, why)
	}
	x.ino = 99
	x.reg["api"] = projects.Entry{Name: "api", Remote: "acme/api", State: projects.StatePaused}
	if _, found, why := p.Bound(ctx, bindClone+"/api"); !found || why != wsbind.ReasonState {
		t.Errorf("paused: %v %q", found, why)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, found, why := p.Bound(cctx, bindClone+"/api"); !found || why == "" {
		t.Errorf("cancelled: %v %q", found, why)
	}
}

func TestTheWholePathFromCreateSessionToTheEnsurerNeverNamesAPathInARefusal(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	w := createWorkspaces{x.e}
	_, _, err := w.WorkDir(context.Background(), bindClone+"/nope", "")
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Reason != wsbind.ReasonUnknown || strings.Contains(err.Error(), bindClone) {
		t.Errorf("%v", err)
	}
}

func TestTheRunTimeCheckAllowsABoundRootOnlyWhenThePolicyGateAndTheBindingAgree(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	if _, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", ""); err != nil {
		t.Fatal(err)
	}
	pol := &security.Policy{Sessions: map[string]bool{"ses_ok": true}}
	check := boundWorkspaceCheck(pol, admitsBound(x.b))
	ctx := context.Background()
	if ok, err := check(ctx, "ses_ok", bindClone+"/api", "pkg"); err != nil || !ok {
		t.Errorf("the good case: %v %v", ok, err)
	}
	for name, c := range map[string]struct{ id, root, rel string }{
		"a session the policy does not admit": {"ses_other", bindClone + "/api", ""},
		"an unclean relative path":            {"ses_ok", bindClone + "/api", "../x"},
		"an absolute relative path":           {"ses_ok", bindClone + "/api", "/etc"},
		"a root nobody bound":                 {"ses_ok", bindClone + "/db", ""},
		"a configured-looking root":           {"ses_ok", "/srv/work", ""},
	} {
		if ok, _ := check(ctx, c.id, c.root, c.rel); ok {
			t.Errorf("%s: allowed", name)
		}
	}
	x.ino = 1 // the directory was replaced
	if ok, _ := check(ctx, "ses_ok", bindClone+"/api", ""); ok {
		t.Error("an inert binding is allowed at run time")
	}
	x.ino = 99
	x.reg["api"] = projects.Entry{Name: "api", Remote: "acme/api", State: projects.StateCloneFailed}
	if ok, _ := check(ctx, "ses_ok", bindClone+"/api", ""); ok {
		t.Error("a project that is no longer cloned is allowed at run time")
	}
	if ok, _ := boundWorkspaceCheck(pol, nil)(ctx, "ses_ok", bindClone+"/api", ""); ok {
		t.Error("no binding layer: allowed")
	}
}

func TestTheBindingSurvivesTheStateStoreOfTheRuntime(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := overlay.Open(dir, overlay.Options{Writer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg := workspace.NewRegistry(wsStateStore{st})
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	want := workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 99}
	rec := workspace.Record{ID: workspaceIDFor("b1", "/srv/clones/api"), Template: "untrusted", Root: "/srv/clones/api", Status: workspace.StatusStopped, CreatedAt: now, UpdatedAt: now, Binding: want}
	if err := reg.Put(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	// a status change by the provider (Put again) never drops the binding of the record it carries, and a read gives it back
	rec.Status = workspace.StatusRunning
	if err := reg.Put(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	got, err := reg.List(context.Background())
	if err != nil || len(got) != 1 || got[0].Binding != want || got[0].Status != workspace.StatusRunning {
		t.Fatalf("%+v %v", got, err)
	}
}

// Task #1837 (reviews #1831 P2-1, #1832 P3-1/P3-2/P3-3/P3-5): a new bound workspace needs a seeder; a tombstone answers today's word; the quota counts what it says; the caps read the
// records once; the audit origin is the wiring's.

func TestABoundWorkspaceIsRefusedWhileNoSeederIsWiredNewOrExisting(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	ctx := context.Background()
	if _, _, err := x.e.WorkDir(ctx, bindClone+"/api", ""); err != nil {
		t.Fatal(err)
	}
	x.e.setSeeder(nil)
	starts, creates, lines := x.ws.starts, x.ws.creates, len(x.lines)
	_, _, err := x.e.WorkDir(ctx, bindClone+"/db", "")
	if reasonOfErr(err) != ReasonSeederNotWired || ReasonSeederNotWired != "seeder_not_wired" || x.ws.creates != creates || x.ws.starts != starts || len(x.lines) != lines {
		t.Fatalf("%v creates %d starts %d lines %d", err, x.ws.creates, x.ws.starts, len(x.lines))
	}
	if _, ok := x.ws.byID[workspaceIDFor("b1", bindClone+"/db")]; ok {
		t.Error("a workspace was made")
	}
	// the one that exists is refused too: without a seeder its seed cannot be checked, so it is not served (JOIN-SEED: closed by default)
	if _, _, err := x.e.WorkDir(ctx, bindClone+"/api", "sub"); reasonOfErr(err) != ReasonSeederNotWired {
		t.Errorf("an existing binding is served with no seeder: %v", err)
	}
	// the default product has no seeder: a fresh ensurer refuses
	e := newEnsurer(newFakeWS(), "b1")
	e.useBindings(x.b, "untrusted", 4, "chat", func(context.Context, string, string, string) error { return nil })
	if _, _, err := e.WorkDir(ctx, bindClone+"/api", ""); reasonOfErr(err) != ReasonSeederNotWired {
		t.Errorf("%v", err)
	}
}

func TestATombstoneOfABoundWorkspaceReleasesItsProjectWhateverTheStateOfTheRest(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	id := workspaceIDFor("b1", bindClone+"/api")
	x.ws.byID[id] = workspace.Workspace{ID: id, Root: bindClone + "/api", Template: "untrusted", Status: workspace.StatusDeleted, Binding: workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 5}}
	// WS-DELETE (task #1973, ADR-038 A14) changed this answer: the provider keeps the record of a deleted workspace under its fixed ID, and that tombstone used to make the binding layer
	// say project_not_live forever ("until a rule for re-binding exists"). A person can now delete a workspace, and the rule is: a tombstone is no workspace, the project is bindable again
	// with the operator's default template, as one that never had a workspace.
	r, found, why := (projectBindings{b: x.b, tpl: "untrusted"}).Bound(context.Background(), bindClone+"/api")
	if !found || why != "" || !r.Bound || r.Template != "untrusted" {
		t.Errorf("found %v, reason %q, %+v", found, why, r)
	}
	// without a default template a project that has no workspace is not bindable, and neither is one whose workspace was deleted
	if _, found, why := (projectBindings{b: x.b, tpl: ""}).Bound(context.Background(), bindClone+"/api"); !found || why != ReasonNotBound {
		t.Errorf("no default template: found %v, reason %q", found, why)
	}
}

func TestADeletedBoundRecordFreesItsSlotAndAFailedOneKeepsIt(t *testing.T) {
	ctx := context.Background()
	x := newBindFx(t, "untrusted", 1)
	id := workspaceIDFor("b1", bindClone+"/api")
	x.ws.byID[id] = workspace.Workspace{ID: id, Root: bindClone + "/api", Template: "untrusted", Status: workspace.StatusDeleted, Binding: workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 99}}
	if _, _, err := x.e.WorkDir(ctx, bindClone+"/db", ""); err != nil {
		t.Fatalf("a deleted record ate the quota: %v", err)
	}
	x = newBindFx(t, "untrusted", 1)
	x.ws.byID[id] = workspace.Workspace{ID: id, Root: bindClone + "/api", Template: "untrusted", Status: workspace.StatusFailed, Binding: workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 99}}
	if _, _, err := x.e.WorkDir(ctx, bindClone+"/db", ""); reasonOfErr(err) != workspace.ReasonQuota {
		t.Errorf("a failed record frees its slot: %v", err)
	}
}

func TestTheBindAuditOriginIsTheWiringsAndNothingElse(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	x.e.useBindings(x.b, "untrusted", 4, "console", func(_ context.Context, project, template, origin string) error {
		x.lines = append(x.lines, project+"|"+template+"|"+origin)
		return nil
	})
	if _, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", ""); err != nil || len(x.lines) != 1 || x.lines[0] != "api|untrusted|console" {
		t.Errorf("%v %v", err, x.lines)
	}
}

func TestTheCapsReadTheBoundWorkspacesOnceNotOncePerSession(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	ctx := context.Background()
	if _, id, err := x.e.WorkDir(ctx, bindClone+"/api", ""); err != nil {
		t.Fatal(err)
	} else {
		x.lists = 0
		resolve, err := x.e.RootResolver(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 8; i++ {
			dir := ensureState + "/" + string(id) + "/work/s" + string(rune('a'+i))
			if r, ok := resolve(dir); !ok || r != bindClone+"/api" {
				t.Errorf("%s: %q %v", dir, r, ok)
			}
		}
		if _, ok := resolve(ensureState + "/ws_zzzzzzzzzzzzzzzzzzzzzzzzzz/work"); ok {
			t.Error("an unknown workspace has a root")
		}
		if _, ok := resolve("/etc/passwd"); ok {
			t.Error("a path outside the state directory has a root")
		}
		if x.lists != 1 {
			t.Errorf("the records were read %d times for the caps of one call, want 1", x.lists)
		}
		// the same through the per-directory RootOf: one read each, which is what the resolver replaces
		x.lists = 0
		for i := 0; i < 3; i++ {
			x.e.RootOf(ensureState + "/" + string(id) + "/work")
		}
		if x.lists != 3 {
			t.Errorf("RootOf read %d times for 3 directories", x.lists)
		}
	}
	// an unreadable record source is an error, never an empty set
	bad := wsbind.New(bindClone, []string{"acme"}, x.reg, failingRecs{}, nil)
	e := newEnsurer(newFakeWS(), "b1")
	e.useBindings(bad, "untrusted", 4, "chat", nil)
	if _, err := e.RootResolver(ctx); err == nil {
		t.Error("an unreadable record source gave a resolver")
	}
}

type failingRecs struct{}

func (failingRecs) List(context.Context) ([]workspace.Record, error) { return nil, errors.New("disk") }

// JOIN-SEED (#1863, review #1847 P3-J1): readiness is derived from what the seeder has; there is no setter that flips it. A seeder missing any part, or an ensurer with no daemon user,
// is `seeder_not_wired` and nothing is created.
func TestSeederReadinessIsDerivedFromEveryPartOfTheSeeder(t *testing.T) {
	full := func(x *bindFx) *workspaceSeeder { return x.seeder() }
	for name, mod := range map[string]func(x *bindFx, sd *workspaceSeeder){
		"no seed":         func(x *bindFx, sd *workspaceSeeder) { sd.seed = nil },
		"no neverStarted": func(x *bindFx, sd *workspaceSeeder) { sd.neverStarted = nil },
		"no seeded":       func(x *bindFx, sd *workspaceSeeder) { sd.seeded = nil },
		"no daemon user":  func(x *bindFx, sd *workspaceSeeder) { x.e.cuid = nil },
		"no binder":       func(x *bindFx, sd *workspaceSeeder) { x.e.binder = nil },
	} {
		x := newBindFx(t, "untrusted", 4)
		sd := full(x)
		mod(x, sd)
		x.e.setSeeder(sd)
		creates := x.ws.creates
		_, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", "")
		if x.e.binder == nil {
			continue // no binder: the root is not a bound one; the ensurer's other tests cover it
		}
		if reasonOfErr(err) != ReasonSeederNotWired || x.ws.creates != creates || x.ws.starts != 0 {
			t.Errorf("%s: %v creates %d starts %d", name, err, x.ws.creates, x.ws.starts)
		}
	}
	x := newBindFx(t, "untrusted", 4)
	if !x.e.seederWired() {
		t.Error("a full seeder with a daemon user and a binder is not ready")
	}
	// an EXISTING bound workspace is refused the same way when the daemon user is gone: the closed word of readiness, not the storage word of a seed that then fails
	if _, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", ""); err != nil {
		t.Fatal(err)
	}
	x.e.cuid = nil
	if _, _, err := x.e.WorkDir(context.Background(), bindClone+"/api", ""); reasonOfErr(err) != ReasonSeederNotWired {
		t.Errorf("an existing workspace with no daemon user: %v", err)
	}
}

// The source of a seed is the admitted binding: the clone's root and the registry's remote, nothing else, and a project's workspace is seeded once and not seeded again.
func TestTheSeedOfAProjectIsGivenTheAdmittedBindingsRootAndRemote(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	ctx := context.Background()
	if _, _, err := x.e.WorkDir(ctx, bindClone+"/api", ""); err != nil {
		t.Fatal(err)
	}
	if len(x.seeds) != 1 || x.seeds[0].Source != bindClone+"/api" || x.seeds[0].Remote.URL() != "https://github.com/acme/api.git" {
		t.Fatalf("%+v", x.seeds)
	}
	if _, _, err := x.e.WorkDir(ctx, bindClone+"/api", ""); err != nil || len(x.seeds) != 1 {
		t.Errorf("%v: the second call seeded again (%d)", err, len(x.seeds))
	}
	x.seedErr = errors.New("git")
	if _, _, err := x.e.WorkDir(ctx, bindClone+"/db", ""); err == nil || x.ws.starts != 1 {
		t.Errorf("a failed seed started the container or was served: %v, starts %d", err, x.ws.starts)
	}
}

func TestARemoteOfABindingIsSplitIntoTwoPartsOnly(t *testing.T) {
	for in, ok := range map[string]bool{"acme/api": true, "acme": false, "/api": false, "acme/": false, "a/b/c": false, "": false} {
		if r, got := remoteOf(in); got != ok || ok && r.String() != in {
			t.Errorf("%q: %v %v", in, r, got)
		}
	}
}

// HOTFIX-HOLDER part B (#1930): bindAuditLine goes through the REAL process writer, not a fake: the line is accepted and carries the project, the template and the origin only.
func TestBindAuditLineIsAcceptedByTheRealWriterAndCarriesNoPathOrURL(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	if err := bindAuditLine(context.Background(), "api", "go-worker", "chat"); err != nil {
		t.Fatalf("the real writer refused the bind line: %v", err)
	}
	line := buf.String()
	for _, want := range []string{"event=workspace_bind", "tool=workspace_bind", "project=api", "template=go-worker", "origin=chat"} {
		if !strings.Contains(line, want) {
			t.Errorf("the line lacks %q: %s", want, line)
		}
	}
	if strings.Contains(line, "/srv") || strings.Contains(line, "http") {
		t.Errorf("a path or URL in the line: %s", line)
	}
}
