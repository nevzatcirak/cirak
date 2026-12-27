package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/audit"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// WIRE-1f (task #1588): the lifecycle manager of the running Bridge, tested with a fake clock and fakes of the daemon side (the manager's own behaviour is wslife's tests).

type lifeStore struct {
	mu   sync.Mutex
	recs map[workspace.ID]workspace.Record
}

func (s *lifeStore) Records(context.Context) ([]workspace.Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []workspace.Record
	for _, r := range s.recs {
		out = append(out, r)
	}
	return out, nil
}
func (s *lifeStore) Put(_ context.Context, r workspace.Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recs[r.ID] = r
	return nil
}
func (s *lifeStore) Remove(context.Context, workspace.ID) error { return nil }

type lifeDaemon struct {
	mu       sync.Mutex
	st       map[workspace.ID]workspace.Status
	humans   int
	reliable bool
	events   []string
	healthy  bool
	onStop   func() // called at each stop, before the status changes (without d.mu)
	// startWaits makes Start wait for its context to end (a start that takes as long as the daemon does) and fail with it
	startWaits bool
	ctxSeen    chan struct{} // closed when a waiting Start has begun
	startEnded chan struct{} // closed when a waiting Start has returned
	statuses   int           // the daemon was asked for a workspace's status this many times
}

func (d *lifeDaemon) Start(ctx context.Context, id workspace.ID) error {
	if d.startWaits {
		close(d.ctxSeen)
		<-ctx.Done()
		close(d.startEnded)
		return ctx.Err()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, "start")
	d.st[id] = workspace.StatusRunning
	return nil
}

// ClearCache is the provider's clear of a stopped workspace's cache (WS-CLEAN-2): it is in the log as "clear", and refused (busy) while the workspace runs.
func (d *lifeDaemon) Remove(context.Context, workspace.ID) error { return nil }
func (d *lifeDaemon) ClearCache(_ context.Context, id workspace.ID) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.st[id] == workspace.StatusRunning {
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}
	}
	d.events = append(d.events, "clear")
	return nil
}

func (d *lifeDaemon) Stop(_ context.Context, id workspace.ID) error {
	if d.onStop != nil {
		d.onStop()
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.events = append(d.events, "stop")
	d.st[id] = workspace.StatusStopped
	return nil
}
func (d *lifeDaemon) Status(_ context.Context, id workspace.ID) (workspace.Status, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.statuses++
	return d.st[id], nil
}
func (d *lifeDaemon) Attached(context.Context, workspace.ID) (int, bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.healthy {
		return 0, false, errors.New("daemon does not answer")
	}
	return d.humans, d.reliable, nil
}
func (d *lifeDaemon) log() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.events...)
}

type lifeAudit struct {
	mu    sync.Mutex
	lines []string
	fail  bool
}

func (a *lifeAudit) Line(_ context.Context, phase string, l wslife.Line) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fail {
		return errors.New("journal")
	}
	if _, err := audit.CheckForTesting(phase, auditFields(phase, l)); err != nil {
		return err // every line must be one the real writer accepts
	}
	a.lines = append(a.lines, phase+":"+l.Transition+":"+l.Reason+":"+l.Outcome)
	return nil
}
func (a *lifeAudit) all() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.lines...)
}

type lifeChild struct {
	exit     runner.Exit
	waited   bool
	signals  []runner.Signal
	signalMu sync.Mutex
}

func (c *lifeChild) Stdout() io.Reader              { return strings.NewReader("") }
func (c *lifeChild) WriteStdin([]byte) (int, error) { return 0, nil }
func (c *lifeChild) CloseStdin() error              { return nil }
func (c *lifeChild) Signal(sg runner.Signal) error {
	c.signalMu.Lock()
	defer c.signalMu.Unlock()
	c.signals = append(c.signals, sg)
	return nil
}
func (c *lifeChild) Wait() runner.Exit {
	c.signalMu.Lock()
	defer c.signalMu.Unlock()
	c.waited = true
	return c.exit
}
func (c *lifeChild) GroupEmpty() (bool, error) { return true, nil }
func (c *lifeChild) Pid() int                  { return 0 }
func (c *lifeChild) Stderr() []byte            { return nil }

type lifeInner struct {
	mu     sync.Mutex
	starts int
	order  *lifeDaemon
	child  *lifeChild
	err    error  // returned with the child (nil child and err: a plain refusal)
	check  func() // called at each start, before the child is returned
}

func (s *lifeInner) Start(runner.Spec) (runner.Child, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts++
	if s.check != nil {
		s.check()
	}
	if s.order != nil {
		s.order.mu.Lock()
		s.order.events = append(s.order.events, "child")
		s.order.mu.Unlock()
	}
	if s.child == nil {
		return nil, s.err // never a typed nil in the interface
	}
	return s.child, s.err
}

type lifeRig struct {
	d     *lifeDaemon
	st    *lifeStore
	aud   *lifeAudit
	life  *workspaceLife
	sp    runner.Spawner
	inner *lifeInner
	host  *lifeInner
	id    workspace.ID
	state string
	now   time.Time
	mu    sync.Mutex
}

func (r *lifeRig) clock() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now }
func (r *lifeRig) advance(d time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.now = r.now.Add(d)
}

func newLifeRig(t *testing.T, status workspace.Status) *lifeRig {
	t.Helper()
	id := workspaceIDFor("b1", "/srv/go")
	r := &lifeRig{id: id, state: "/var/state", now: time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)}
	r.d = &lifeDaemon{st: map[workspace.ID]workspace.Status{id: status}, reliable: true, healthy: true}
	r.st = &lifeStore{recs: map[workspace.ID]workspace.Record{id: {ID: id, Template: "go-worker", Root: "/srv/go", Status: status, CreatedAt: r.now, UpdatedAt: r.now}}}
	r.aud = &lifeAudit{}
	r.inner = &lifeInner{order: r.d, child: &lifeChild{}}
	r.host = &lifeInner{child: &lifeChild{}}
	r.life = newWorkspaceLife(lifeDeps{provider: r.d, records: workspace.NewRegistry(r.st), audit: r.aud, now: r.clock, healthWait: 20 * time.Millisecond, healthEvery: 5 * time.Millisecond})
	router := newWorkspaceRouter(r.state, r.host, func(workspace.ID) (runner.Spawner, error) { return r.inner, nil })
	r.sp = r.life.wrap(router)
	t.Cleanup(r.life.Close)
	return r
}

func (r *lifeRig) spec() runner.Spec { return runner.Spec{Dir: r.state + "/" + string(r.id) + "/work"} }

