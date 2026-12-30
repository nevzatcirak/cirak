package main

import (
	"context"
	"errors"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/audit"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/wslife"
)

// WIRE-1f (task #1588, ADR-038 W5, D97 item 3): the lifecycle manager of the running Bridge. wslife is built and tested against fakes; this file gives it its four inputs in the
// Bridge and puts it on the path of every Claude run in a workspace:
//
//   - Evidence: the runs of the Bridge itself (workspaceActivity). A run is counted from the moment its start is asked (submitting) until its child was reaped (running); a run whose
//     child's status could not be obtained, or whose Wait never came back, is unknown for good (until the Bridge restarts). Nothing is read from a container.
//   - Humans: the provider's Attached (exec instances the runner did not start, and the agent's holder scan).
//   - Health: the daemon says the container runs and can list its exec instances (healthOf).
//   - Audit: one line per transition on the attempt writer (workspaceAudit), the same writer and latch as the permission lines.
//
// Dormancy and delete stay off: wslife is given no Source, no Sessions and no Deleter here (the operator's removal installs them later, installRemoval), so a stopped workspace is never exported, archived or deleted by a timer (D67 Q2, W6).

// lifeTick is how often the idle check runs. The idle limit itself is lifecycle's idle_stop_minutes (10 to 1440): a minute is fine grained enough for it.
const lifeTick = time.Minute

// lifeStartTimeout bounds one Start of a run that has to start its workspace first: the health wait (60 s) and the daemon calls around it, with room.
const lifeStartTimeout = 3 * time.Minute

// preflightStatusTimeout bounds the one status read of a preflight.
const preflightStatusTimeout = 10 * time.Second

type workspaceCount struct {
	submitting, running, unknown int
	left                         int // D122: the most a work run left behind since the workspace was last stopped (a later run does not see the earlier one's leftovers, so it never lowers this)
	last                         time.Time
}

// workspaceActivity is wslife.Evidence over the runs the Bridge starts in workspaces.
type workspaceActivity struct {
	mu  sync.Mutex
	m   map[workspace.ID]*workspaceCount
	now func() time.Time
}

func newWorkspaceActivity(now func() time.Time) *workspaceActivity {
	if now == nil {
		now = time.Now
	}
	return &workspaceActivity{m: map[workspace.ID]*workspaceCount{}, now: now}
}

func (a *workspaceActivity) with(id workspace.ID, f func(c *workspaceCount)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.m[id]
	if c == nil {
		c = &workspaceCount{}
		a.m[id] = c
	}
	f(c)
	c.last = a.now()
}

// Activity implements wslife.Evidence. A held guard is the unknown count: a run whose end is not known holds its session's guard for good, and both make the workspace busy.
func (a *workspaceActivity) Activity(_ context.Context, id workspace.ID) (wslife.Activity, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.m[id]
	if c == nil {
		return wslife.Activity{}, nil
	}
	return wslife.Activity{Running: c.running, Submitting: c.submitting, Unknown: c.unknown, GuardHeld: c.unknown > 0, LastActive: c.last, Left: c.left}, nil
}

// ForgetLeftover is wslife.LeftoverForgetter: the workspace was stopped, and what a run left in its container ended with it.
func (a *workspaceActivity) ForgetLeftover(id workspace.ID) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c := a.m[id]; c != nil {
		c.left = 0
	}
}

// lifeSpawner is the Spawner of the Bridge once the lifecycle manager is on: a run in a workspace's work directory goes through Manager.Prompt (start the workspace and wait for it
// to be healthy first, never send to a workspace nobody checked), and is counted as evidence; every other run is the inner spawner's, untouched.
type lifeSpawner struct {
	inner  runner.Spawner
	route  func(dir string) (workspace.ID, bool, error) // the router's own decision: (id, false, nil) is a workspace, (_, true, nil) the host
	mgr    *wslife.Manager
	act    *workspaceActivity
	parent context.Context
}

func (s *lifeSpawner) Start(sp runner.Spec) (runner.Child, error) {
	id, host, err := s.route(sp.Dir)
	if err != nil || host {
		return s.inner.Start(sp) // the router refuses or sends it to the host, as it always did
	}
	s.act.with(id, func(c *workspaceCount) { c.submitting++ })
	var child runner.Child
	err = s.prompt(sp.Ctx, id, func() error {
		var e error
		child, e = s.inner.Start(sp)
		return e
	})
	err = routedRefusal(err) // the closed word of a refusal of the manager (cap, guard, health, dormant) is the run's own (START-23-2)
	if err != nil && child != nil {
		// #1635 F1: the runner never reaps a child that came with an error. Its end is unknown, so it holds the workspace for good (never idle-stopped under it), and it is asked
		// to stop.
		s.act.with(id, func(c *workspaceCount) { c.submitting--; c.unknown++ })
		log.Printf("workspace %s: a run started a child and failed; nobody reaps that child, so the workspace is never idle-stopped until the Bridge restarts (asked to stop: SIGTERM)", id) // #1710 P3-2
		_ = child.Signal(runner.SigTerm)
		return nil, err
	}
	if err != nil || child == nil {
		s.act.with(id, func(c *workspaceCount) { c.submitting-- })
		if err == nil {
			err = errRouterRefused
		}
		return nil, err
	}
	s.act.with(id, func(c *workspaceCount) { c.submitting--; c.running++ })
	return &trackedChild{Child: child, act: s.act, id: id}, nil
}

// prompt is Manager.Prompt around the inner Start. The manager's lock wait cannot be cancelled, so a run interrupted while it still waits for the workspace (another run's start, a stop, a
// cache clear) is given back at once and its turn at the lock finds the run gone and starts no child. The START is not the run's: its context is the Bridge's own with the start's bound, and it is
// ended only when the manager's call returns, so an interrupt in the health wait gives the run up and the workspace the daemon has started is left to finish its start (a cancelled wait is
// not an unhealthy workspace: nothing is stopped, nothing is audited failed; FIX-2112 P2-1). A run whose child is being made is waited for: its child exists or not, never both.
func (s *lifeSpawner) prompt(run context.Context, id workspace.ID, send func() error) error {
	ctx, cancel := context.WithTimeout(s.parent, lifeStartTimeout)
	type result struct{ err error }
	var mu sync.Mutex
	var gone, sending bool
	res := make(chan result, 1)
	go func() {
		defer cancel()
		res <- result{s.mgr.Prompt(ctx, id, func(context.Context) error {
			mu.Lock()
			if gone || ctx.Err() != nil {
				mu.Unlock()
				return context.Canceled
			}
			sending = true
			mu.Unlock()
			return send()
		})}
	}()
	var done <-chan struct{}
	if run != nil {
		done = run.Done()
	}
	select {
	case r := <-res:
		return r.err
	case <-done:
		mu.Lock()
		if !sending {
			gone = true
			mu.Unlock()
			return context.Canceled
		}
		mu.Unlock()
		return (<-res).err
	}
}