func TestARunInAStoppedWorkspaceStartsItFirstAndIsAuditedOnce(t *testing.T) {
	r := newLifeRig(t, workspace.StatusStopped)
	if _, err := r.sp.Start(r.spec()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.d.log(), ","); got != "start,child" {
		t.Errorf("the workspace is started and checked before the child exists: %s", got)
	}
	want := []string{"attempt:start:autostart:", "result:start:autostart:done"}
	if got := r.aud.all(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("audit lines %v, want %v", got, want)
	}
}

func TestARunInARunningWorkspaceIsNotRestartedAndWritesNoLine(t *testing.T) {
	r := newLifeRig(t, workspace.StatusRunning)
	if _, err := r.sp.Start(r.spec()); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.d.log(), ","); got != "child" {
		t.Errorf("events %s", got)
	}
	if n := len(r.aud.all()); n != 0 {
		t.Errorf("a running workspace needs no transition: %v", r.aud.all())
	}
}

func TestAWorkspaceThatIsNotHealthyGetsNoRunAndItsRecordSaysFailed(t *testing.T) {
	r := newLifeRig(t, workspace.StatusStopped)
	r.d.healthy = false
	if _, err := r.sp.Start(r.spec()); err == nil {
		t.Fatal("a workspace whose health never passes must refuse the run")
	}
	if r.inner.starts != 0 {
		t.Error("a child was started in a workspace nobody could check")
	}
	rec, _ := workspace.NewRegistry(r.st).Get(context.Background(), r.id)
	if rec.Status != workspace.StatusFailed {
		t.Errorf("record %v: the health failure is the workspace's state in the console", rec.Status)
	}
	if got := strings.Join(r.aud.all(), "|"); !strings.Contains(got, "result:start:") || !strings.Contains(got, ":failed") {
		t.Errorf("the failed start has its outcome line: %s", got)
	}
}

func TestAnIdleWorkspaceIsStoppedAfterTheIdleLimitAndNotBefore(t *testing.T) {
	r := newLifeRig(t, workspace.StatusRunning)
	c, err := r.sp.Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	c.Wait()
	ctx := context.Background()
	r.advance(59 * time.Minute)
	if err := r.life.mgr.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.d.Status(ctx, r.id); s != workspace.StatusRunning {
		t.Fatal("stopped before idle_stop_minutes")
	}
	r.advance(2 * time.Minute)
	if err := r.life.mgr.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.d.Status(ctx, r.id); s != workspace.StatusStopped {
		t.Fatal("not stopped after idle_stop_minutes")
	}
	if got := r.aud.all(); len(got) != 2 || got[0] != "attempt:stop:idle_stop:" || got[1] != "result:stop:idle_stop:done" {
		t.Errorf("one audit pair per stop: %v", got)
	}
}

func TestAWorkspaceIsNeverIdleWhileARunLivesOrItsEndIsUnknown(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		prep func(r *lifeRig)
	}{
		{"a run that has not ended", func(r *lifeRig) {
			if _, err := r.sp.Start(r.spec()); err != nil {
				t.Fatal(err)
			}
		}},
		{"a run whose exit status is unknown", func(r *lifeRig) {
			r.inner.child.exit = runner.Exit{Unknown: true}
			c, err := r.sp.Start(r.spec())
			if err != nil {
				t.Fatal(err)
			}
			c.Wait()
		}},
		{"an attached human", func(r *lifeRig) { r.d.humans = 1 }},
		{"a daemon that cannot count humans", func(r *lifeRig) { r.d.reliable = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newLifeRig(t, workspace.StatusRunning)
			tc.prep(r)
			r.advance(48 * time.Hour)
			_ = r.life.mgr.Tick(ctx)
			if s, _ := r.d.Status(ctx, r.id); s != workspace.StatusRunning {
				t.Errorf("%s: the workspace was stopped", tc.name)
			}
		})
	}
}

func TestAnAuditLineThatCannotBeWrittenStopsNothing(t *testing.T) {
	r := newLifeRig(t, workspace.StatusRunning)
	r.aud.fail = true
	r.advance(48 * time.Hour)
	_ = r.life.mgr.Tick(context.Background())
	if s, _ := r.d.Status(context.Background(), r.id); s != workspace.StatusRunning {
		t.Error("a transition ran without its intent line")
	}
}

func TestARunOutsideTheStateDirectoryNeverTouchesTheManager(t *testing.T) {
	r := newLifeRig(t, workspace.StatusStopped)
	if _, err := r.sp.Start(runner.Spec{Dir: "/srv/go"}); err != nil {
		t.Fatal(err)
	}
	if r.host.starts != 1 || r.inner.starts != 0 || len(r.d.log()) != 0 || len(r.aud.all()) != 0 {
		t.Errorf("host %d workspace %d events %v lines %v", r.host.starts, r.inner.starts, r.d.log(), r.aud.all())
	}
	if _, err := r.sp.Start(runner.Spec{Dir: r.state + "/" + string(r.id) + "/claude"}); err == nil {
		t.Error("a path inside the state directory that is not a work directory is still refused")
	}
}

func TestNothingIsExportedArchivedOrDeletedByTheBridgesManager(t *testing.T) {
	r := newLifeRig(t, workspace.StatusStopped)
	r.advance(400 * 24 * time.Hour)
	_ = r.life.mgr.Tick(context.Background())
	if len(r.aud.all()) != 0 || len(r.d.log()) != 0 {
		t.Errorf("a long-stopped workspace is left as it is (dormancy and delete are off): %v %v", r.aud.all(), r.d.log())
	}
}

func TestTheAuditLineShapesAreOnesTheWriterAccepts(t *testing.T) {
	id := workspaceIDFor("b1", "/srv/go")
	for _, tc := range []struct {
		phase string
		l     wslife.Line
	}{
		{wslife.PhaseAttempt, wslife.Line{Transition: "stop", Reason: "idle_stop", Workspace: id}},
		{wslife.PhaseResult, wslife.Line{Transition: "stop", Outcome: "done", Reason: "idle_stop", Workspace: id}},
		{wslife.PhaseResult, wslife.Line{Transition: "start", Outcome: "failed", Reason: "health_failed_compute_up", Workspace: id}},
		{wslife.PhaseRefused, wslife.Line{Transition: "start", Outcome: "refused", Reason: "start_cap", Workspace: id}},
		{wslife.PhaseAttempt, wslife.Line{Transition: "clear_cache", Reason: "clear_manual", Workspace: id}},
		{wslife.PhaseResult, wslife.Line{Transition: "clear_cache", Outcome: "done", Reason: "clear_manual", Workspace: id}},
		{wslife.PhaseResult, wslife.Line{Transition: "clear_cache", Outcome: "failed", Reason: "clear_failed", Workspace: id}},
	} {
		if _, err := audit.CheckForTesting(tc.phase, auditFields(tc.phase, tc.l)); err != nil {
			t.Errorf("%s %+v: %v", tc.phase, tc.l, err)
		}
	}
}

func TestTheBridgeStartsAndStopsTheLifecycleAndWrapsTheSpawner(t *testing.T) {
	main := readSource(t, "main.go")
	if !strings.Contains(main, "wsrt.StartLifecycle()") {
		t.Error("main.go does not start the lifecycle manager")
	}
	rt := readSource(t, "workspaceruntime.go")
	for _, want := range []string{"r.life.wrap(router)", "r.life.Close()", "newWorkspaceLife(lifeDeps{"} {
		if !strings.Contains(rt, want) {
			t.Errorf("workspaceruntime.go lacks %q", want)
		}
	}
	for _, bad := range []string{"Source:", "Sessions:", "Deleter:"} {
		if strings.Contains(readSource(t, "workspacelife.go"), bad) {
			t.Errorf("workspacelife.go gives the manager %s: dormancy and delete stay off (D67 Q2)", bad)
		}
	}
}

func TestTheLifecycleLoopTicksAndCloseStopsIt(t *testing.T) {
	r := newLifeRig(t, workspace.StatusRunning)
	r.advance(48 * time.Hour)
	r.life.start(5 * time.Millisecond)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s, _ := r.d.Status(context.Background(), r.id); s == workspace.StatusStopped {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if s, _ := r.d.Status(context.Background(), r.id); s != workspace.StatusStopped {
		t.Fatal("the loop never stopped an idle workspace")
	}
	r.life.Close()
	r.life.Close() // twice is safe
	var nilLife *workspaceLife
	nilLife.Close()
}

func TestTheHealthCheckNeedsARunningContainerAndAnAnsweringDaemon(t *testing.T) {
	ctx := context.Background()
	r := newLifeRig(t, workspace.StatusRunning)
	h := healthOf(r.d)
	if err := h(ctx, r.id); err != nil {
		t.Fatalf("a running container whose daemon answers: %v", err)
	}
	r.d.st[r.id] = workspace.StatusStopped
	if h(ctx, r.id) == nil {
		t.Error("a stopped container passed")
	}
	r.d.st[r.id] = workspace.StatusRunning
	r.d.healthy = false
	if h(ctx, r.id) == nil {
		t.Error("a daemon that cannot list the exec instances passed")
	}
}

func TestAChildThatIsWaitedForTwiceEndsItsEvidenceOnce(t *testing.T) {
	r := newLifeRig(t, workspace.StatusRunning)
	c, err := r.sp.Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := r.life.act.Activity(context.Background(), r.id); a.Running != 1 || a.Submitting != 0 {
		t.Fatalf("a live run is one running, nothing submitting: %+v", a)
	}
	c.Wait()
	c.Wait()
	if a, _ := r.life.act.Activity(context.Background(), r.id); a.Running != 0 || a.Unknown != 0 || a.GuardHeld {
		t.Errorf("after the end: %+v", a)
	}
}

func TestAfterCloseTheLoopTicksNoMore(t *testing.T) {
	r := newLifeRig(t, workspace.StatusRunning)
	r.advance(48 * time.Hour)
	r.life.start(5 * time.Millisecond)
	r.life.Close()
	time.Sleep(60 * time.Millisecond)
	if s, _ := r.d.Status(context.Background(), r.id); s != workspace.StatusRunning {
		t.Error("the loop stopped a workspace after Close")
	}
}

// #1636 P3-1: every refused start (the inner spawner's refusal, a failed health check, the start cap) gives back the submitting count, so one refused autostart does not keep the
// workspace busy, and so never idle-stopped, until the Bridge restarts.
func TestARefusedStartGivesBackTheSubmittingCount(t *testing.T) {
	ctx := context.Background()
	for name, setup := range map[string]func(r *lifeRig){
		"inner refusal": func(r *lifeRig) { r.inner.child, r.inner.err = nil, errors.New("refused") },
		"no child":      func(r *lifeRig) { r.inner.child = nil },
		"health":        func(r *lifeRig) { r.d.healthy = false; r.d.st[r.id] = workspace.StatusStopped },
	} {
		r := newLifeRig(t, workspace.StatusRunning)
		setup(r)
		if _, err := r.sp.Start(r.spec()); err == nil {
			t.Fatalf("%s: the start was not refused", name)
		}
		if a, err := r.life.act.Activity(ctx, r.id); err != nil || a.Submitting != 0 || a.Running != 0 || a.Unknown != 0 {
			t.Errorf("%s: activity after a refused start %+v (%v), want none", name, a, err)
		}
	}
}

// #1635 F1: an inner spawner that returns a child together with an error has started something the runner will never reap; the workspace stays busy (its end is unknown) and is
// never idle-stopped under it, and the child is asked to stop.
func TestAChildReturnedWithAnErrorKeepsTheWorkspaceBusy(t *testing.T) {
	ctx := context.Background()
	r := newLifeRig(t, workspace.StatusRunning)
	r.inner.err = errors.New("started, then failed")
	var logs bytes.Buffer
	prev := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(prev) })
	if c, err := r.sp.Start(r.spec()); err == nil || c != nil {
		t.Fatalf("child %v err %v, want the error and no child", c, err)
	}
	// #1710 P3-2: the operator learns why the workspace is never idle-stopped (one line, the workspace's ID only)
	if l := logs.String(); !strings.Contains(l, string(r.id)) || !strings.Contains(l, "never idle-stopped") || strings.Count(l, "\n") != 1 {
		t.Errorf("log %q, want one line that names the workspace held by a child nobody reaps", l)
	}
	a, _ := r.life.act.Activity(ctx, r.id)
	if a.Submitting != 0 || a.Unknown != 1 || !a.GuardHeld {
		t.Errorf("activity %+v, want one unknown run that holds the workspace", a)
	}
	r.inner.child.signalMu.Lock()
	sigs := append([]runner.Signal(nil), r.inner.child.signals...)
	r.inner.child.signalMu.Unlock()
	if len(sigs) != 1 || sigs[0] != runner.SigTerm {
		t.Errorf("signals %v, want one SigTerm", sigs)
	}
	r.advance(3 * time.Hour)
	if err := r.life.mgr.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.d.Status(ctx, r.id); s != workspace.StatusRunning {
		t.Error("the workspace was idle-stopped under a child nobody reaps")
	}
}