// ContainerPreflight is the inner router's check, run AFTER the workspace is started (START-23, task #2099): the runner preflights a run before it asks the spawner to start it, and the
// inner check refuses a workspace that is not running (its egress proxy is stopped with it), so a message to the session of a STOPPED workspace was refused ("the wrapper failed
// validation") and never reached the autostart of Start. The check now runs inside Manager.Prompt, which starts a stopped workspace (the same cap, health check and audit line as the
// autostart of Start; a re-make of an older release's container happens there) and then makes the inner check; a refusal of the start is the closed word of a workspace error.
func (s *lifeSpawner) ContainerPreflight(dir string) (func() error, bool) {
	p, ok := s.inner.(runner.ContainerPreflighter)
	if !ok {
		return nil, false
	}
	check, mine := p.ContainerPreflight(dir)
	if !mine || check == nil {
		return check, mine
	}
	id, host, err := s.route(dir)
	if err != nil || host {
		return check, mine
	}
	return func() error {
		// the preflight answers the MCP call that sent the prompt, so it starts nothing and waits for no lock (START-23-2, review #2104 P2-1). A STOPPED workspace passes: the run's own
		// Start, in the run's background, starts it under the manager (cap, guard, health, audit) and makes the inner checks again, and a refusal there is the run's closed word. A
		// running one, or one the daemon cannot answer for, is checked now, as before START-23.
		ctx, cancel := context.WithTimeout(s.parent, preflightStatusTimeout)
		defer cancel()
		if s.mgr.Stopped(ctx, id) {
			return nil
		}
		return check()
	}, true
}

// ContainerView is the inner router's (D101 items 2 and 3, task #1657): the runner takes a workspace run's container paths from it. An inner spawner without a mapper gives no
// view, and the runner then refuses the run (never a container run with host paths). The view of a STOPPED workspace is Pending (START-23-2): its paths are known, its rights and its
// spawner only once it runs, so the run's own background start completes it (StartContainer) instead of the call that sent the prompt starting the workspace.
func (s *lifeSpawner) ContainerView(dir string) (runner.ContainerView, bool) {
	if pm, ok := s.inner.(interface {
		paths(string) (runner.ContainerView, workspace.ID, bool)
	}); ok {
		if v, id, ok := pm.paths(dir); ok {
			ctx, cancel := context.WithTimeout(s.parent, preflightStatusTimeout)
			defer cancel()
			if s.mgr.Stopped(ctx, id) {
				v.Pending = true
				return v, true
			}
		}
	}
	if m, ok := s.inner.(runner.ContainerMapper); ok {
		return m.ContainerView(dir)
	}
	return runner.ContainerView{}, false
}

// StartContainer implements runner.ContainerStarter: the start of the run's workspace and its whole view, in the background of the run. The workspace is started by the manager (cap,
// guard, health check, audit line; a re-make of an older release's container happens there), under the busy count of a run that is submitting; ctx is the run's start context. A
// refusal is the closed word of the manager's or the provider's refusal.
func (s *lifeSpawner) StartContainer(ctx context.Context, dir string) (runner.ContainerView, error) {
	vm, ok := s.inner.(interface {
		wholeView(string) (runner.ContainerView, error)
	})
	id, host, err := s.route(dir)
	if !ok || err != nil || host {
		return runner.ContainerView{}, errRouterRefused
	}
	s.act.with(id, func(c *workspaceCount) { c.submitting++ })
	defer s.act.with(id, func(c *workspaceCount) { c.submitting-- })
	var v runner.ContainerView
	err = s.prompt(ctx, id, func() error {
		var e error
		v, e = vm.wholeView(dir)
		return e
	})
	if err != nil {
		return runner.ContainerView{}, routedRefusal(err)
	}
	return v, nil
}

// Inside is the inner router's: whether a path is the workspaces' (a host run never resumes such a transcript). An inner spawner without a mapper cannot tell, so every path is
// inside (fail closed).
func (s *lifeSpawner) Inside(p string) bool {
	if m, ok := s.inner.(runner.ContainerMapper); ok {
		return m.Inside(p)
	}
	return true
}

// trackedChild ends a run's evidence when its child is reaped. An exit whose status could not be obtained leaves the run unknown for good.
type trackedChild struct {
	runner.Child
	act  *workspaceActivity
	id   workspace.ID
	once sync.Once
}

func (c *trackedChild) Wait() runner.Exit {
	x := c.Child.Wait()
	c.once.Do(func() {
		c.act.with(c.id, func(w *workspaceCount) {
			w.running--
			if x.Unknown {
				w.unknown++
			} else if x.Left > w.left {
				w.left = x.Left
			}
		})
	})
	return x
}

// workspaceAudit is wslife.Audit over the attempt writer: closed shapes only, and an error means the line was not written (the transition then does not run).
type workspaceAudit struct{ w *audit.Writer }

func (a workspaceAudit) Line(ctx context.Context, phase string, l wslife.Line) error {
	if a.w == nil {
		return errors.New("no audit writer")
	}
	return a.w.WritePhase(ctx, phase, auditFields(phase, l))
}

// auditFields is the closed shape of one line: no path, title or message, whatever the manager was given.
func auditFields(phase string, l wslife.Line) audit.Fields {
	f := audit.Fields{"tool": "workspace_transition", "transition": l.Transition, "reason": l.Reason, "workspace_id": string(l.Workspace)}
	switch phase {
	case wslife.PhaseResult:
		f["outcome"] = l.Outcome
		f["files"] = strconv.Itoa(l.Files)
		f["bytes"] = strconv.FormatInt(l.Bytes, 10)
	case wslife.PhaseRefused:
		f["outcome"] = "refused"
	}
	return f
}

// healthOf is the Health check of a started workspace: the daemon reports the container running and answers its exec listing. It reads the daemon, never a record.
func healthOf(p interface {
	Status(context.Context, workspace.ID) (workspace.Status, error)
	Attached(context.Context, workspace.ID) (int, bool, error)
}) func(context.Context, workspace.ID) error {
	return func(ctx context.Context, id workspace.ID) error {
		st, err := p.Status(ctx, id)
		if err != nil {
			return err
		}
		if st != workspace.StatusRunning {
			return errors.New("not running")
		}
		if _, _, err := p.Attached(ctx, id); err != nil {
			return err
		}
		return nil
	}
}

// workspaceLife is the manager with its tick loop.
type workspaceLife struct {
	artifactMax int64 // artifact_max_bytes: the bound of an export (WS-DELETE-2)
	mgr         *wslife.Manager
	act         *workspaceActivity
	cancel      context.CancelFunc
	done        chan struct{}
	ctx         context.Context
	began       bool
}

type lifeDeps struct {
	cfg      *lifecycle.Config
	provider interface {
		wslife.Controls
		wslife.Humans
	}
	records wslife.Records
	audit   wslife.Audit
	now     func() time.Time
	// startGuard refuses the start of a workspace whose seed is not finished (ADR-022 A1 WP2); nil asks nothing. The production guard is seedStartGuard.
	startGuard func(context.Context, workspace.ID) error
	// templateIdle is a template's own lifecycle.idle_stop_minutes by name (0: none); nil in a test that has no templates.
	templateIdle func(string) int
	// healthWait and healthEvery are a test's: zero is wslife's own 60 s and 1 s
	healthWait, healthEvery time.Duration
}

// cacheOf is the provider's clear of a stopped workspace's cache (WS-CLEAN-2, ADR-038 A12 section 4), or nil (ClearCache then refuses, clear_off) for a provider that has none.
func cacheOf(p any) wslife.CacheClearer {
	if c, ok := p.(wslife.CacheClearer); ok {
		return c
	}
	return nil
}