// #1635 F6 (task #1694): idle ticks racing with runs. The manager's per-workspace lock serializes them: no child is ever started in a workspace that is not running, and a run in
// flight (submitting or running) is never stopped under it. Run with -race as well.
func TestIdleTicksRacingWithRunsNeverSendToAStoppedWorkspace(t *testing.T) {
	ctx := context.Background()
	r := newLifeRig(t, workspace.StatusRunning)
	var bad, live atomic.Int32
	r.inner.check = func() {
		if s, _ := r.d.Status(ctx, r.id); s != workspace.StatusRunning {
			bad.Add(1)
		}
		live.Add(1) // inside Prompt's send, under the manager's lock: this child exists from here until its run is asked to end
	}
	// At a stop no child may exist and none may be counted running. Submitting is NOT asserted here (#1710 P2-1): lifeSpawner.Start counts a run as submitting before it waits
	// for the manager's lock, so a stop sees the runs that queue behind it; none of them has sent anything, and each starts the workspace again before it sends. A child that
	// exists keeps the evidence busy (submitting, then running, until it ends), so live > 0 at a stop is a stop under a run in flight.
	r.d.onStop = func() {
		if a, _ := r.life.act.Activity(ctx, r.id); a.Running > 0 || live.Load() > 0 {
			bad.Add(1)
		}
	}
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			r.advance(11 * time.Minute)
			_ = r.life.mgr.Tick(ctx)
		}
	}()
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				c, err := r.sp.Start(r.spec())
				if err != nil {
					time.Sleep(time.Millisecond)
					continue // a start refused by the start cap is fine; what matters is what was sent
				}
				live.Add(-1) // before Wait: until Wait returns the run is still counted running, so a stop cannot fall between the two
				c.Wait()
				time.Sleep(2 * time.Millisecond) // gaps in which the ticks find the workspace idle and stop it
			}
		}()
	}
	time.Sleep(200 * time.Millisecond)
	close(stop)
	wg.Wait()
	if n := bad.Load(); n != 0 {
		t.Errorf("%d children started in a workspace that was not running, or stops of a workspace with a run in flight", n)
	}
	if ev := strings.Join(r.d.log(), ","); !strings.Contains(ev, "stop") || !strings.Contains(ev, "start") {
		t.Errorf("the race never stopped and restarted the workspace (no test): %.200s", ev)
	}
	if a, _ := r.life.act.Activity(ctx, r.id); a.Submitting != 0 || a.Running != 0 {
		t.Errorf("activity after every run ended %+v", a)
	}
}

// D122: a work run that ended as proven with processes left behind keeps its workspace up for the longer idle time (never for ever), a later run that left nothing does not
// lower that (it never saw the earlier run's leftovers), and the stop of the workspace forgets them.
func TestAWorkRunsLeftoverLengthensTheIdleTimeUntilTheWorkspaceIsStopped(t *testing.T) {
	ctx := context.Background()
	r := newLifeRig(t, workspace.StatusRunning)
	r.inner.child.exit = runner.Exit{Left: 2}
	c, err := r.sp.Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	c.Wait()
	if a, _ := r.life.act.Activity(ctx, r.id); a.Left != 2 || a.GuardHeld || a.Running != 0 || a.Unknown != 0 {
		t.Fatalf("a run that left two processes and ended as proven: %+v", a)
	}
	r.inner.child = &lifeChild{} // a later run that leaves nothing of its own
	c2, err := r.sp.Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	c2.Wait()
	if a, _ := r.life.act.Activity(ctx, r.id); a.Left != 2 {
		t.Fatalf("a later run lowered what the workspace still holds: %+v", a)
	}
	r.advance(3 * time.Hour)
	if err := r.life.mgr.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.d.Status(ctx, r.id); s != workspace.StatusRunning {
		t.Fatal("a workspace with a leftover was stopped at the ordinary idle time")
	}
	r.advance(2 * time.Hour)
	if err := r.life.mgr.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	if s, _ := r.d.Status(ctx, r.id); s != workspace.StatusStopped {
		t.Fatal("a leftover kept the workspace up for ever")
	}
	if a, _ := r.life.act.Activity(ctx, r.id); a.Left != 0 {
		t.Fatalf("the stop did not forget what was left: %+v", a)
	}
}

// An unknown end is never a count: the guard stays held and the workspace busy, as before.
func TestAnUnknownEndNeverCountsALeftover(t *testing.T) {
	r := newLifeRig(t, workspace.StatusRunning)
	r.inner.child.exit = runner.Exit{Unknown: true, Left: 5}
	c, err := r.sp.Start(r.spec())
	if err != nil {
		t.Fatal(err)
	}
	c.Wait()
	if a, _ := r.life.act.Activity(context.Background(), r.id); a.Left != 0 || !a.GuardHeld {
		t.Fatalf("%+v", a)
	}
}

// WS-CLEAN-2 (ADR-038 A12 section 4): the Bridge's manager is built WITH the provider's clear (slice 1 left it nil, so every ClearCache was "unavailable"). A stopped workspace is
// cleared under the manager's lock with an attempt and an outcome line; a running one is refused by the provider and the outcome line says clear_failed.
func TestTheBridgesManagerClearsAStoppedWorkspacesCacheThroughTheProvider(t *testing.T) {
	r := newLifeRig(t, workspace.StatusStopped)
	if err := r.life.mgr.ClearCache(context.Background(), r.id); err != nil {
		t.Fatalf("ClearCache of a stopped workspace: %v", err)
	}
	if got := strings.Join(r.d.log(), ","); got != "clear" {
		t.Errorf("the provider was asked %q", got)
	}
	r = newLifeRig(t, workspace.StatusRunning)
	var we *workspace.Error
	if err := r.life.mgr.ClearCache(context.Background(), r.id); !errors.As(err, &we) || we.Reason != workspace.ReasonBusy {
		t.Fatalf("ClearCache of a running workspace: %v", err)
	}
	var _ wslife.CacheClearer = (*docker.Provider)(nil)
}

// START-23 (task #2099): the runner preflights a run BEFORE it asks the spawner to start it, and the provider's own check refuses a workspace that is not running (its proxy is stopped with
// it): a message to the session of a stopped workspace was refused ("the wrapper failed validation") and the autostart of Start never ran. The preflight now runs inside the autostart.
func preflightRig(t *testing.T, status workspace.Status) *lifeRig {
	t.Helper()
	r := newLifeRig(t, status)
	router := newWorkspaceRouter(r.state, r.host, func(id workspace.ID) (runner.Spawner, error) {
		r.d.mu.Lock()
		st := r.d.st[id]
		r.d.events = append(r.d.events, "check")
		r.d.mu.Unlock()
		if st != workspace.StatusRunning { // the provider's spawner: its proxy and its container must be running
			return nil, &workspace.Error{Code: workspace.CodeUpstream, Reason: "unavailable"}
		}
		return r.inner, nil
	})
	r.sp = r.life.wrap(router)
	return r
}