func newWorkspaceLife(d lifeDeps) *workspaceLife {
	c := wslife.Config{IdleStopMinutes: lifecycle.DefaultIdleStopMinutes, WorkspaceStartPerHour: lifecycle.DefaultWorkspaceStartPerHour, ArtifactMaxBytes: lifecycle.DefaultArtifactMaxBytes}
	if d.cfg != nil {
		c.IdleStopMinutes, c.WorkspaceStartPerHour, c.ArtifactMaxBytes = d.cfg.IdleStopMinutes, d.cfg.WorkspaceStartPerHour, d.cfg.ArtifactMaxBytes
		// dormant_after_days and delete_after_days are read but stay unused: the manager is Manual (WS-DELETE, ADR-038 A14): only the operator's removal exports, archives and deletes (D67 Q2)
	}
	act := newWorkspaceActivity(d.now)
	m := wslife.New(wslife.Deps{Config: c, Controls: d.provider, Records: d.records, Evidence: act, Humans: d.provider, Audit: d.audit, Kind: kindOf(d.provider),
		Manual: true, StartGuard: d.startGuard, TemplateIdleMinutes: d.templateIdle, Health: healthOf(d.provider), HealthWait: d.healthWait, HealthEvery: d.healthEvery, Now: d.now, Cache: cacheOf(d.provider)})
	ctx, cancel := context.WithCancel(context.Background())
	return &workspaceLife{mgr: m, act: act, cancel: cancel, done: make(chan struct{}), ctx: ctx, artifactMax: c.ArtifactMaxBytes}
}

// autostart is the manager's start of a workspace for a caller that has no prompt to send (the start a create_session makes, START-23-2): the same lock, guard, start cap, health check
// and audit lines as a prompt's autostart, and a running workspace is left alone.
func (l *workspaceLife) autostart(ctx context.Context, id workspace.ID) error {
	return l.mgr.Prompt(ctx, id, func(context.Context) error { return nil })
}

// wrap puts the lifecycle on the router's path.
func (l *workspaceLife) wrap(router *workspaceRouter) runner.Spawner {
	return &lifeSpawner{inner: router, route: router.route, mgr: l.mgr, act: l.act, parent: l.ctx}
}

// start runs the tick loop once.
func (l *workspaceLife) start(every time.Duration) {
	if l == nil || l.began {
		return
	}
	l.began = true
	go l.run(every)
}

// run ticks until Close. A failed tick is not fatal: the next one looks again.
func (l *workspaceLife) run(every time.Duration) {
	defer close(l.done)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-l.ctx.Done():
			return
		case <-t.C:
			_ = l.mgr.Tick(l.ctx)
		}
	}
}

// Close stops the tick loop and waits for it. It stops no workspace.
func (l *workspaceLife) Close() {
	if l == nil {
		return
	}
	l.cancel()
	if !l.began {
		return
	}
	select {
	case <-l.done:
	case <-time.After(10 * time.Second):
	}
}

// remakeFields is the closed shape of the audit line of a re-made container (WS-UPGRADE slice 2): the transition, the workspace, one of the provider's closed outcomes and old_parts yes or no (whether the old parts source was another directory; never the path).
func remakeFields(id workspace.ID, outcome string, oldParts bool) audit.Fields {
	yn := map[bool]string{true: "yes", false: "no"}
	return audit.Fields{"tool": "workspace_transition", "transition": "remake", "workspace_id": string(id), "outcome": outcome, "reason": "another_release", "old_parts": yn[oldParts]}
}

// remakeAudit writes that line; a failure to write is not the start's failure (the audit writer latches it and the console says so).
func remakeAudit(w *audit.Writer) func(workspace.ID, string, bool) {
	return func(id workspace.ID, outcome string, oldParts bool) {
		if w != nil {
			_ = w.WritePhase(context.Background(), wslife.PhaseResult, remakeFields(id, outcome, oldParts))
		}
	}
}

// templateIdleMinutes is a template's own lifecycle.idle_stop_minutes by name, 0 for a name that is not a template or a template that names none (task #2193).
func templateIdleMinutes(ts *workspace.Templates) func(string) int {
	if ts == nil {
		return nil
	}
	return func(name string) int {
		if t, ok := ts.Lookup(name); ok {
			return t.Lifecycle.IdleStopMinutes
		}
		return 0
	}
}

// kindOf is the provider's kind for the manager (K8S-6): a provider that does not say is the docker provider's stand-in of a test.
func kindOf(p any) string {
	if k, ok := p.(interface{ Kind() string }); ok {
		return k.Kind()
	}
	return "docker"
}