// START-23-2 (task #2109, reviews #2103 P3-2 and #2104 P2-1): the preflight of a run in a STOPPED workspace starts nothing and waits for nothing (the MCP call that sent the prompt
// must answer at once); the start is the one of Start, in the background of the run, under the manager's lock, cap, guard, health check and audit line.
func TestThePreflightOfARunInAStoppedWorkspaceStartsNothingAndAnswersAtOnce(t *testing.T) {
	r := preflightRig(t, workspace.StatusStopped)
	check, mine := r.sp.(runner.ContainerPreflighter).ContainerPreflight(r.spec().Dir)
	if !mine || check == nil {
		t.Fatal("the preflight of a workspace's directory is the router's")
	}
	if err := check(); err != nil {
		t.Fatalf("the preflight of a stopped workspace is refused: %v (the start is the run's, in the background)", err)
	}
	if got := r.d.log(); len(got) != 0 || len(r.aud.all()) != 0 {
		t.Errorf("the preflight started or checked something: %v %v", got, r.aud.all())
	}
	if _, err := r.sp.Start(r.spec()); err != nil { // the run's own start does it, once
		t.Fatal(err)
	}
	if got := strings.Join(r.d.log(), ","); got != "start,check,child" {
		t.Errorf("events after the run: %s", got)
	}
	if got := strings.Join(r.aud.all(), "|"); got != "attempt:start:autostart:|result:start:autostart:done" {
		t.Errorf("audit lines %v", r.aud.all())
	}
}

func TestThePreflightOfARunInARunningWorkspaceStartsNothingAndDoesNotWaitForTheWorkspacesLock(t *testing.T) {
	r := preflightRig(t, workspace.StatusRunning)
	hold, release := make(chan struct{}), make(chan struct{})
	r.inner.check = func() { close(hold); <-release } // a run's Start holds the manager's lock for the workspace
	go func() { _, _ = r.sp.Start(r.spec()) }()
	<-hold
	got := make(chan error, 1)
	go func() {
		check, _ := r.sp.(runner.ContainerPreflighter).ContainerPreflight(r.spec().Dir)
		got <- check()
	}()
	select {
	case err := <-got:
		if err != nil {
			t.Errorf("a running workspace's preflight: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("the preflight waits for the workspace's lock")
	}
	close(release)
	if n := len(r.aud.all()); n != 0 {
		t.Errorf("a running workspace needs no start: %v", r.aud.all())
	}
}

func TestThePreflightOfAStoppedWorkspaceDoesNotWaitForTheWorkspacesLockEither(t *testing.T) {
	r := preflightRig(t, workspace.StatusStopped)
	hold, release := make(chan struct{}), make(chan struct{})
	r.inner.check = func() { close(hold); <-release }
	go func() { _, _ = r.sp.Start(r.spec()) }() // starts the workspace, then holds the lock in the inner start
	<-hold
	got := make(chan error, 1)
	go func() {
		check, _ := r.sp.(runner.ContainerPreflighter).ContainerPreflight(r.spec().Dir)
		got <- check()
	}()
	select {
	case err := <-got:
		if err != nil {
			t.Errorf("the preflight: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Error("the preflight waits for the workspace's lock")
	}
	close(release)
}

func TestAStartThatTheManagerRefusesIsTheClosedWordOfTheRunsOwnRefusal(t *testing.T) {
	u := preflightRig(t, workspace.StatusStopped)
	u.d.healthy = false
	_, err := u.sp.Start(u.spec())
	var sr runner.StartRefusal
	if err == nil || !errors.As(err, &sr) || sr.StartRefusedWord() == "" {
		t.Fatalf("a workspace that does not come up healthy is refused with a closed word: %v", err)
	}
}

// item 4 (lasting): two runs in one stopped workspace at the same moment start it once and both go on
func TestTwoRunsInOneStoppedWorkspaceAtOnceStartItOnce(t *testing.T) {
	r := preflightRig(t, workspace.StatusStopped)
	pf := r.sp.(runner.ContainerPreflighter)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			check, _ := pf.ContainerPreflight(r.spec().Dir)
			if err := check(); err != nil {
				errs <- err
				return
			}
			if _, err := r.sp.Start(r.spec()); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("a run was refused: %v", err)
	}
	n := 0
	for _, e := range r.d.log() {
		if e == "start" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the workspace was started %d times: %v", n, r.d.log())
	}
	// (the fake provider's Start leaves the record at "stopped", so the second run's turn at the lock is a health re-check, never a second start)
	auto := 0
	for _, l := range r.aud.all() {
		if strings.Contains(l, ":start:autostart:") {
			auto++
		}
	}
	if auto != 2 { // one attempt line and one result line
		t.Errorf("audit lines %v", r.aud.all())
	}
}

// item 3: the start of a create_session (a run like any other: Spawner.Start) is the manager's: counted in workspace_start_per_hour, audited, refused by the cap with its word
func TestTheStartOfAStoppedWorkspaceIsCountedInTheStartsPerHourAndRefusedByTheCapWithItsWord(t *testing.T) {
	cfg := lifecycle.Config{IdleStopMinutes: lifecycle.DefaultIdleStopMinutes, WorkspaceStartPerHour: 1, ArtifactMaxBytes: lifecycle.DefaultArtifactMaxBytes}
	r := preflightRig(t, workspace.StatusStopped)
	r.life = newWorkspaceLife(lifeDeps{cfg: &cfg, provider: r.d, records: workspace.NewRegistry(r.st), audit: r.aud, now: r.clock, healthWait: 20 * time.Millisecond, healthEvery: 5 * time.Millisecond})
	t.Cleanup(r.life.Close)
	router := newWorkspaceRouter(r.state, r.host, func(workspace.ID) (runner.Spawner, error) { return r.inner, nil })
	r.sp = r.life.wrap(router)
	if _, err := r.sp.Start(r.spec()); err != nil {
		t.Fatal(err)
	}
	r.d.mu.Lock()
	r.d.st[r.id] = workspace.StatusStopped // stopped again within the hour
	r.d.mu.Unlock()
	_, err := r.sp.Start(r.spec())
	var sr runner.StartRefusal
	if err == nil || !errors.As(err, &sr) || sr.StartRefusedWord() != workspace.ReasonQuota {
		t.Fatalf("the second start within the hour: %v, want the cap's word %q", err, workspace.ReasonQuota)
	}
	if got := strings.Join(r.aud.all(), "|"); !strings.Contains(got, "attempt:start:autostart:") || !strings.Contains(got, "refused") {
		t.Errorf("audit lines %v", r.aud.all())
	}
}

// item 2: an interrupt of the run gives the start up
func TestARunsStartThatWaitsForTheWorkspaceIsGivenUpWhenTheRunIsInterrupted(t *testing.T) {
	r := preflightRig(t, workspace.StatusStopped)
	hold, release := make(chan struct{}), make(chan struct{})
	r.inner.check = func() { close(hold); <-release }
	go func() { _, _ = r.sp.Start(r.spec()) }() // holds the workspace's lock
	<-hold
	ctx, cancel := context.WithCancel(context.Background())
	sp := r.spec()
	sp.Ctx = ctx
	res := make(chan error, 1)
	go func() { _, err := r.sp.Start(sp); res <- err }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-res:
		if err == nil {
			t.Error("the interrupted start went on")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the interrupt did not give the start up")
	}
	close(release)
	time.Sleep(50 * time.Millisecond)
	r.inner.mu.Lock()
	n := r.inner.starts
	r.inner.mu.Unlock()
	if n != 1 {
		t.Errorf("the interrupted run started a child anyway (%d child starts)", n)
	}
	r.life.act.mu.Lock()
	c := r.life.act.m[r.id]
	sub, run := c.submitting, c.running
	r.life.act.mu.Unlock()
	if sub != 0 || run != 1 {
		t.Errorf("the activity count after the give-up is submitting %d running %d, want 0 and 1", sub, run)
	}
}

func TestTheRoutersPreflightCarriesTheClosedWordOfTheProvidersRefusal(t *testing.T) {
	id := workspaceIDFor("b1", "/srv/go")
	router := newWorkspaceRouter("/var/state", &lifeInner{child: &lifeChild{}}, func(workspace.ID) (runner.Spawner, error) {
		return nil, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonWorkOld}
	})
	check, mine := router.ContainerPreflight("/var/state/" + string(id) + "/work")
	if !mine || check == nil {
		t.Fatal("a workspace's directory is the router's")
	}
	var sr runner.StartRefusal
	if err := check(); !errors.As(err, &sr) || sr.StartRefusedWord() != "workspace_work_old" {
		t.Errorf("the preflight's refusal does not carry its word: %v", err)
	}
	ok := newWorkspaceRouter("/var/state", &lifeInner{child: &lifeChild{}}, func(workspace.ID) (runner.Spawner, error) { return &lifeInner{}, nil })
	check, _ = ok.ContainerPreflight("/var/state/" + string(id) + "/work")
	if err := check(); err != nil {
		t.Errorf("a workspace that passes is not refused: %v", err)
	}
}

// review #2104 P3-2: a directory the router sends to the HOST (or refuses) keeps the inner check unchanged, whatever the inner preflighter says about it: the manager is never asked
type claimsEverything struct {
	*lifeInner
	calls int
}

func (c *claimsEverything) ContainerPreflight(string) (func() error, bool) {
	return func() error { c.calls++; return errors.New("inner check") }, true
}

func TestTheLifecycleLeavesTheInnerPreflightOfAHostDirectoryOrARefusedOneUnchanged(t *testing.T) {
	for _, dir := range []string{"/srv/not-a-workspace/project", "relative/dir"} {
		r := newLifeRig(t, workspace.StatusStopped)
		in := &claimsEverything{lifeInner: r.inner}
		router := newWorkspaceRouter(r.state, r.host, func(workspace.ID) (runner.Spawner, error) { return in, nil })
		sp := &lifeSpawner{inner: &preflightOver{in: in, router: router}, route: router.route, mgr: r.life.mgr, act: r.life.act, parent: r.life.ctx}
		check, mine := sp.ContainerPreflight(dir)
		if !mine || check == nil {
			t.Fatalf("%s: the inner preflighter claimed it", dir)
		}
		if err := check(); err == nil || err.Error() != "inner check" || in.calls != 1 {
			t.Errorf("%s: the inner check was not the one run unchanged: %v (%d calls)", dir, err, in.calls)
		}
		r.d.mu.Lock()
		asked := r.d.statuses
		r.d.mu.Unlock()
		if got := r.d.log(); len(got) != 0 || asked != 0 {
			t.Errorf("%s: the workspace was touched: %v (status asked %d times)", dir, got, asked)
		}
	}
}

// preflightOver is an inner spawner that claims every directory for its preflight
type preflightOver struct {
	in     *claimsEverything
	router *workspaceRouter
}

func (p *preflightOver) Start(sp runner.Spec) (runner.Child, error) { return p.router.Start(sp) }
func (p *preflightOver) ContainerPreflight(d string) (func() error, bool) {
	return p.in.ContainerPreflight(d)
}

// the run's interrupt gives the RUN up; the start under the manager is not the run's (FIX-2112 P2-1) and ends only with its own bound or the Bridge's close
func TestAnInterruptGivesTheRunUpButTheStartEndsWithTheBridgesClose(t *testing.T) {
	r := preflightRig(t, workspace.StatusStopped)
	r.d.startWaits, r.d.ctxSeen, r.d.startEnded = true, make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	sp := r.spec()
	sp.Ctx = ctx
	res := make(chan error, 1)
	go func() { _, err := r.sp.Start(sp); res <- err }()
	<-r.d.ctxSeen
	cancel()
	select {
	case err := <-res:
		if err == nil {
			t.Error("the interrupted run went on")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the run was not given up when it was interrupted")
	}
	select {
	case <-r.d.startEnded:
		t.Fatal("the interrupt cancelled the daemon's start (the start is the manager's, not the run's)")
	case <-time.After(200 * time.Millisecond):
	}
	r.life.Close() // the Bridge closes: now the start ends
	select {
	case <-r.d.startEnded:
	case <-time.After(3 * time.Second):
		t.Fatal("the daemon's start outlived the Bridge")
	}
}

// a run whose child is already being made is waited for: its child exists or not, never both
func TestAnInterruptWhileTheChildIsBeingMadeWaitsForTheChild(t *testing.T) {
	r := preflightRig(t, workspace.StatusRunning)
	hold, release := make(chan struct{}), make(chan struct{})
	r.inner.check = func() { close(hold); <-release }
	ctx, cancel := context.WithCancel(context.Background())
	sp := r.spec()
	sp.Ctx = ctx
	type out struct {
		c   runner.Child
		err error
	}
	res := make(chan out, 1)
	go func() { c, err := r.sp.Start(sp); res <- out{c, err} }()
	<-hold
	cancel()
	select {
	case <-res:
		t.Fatal("the start was given back while its child was being made")
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	o := <-res
	if o.err != nil || o.c == nil {
		t.Errorf("the child that was made is lost: %v %v", o.c, o.err)
	}
}

func TestAStartThatTheRoutersCheckRefusesWithAWordIsTheRunsWordAndAPreflightOfARunningWorkspaceTellsIt(t *testing.T) {
	r := newLifeRig(t, workspace.StatusRunning)
	router := newWorkspaceRouter(r.state, r.host, func(workspace.ID) (runner.Spawner, error) {
		return nil, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonWorkOld}
	})
	r.sp = r.life.wrap(router)
	check, mine := r.sp.(runner.ContainerPreflighter).ContainerPreflight(r.spec().Dir)
	if !mine {
		t.Fatal("the router's")
	}
	var sr runner.StartRefusal
	if err := check(); !errors.As(err, &sr) || sr.StartRefusedWord() != "workspace_work_old" {
		t.Errorf("the preflight of a running workspace does not carry the router's word: %v", err)
	}
	if _, err := r.sp.Start(r.spec()); !errors.As(err, &sr) || sr.StartRefusedWord() != "workspace_work_old" {
		t.Errorf("the start does not carry the router's word: %v", err)
	}
}

// FIX-2102 (P2-1 of review #2104): the preflight runs inside the request (Submit), so it must not wait behind another transition of the workspace: a RUNNING workspace is the inner check at once.
func TestThePreflightOfARunInARunningWorkspaceDoesNotWaitBehindTheWorkspacesLock(t *testing.T) {
	r := preflightRig(t, workspace.StatusRunning)
	held, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() { // another transition of the workspace holds its lock (a start with its health wait, a stop, a cache clear)
		done <- r.life.mgr.Prompt(context.Background(), r.id, func(context.Context) error { close(held); <-release; return nil })
	}()
	<-held
	defer func() { close(release); <-done }()
	check, _ := r.sp.(runner.ContainerPreflighter).ContainerPreflight(r.spec().Dir)
	got := make(chan error, 1)
	go func() { got <- check() }()
	select {
	case err := <-got:
		if err != nil {
			t.Errorf("the preflight of a running workspace is refused: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the preflight of a running workspace waits behind the workspace's lock")
	}
}

// A directory that is the host's, or that the router refuses, never goes through the manager (P3-2 of #2104).
func TestThePreflightOfAHostDirectoryOrARefusedOneNeverGoesThroughTheManager(t *testing.T) {
	r := preflightRig(t, workspace.StatusStopped)
	pf := r.sp.(runner.ContainerPreflighter)
	if check, mine := pf.ContainerPreflight("/srv/some/host/dir"); mine || check != nil {
		t.Errorf("a host directory is not the router's: %v %v", check != nil, mine)
	}
	check, mine := pf.ContainerPreflight("relative/dir")
	if !mine || check == nil {
		t.Fatal("a directory the router refuses has a check that refuses")
	}
	if err := check(); err == nil {
		t.Error("a refused directory passed its preflight")
	}
	if len(r.d.log()) != 0 || len(r.aud.all()) != 0 {
		t.Errorf("the manager was touched: %v %v", r.d.log(), r.aud.all())
	}
}

// START-23-2: the view of a STOPPED workspace is Pending; the run's own background start (StartContainer) completes it
func TestTheViewOfAStoppedWorkspaceIsPendingAndOfARunningOneIsWhole(t *testing.T) {
	r := preflightRig(t, workspace.StatusStopped)
	cm := r.sp.(runner.ContainerMapper)
	v, ok := cm.ContainerView(r.spec().Dir)
	if !ok || !v.Pending || v.Dir != "/work" || v.ClaudeHost != r.state+"/"+string(r.id)+"/claude" || v.Rights != "" {
		t.Errorf("the view of a stopped workspace: %+v %v", v, ok)
	}
	if got := r.d.log(); len(got) != 0 {
		t.Errorf("asking for the view touched the workspace: %v", got)
	}
	run := preflightRig(t, workspace.StatusRunning)
	if v, ok := run.sp.(runner.ContainerMapper).ContainerView(run.spec().Dir); !ok || v.Pending || v.Dir != "/work" {
		t.Errorf("the view of a running workspace: %+v %v", v, ok)
	}
}

func TestStartContainerStartsTheWorkspaceOnceUnderTheManagerAndGivesTheWholeView(t *testing.T) {
	r := preflightRig(t, workspace.StatusStopped)
	st := r.sp.(runner.ContainerStarter)
	v, err := st.StartContainer(context.Background(), r.spec().Dir)
	if err != nil || v.Pending || v.Dir != "/work" {
		t.Fatalf("StartContainer: %+v %v", v, err)
	}
	if got := strings.Join(r.d.log(), ","); got != "start,check" {
		t.Errorf("events %s", got)
	}
	if got := strings.Join(r.aud.all(), "|"); got != "attempt:start:autostart:|result:start:autostart:done" {
		t.Errorf("audit lines %v", r.aud.all())
	}
	r.life.act.mu.Lock()
	c := r.life.act.m[r.id]
	sub := c.submitting
	r.life.act.mu.Unlock()
	if sub != 0 {
		t.Errorf("the busy count was not given back: %d", sub)
	}
}

func TestStartContainerTellsTheClosedWordOfARefusalAndGivesTheStartUpWhenInterrupted(t *testing.T) {
	u := preflightRig(t, workspace.StatusStopped)
	u.d.healthy = false
	var sr runner.StartRefusal
	if _, err := u.sp.(runner.ContainerStarter).StartContainer(context.Background(), u.spec().Dir); !errors.As(err, &sr) || sr.StartRefusedWord() == "" {
		t.Errorf("a workspace that does not come up healthy: %v", err)
	}
	i := preflightRig(t, workspace.StatusStopped)
	hold, release := make(chan struct{}), make(chan struct{})
	i.inner.check = func() { close(hold); <-release }
	go func() { _, _ = i.sp.Start(i.spec()) }() // holds the workspace's lock
	<-hold
	ctx, cancel := context.WithCancel(context.Background())
	res := make(chan error, 1)
	go func() { _, err := i.sp.(runner.ContainerStarter).StartContainer(ctx, i.spec().Dir); res <- err }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-res:
		if err == nil {
			t.Error("the interrupted start went on")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the interrupt did not give the start up")
	}
	close(release)
}

func TestStartContainerTellsTheProvidersClosedWordWhenTheStartedWorkspaceIsOfAnotherRelease(t *testing.T) {
	r := newLifeRig(t, workspace.StatusStopped)
	router := newWorkspaceRouter(r.state, r.host, func(workspace.ID) (runner.Spawner, error) {
		return nil, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonWorkOld}
	})
	r.sp = r.life.wrap(router)
	_, err := r.sp.(runner.ContainerStarter).StartContainer(context.Background(), r.spec().Dir)
	var sr runner.StartRefusal
	if !errors.As(err, &sr) || sr.StartRefusedWord() != "workspace_work_old" {
		t.Errorf("the refusal after the start does not carry the provider's word: %v", err)
	}
}

// START-23-2 item 3: the start a create_session makes (the ensurer's) is the manager's
func TestTheEnsurersStartGoesThroughTheStartFunctionItWasGiven(t *testing.T) {
	f := newFakeWS()
	e := newEnsurer(f, "b1")
	var asked []workspace.ID
	e.useStart(func(_ context.Context, id workspace.ID) error {
		asked = append(asked, id)
		f.mu.Lock()
		w := f.byID[id]
		w.Status = workspace.StatusRunning
		f.byID[id] = w
		f.mu.Unlock()
		return nil
	})
	if _, id, err := e.WorkDir(context.Background(), "/srv/go", ""); err != nil || len(asked) != 1 || asked[0] != id || f.starts != 0 {
		t.Fatalf("the ensurer's start: %v asked %v provider starts %d", err, asked, f.starts)
	}
	refuse := newEnsurer(newFakeWS(), "b1")
	refuse.useStart(func(context.Context, workspace.ID) error {
		return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota}
	})
	var we *workspace.Error
	if _, _, err := refuse.WorkDir(context.Background(), "/srv/go", ""); !errors.As(err, &we) || we.Reason != workspace.ReasonQuota {
		t.Errorf("a refused start is the call's error: %v", err)
	}
}

func TestTheManagersAutostartIsCountedInTheStartsPerHourAuditedAndLeavesARunningWorkspaceAlone(t *testing.T) {
	cfg := lifecycle.Config{IdleStopMinutes: lifecycle.DefaultIdleStopMinutes, WorkspaceStartPerHour: 1, ArtifactMaxBytes: lifecycle.DefaultArtifactMaxBytes}
	r := newLifeRig(t, workspace.StatusStopped)
	r.life = newWorkspaceLife(lifeDeps{cfg: &cfg, provider: r.d, records: workspace.NewRegistry(r.st), audit: r.aud, now: r.clock, healthWait: 20 * time.Millisecond, healthEvery: 5 * time.Millisecond})
	t.Cleanup(r.life.Close)
	if err := r.life.autostart(context.Background(), r.id); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.aud.all(), "|"); got != "attempt:start:autostart:|result:start:autostart:done" {
		t.Errorf("audit lines %v", r.aud.all())
	}
	n := len(r.d.log())
	if err := r.life.autostart(context.Background(), r.id); err != nil || len(r.d.log()) != n {
		t.Errorf("a running workspace was started again: %v %v", err, r.d.log())
	}
	r.d.mu.Lock()
	r.d.st[r.id] = workspace.StatusStopped
	r.d.mu.Unlock()
	var we *workspace.Error
	if err := r.life.autostart(context.Background(), r.id); !errors.As(err, &we) || we.Reason != workspace.ReasonQuota {
		t.Errorf("the second start within the hour: %v, want the cap's word", err)
	}
}

// START-23-2: the Bridge's runtime gives its ensurer the manager's start, so the start of a create_session is counted and audited
func TestTheRuntimesEnsurerStartsThroughTheLifecycleManager(t *testing.T) {
	rt, _ := wireRuntime(t)
	defer rt.Close()
	if rt.Ensurer() == nil || rt.Ensurer().start == nil {
		t.Fatal("the ensurer of the Bridge's runtime starts workspaces with the provider's own Start, past the manager's cap and audit")
	}
}

// FIX-2112 P2-1 (review #2115, A's probe): a run interrupted while its workspace is in the health wait of the start gives the RUN up, never the start: the workspace is not stopped, the
// audit does not say failed, and the start finishes under the manager's own bound (the next message finds a running workspace).
func TestAnInterruptDuringTheHealthWaitOfTheStartLeavesTheStartToFinish(t *testing.T) {
	r := preflightRig(t, workspace.StatusStopped)
	r.life.Close()
	r.life = newWorkspaceLife(lifeDeps{provider: r.d, records: workspace.NewRegistry(r.st), audit: r.aud, now: r.clock, healthWait: 10 * time.Second, healthEvery: 5 * time.Millisecond})
	t.Cleanup(r.life.Close)
	router := newWorkspaceRouter(r.state, r.host, func(workspace.ID) (runner.Spawner, error) { return r.inner, nil })
	r.sp = r.life.wrap(router)
	r.d.healthy = false // the container is up, its health check does not pass yet
	ctx, cancel := context.WithCancel(context.Background())
	sp := r.spec()
	sp.Ctx = ctx
	res := make(chan error, 1)
	go func() { _, err := r.sp.Start(sp); res <- err }()
	deadline := time.Now().Add(3 * time.Second)
	for len(r.d.log()) == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // inside the health wait
	cancel()
	select {
	case err := <-res:
		if err == nil {
			t.Error("the interrupted run went on")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the interrupt did not give the run up")
	}
	time.Sleep(200 * time.Millisecond)
	for _, e := range r.d.log() {
		if e == "stop" {
			t.Fatalf("an interrupt stopped the workspace it had started: %v (audit %v)", r.d.log(), r.aud.all())
		}
	}
	r.d.mu.Lock()
	r.d.healthy = true // the workspace comes up
	r.d.mu.Unlock()
	deadline = time.Now().Add(3 * time.Second)
	for len(r.aud.all()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := strings.Join(r.aud.all(), "|"); got != "attempt:start:autostart:|result:start:autostart:done" {
		t.Errorf("the start did not finish as a good start: %v", r.aud.all())
	}
	r.inner.mu.Lock()
	n := r.inner.starts
	r.inner.mu.Unlock()
	if n != 0 {
		t.Errorf("the given-up run started %d children", n)
	}
	if st, _ := r.d.Status(context.Background(), r.id); st != workspace.StatusRunning {
		t.Errorf("the workspace is %s after the interrupted start", st)
	}
}
