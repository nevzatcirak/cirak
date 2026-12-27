package wslife

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 sections 6.1 and 6.2 and the W5 row: idle stop on Cirak's own evidence, autostart with a health check before any prompt, dormancy after a verified export, audit lines,
// and no delete.

type world struct {
	t           *testing.T
	mu          sync.Mutex
	log         []string
	recs        map[workspace.ID]workspace.Record
	status      map[workspace.ID]workspace.Status // the daemon's word
	act         map[workspace.ID]Activity
	actErr      error
	humans      map[workspace.ID]int
	reliable    bool
	humErr      error
	sessions    int // not archived
	archived    int
	audit       []string
	auditErr    map[string]error // "phase transition" -> error
	health      []error          // consumed in order, then nil
	healthN     int
	startErr    error
	keepUpdated bool          // Controls.Start and Stop leave the record's UpdatedAt alone (so only the Manager's own bookkeeping can tell a restart)
	putErr      error         // every Records.Put fails
	archiveErr  error         // Sessions.ArchiveAll fails
	actSeq      []Activity    // when set, consumed one per Activity call (then the last one repeats)
	startDelay  time.Duration // a slow start, so unserialised prompts would overlap
	stopErr     error
	statusErr   error // the daemon cannot answer Status
	src         *fakeSource
	override    Source // replaces src when set
	now         time.Time
	dir         string
	m           *Manager
}

func (w *world) note(s string) { w.mu.Lock(); w.log = append(w.log, s); w.mu.Unlock() }

type ctl struct{ w *world }

func (c ctl) Start(_ context.Context, id workspace.ID) error {
	c.w.note("start")
	time.Sleep(c.w.startDelay)
	if c.w.startErr != nil {
		return c.w.startErr
	}
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	c.w.status[id] = workspace.StatusRunning
	r := c.w.recs[id]
	r.Status = workspace.StatusRunning
	if !c.w.keepUpdated {
		r.UpdatedAt = c.w.now
	}
	c.w.recs[id] = r
	return nil
}
func (c ctl) Stop(_ context.Context, id workspace.ID) error {
	c.w.note("stop")
	if c.w.stopErr != nil {
		return c.w.stopErr
	}
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	c.w.status[id] = workspace.StatusStopped
	r := c.w.recs[id]
	r.Status = workspace.StatusStopped
	if !c.w.keepUpdated {
		r.UpdatedAt = c.w.now
	}
	c.w.recs[id] = r
	return nil
}
func (c ctl) Status(_ context.Context, id workspace.ID) (workspace.Status, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
	if c.w.statusErr != nil {
		return "", c.w.statusErr
	}
	return c.w.status[id], nil
}

type recs struct{ w *world }

func (r recs) List(context.Context) ([]workspace.Record, error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	var out []workspace.Record
	for _, x := range r.w.recs {
		out = append(out, x)
	}
	return out, nil
}
func (r recs) Get(_ context.Context, id workspace.ID) (workspace.Record, error) {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	x, ok := r.w.recs[id]
	if !ok {
		return workspace.Record{}, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonUnknown}
	}
	return x, nil
}
func (r recs) Put(_ context.Context, x workspace.Record) error {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	if r.w.putErr != nil {
		return r.w.putErr
	}
	r.w.recs[x.ID] = x
	return nil
}

type evid struct{ w *world }

func (e evid) Activity(_ context.Context, id workspace.ID) (Activity, error) {
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	if len(e.w.actSeq) > 0 {
		a := e.w.actSeq[0]
		if len(e.w.actSeq) > 1 {
			e.w.actSeq = e.w.actSeq[1:]
		}
		return a, e.w.actErr
	}
	return e.w.act[id], e.w.actErr
}

type hum struct{ w *world }

func (h hum) Attached(_ context.Context, id workspace.ID) (int, bool, error) {
	return h.w.humans[id], h.w.reliable, h.w.humErr
}

type sess struct{ w *world }

func (s sess) ArchiveAll(_ context.Context, _ workspace.ID) (int, error) {
	s.w.note("archive")
	if s.w.archiveErr != nil {
		return 0, s.w.archiveErr
	}
	s.w.sessions = 0
	return s.w.archived, nil
}
func (s sess) UnarchiveAll(_ context.Context, _ workspace.ID) error {
	s.w.note("unarchive")
	return nil
}
func (s sess) NotArchived(_ context.Context, _ workspace.ID) (int, error) {
	return s.w.sessions, nil
}

type aud struct{ w *world }

func (a aud) Line(_ context.Context, phase string, l Line) error {
	key := phase + " " + l.Transition
	if err := a.w.auditErr[key]; err != nil {
		return err
	}
	if err := a.w.auditErr[phase]; err != nil {
		return err
	}
	if err := a.w.auditErr["*"]; err != nil {
		return err
	}
	a.w.mu.Lock()
	a.w.audit = append(a.w.audit, fmt.Sprintf("%s %s %s %s", phase, l.Transition, l.Outcome, l.Reason))
	a.w.mu.Unlock()
	a.w.note("audit " + phase + " " + l.Transition)
	return nil
}

type srcLogged struct{ w *world }

func (s srcLogged) Export(ctx context.Context, id workspace.ID, emit func(Item) error) (NotKept, error) {
	s.w.note("export")
	if s.w.override != nil {
		return s.w.override.Export(ctx, id, emit)
	}
	return s.w.src.Export(ctx, id, emit)
}

func newWorld(t *testing.T, cfg Config) *world {
	t.Helper()
	w := &world{t: t, recs: map[workspace.ID]workspace.Record{}, status: map[workspace.ID]workspace.Status{}, act: map[workspace.ID]Activity{}, humans: map[workspace.ID]int{},
		reliable: true, auditErr: map[string]error{}, src: src("work.bundle", "B", "tree.diff", "D"), now: t0, dir: tmp(t)}
	if cfg.IdleStopMinutes == 0 {
		cfg.IdleStopMinutes = 60
	}
	if cfg.WorkspaceStartPerHour == 0 {
		cfg.WorkspaceStartPerHour = 20
	}
	if cfg.ArtifactMaxBytes == 0 {
		cfg.ArtifactMaxBytes = 1 << 20
	}
	w.m = New(Deps{Config: cfg, Controls: ctl{w}, Records: recs{w}, Evidence: evid{w}, Humans: hum{w}, Sessions: sess{w}, Source: srcLogged{w}, Audit: aud{w}, ArtifactDir: w.dir,
		Health: func(context.Context, workspace.ID) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.log = append(w.log, "health")
			if w.healthN < len(w.health) {
				e := w.health[w.healthN]
				w.healthN++
				return e
			}
			return nil
		}, HealthWait: 300 * time.Millisecond, HealthEvery: 5 * time.Millisecond, Now: func() time.Time { return w.now }})
	return w
}

func (w *world) add(id workspace.ID, st workspace.Status, since time.Duration) {
	w.recs[id] = workspace.Record{ID: id, Template: "go-worker", Root: "/srv/p", Status: st, CreatedAt: w.now.Add(-100 * 24 * time.Hour), UpdatedAt: w.now.Add(-since)}
	w.status[id] = st
}

func (w *world) has(prefix string) int {
	n := 0
	for _, l := range w.log {
		if strings.HasPrefix(l, prefix) {
			n++
		}
	}
	return n
}

func (w *world) status_(id workspace.ID) workspace.Status { return w.recs[id].Status }

func wantReason(t *testing.T, err error, code, reason string) {
	t.Helper()
	var we *workspace.Error
	if !errors.As(err, &we) || we.Code != code || we.Reason != reason {
		t.Fatalf("want %s %s, got %v", code, reason, err)
	}
}

// ---- idle stop (6.1) ---------------------------------------------------------------------------------------------------------------------------------------

func TestAWorkspaceIdleForTheConfiguredMinutesIsStoppedAndOneTransitionIsAudited(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.add(wsA, workspace.StatusRunning, 2*time.Hour)
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.has("stop") != 1 || w.status_(wsA) != workspace.StatusStopped {
		t.Fatalf("log %v status %s", w.log, w.status_(wsA))
	}
	// one intent line before the stop and one outcome line after it, same transition, a closed reason
	if len(w.audit) != 2 || w.audit[0] != "attempt stop  idle_stop" || w.audit[1] != "result stop done idle_stop" {
		t.Fatalf("audit %q", w.audit)
	}
	if i := indexOf(w.log, "audit attempt stop"); i < 0 || i > indexOf(w.log, "stop") {
		t.Fatalf("the intent line must come before the stop: %v", w.log)
	}
}

func indexOf(l []string, s string) int {
	for i, x := range l {
		if x == s {
			return i
		}
	}
	return -1
}

func TestTheIdleClockStartsAtTheLastActivityAndAnyNewExecutionResetsIt(t *testing.T) {
	for name, c := range map[string]struct {
		since, lastActive time.Duration
		stop              bool
	}{
		"idle 59 minutes since the start":                  {59 * time.Minute, 0, false},
		"exactly the configured minutes":                   {60 * time.Minute, 0, true},
		"started long ago, active 30 minutes ago":          {5 * time.Hour, 30 * time.Minute, false},
		"started long ago, last active exactly 60 min ago": {5 * time.Hour, 60 * time.Minute, true},
		"started long ago, active a minute ago":            {5 * time.Hour, time.Minute, false},
		"activity in the future (a skewed clock)":          {5 * time.Hour, -10 * time.Minute, false},
	} {
		w := newWorld(t, Config{IdleStopMinutes: 60})
		w.add(wsA, workspace.StatusRunning, c.since)
		if c.lastActive != 0 {
			w.act[wsA] = Activity{LastActive: w.now.Add(-c.lastActive)}
		}
		if err := w.m.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := w.has("stop") == 1; got != c.stop {
			t.Errorf("%s: stopped=%v want %v", name, got, c.stop)
		}
	}
}

func TestAnythingTheBridgeStillHoldsBlocksTheStopAndTheAuditSaysWhat(t *testing.T) {
	for name, c := range map[string]struct {
		a   Activity
		why string
	}{
		"a running execution":                 {Activity{Running: 1}, HeldRun},
		"a submitting execution":              {Activity{Submitting: 1}, HeldRun},
		"an execution waiting for permission": {Activity{WaitingForPermission: 2}, HeldRun},
		"an unknown execution":                {Activity{Unknown: 1}, HeldRun},
		"a held guard with no execution":      {Activity{GuardHeld: true}, HeldGuard},
		"everything at once":                  {Activity{Running: 1, Submitting: 1, WaitingForPermission: 1, Unknown: 1, GuardHeld: true}, HeldRun},
	} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusRunning, 48*time.Hour)
		w.act[wsA] = c.a
		for i := 0; i < 3; i++ { // three ticks, one line: the same reason is said once
			if err := w.m.Tick(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		wantLines := 1
		if c.why == HeldRun {
			wantLines = 0 // a run is activity, not quiet: the audit does not say "quiet and held" of it (FIX-2140 P2-2)
		}
		if w.has("stop") != 0 || w.status_(wsA) != workspace.StatusRunning || len(w.audit) != wantLines || wantLines == 1 && w.audit[0] != "refused idle_hold refused "+c.why {
			t.Errorf("%s: stopped (%v, %q)", name, w.log, w.audit)
		}
	}
}

// LIVE-23-D (task #2122), LIVE-6: a workspace held in use says why in the audit, once per reason, only when it is quiet past its idle time, and says it again after the hold ended and came back.
func TestAWorkspaceHeldInUseSaysWhyOncePerReasonAndOnlyWhenItIsQuietPastItsIdleTime(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.add(wsA, workspace.StatusRunning, 30*time.Minute) // not quiet long enough: no line
	w.humans[wsA] = 1
	tick := func() {
		t.Helper()
		if err := w.m.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	if len(w.audit) != 0 {
		t.Fatalf("a hold that has not outlasted the idle time was said: %q", w.audit)
	}
	w.now = w.now.Add(40 * time.Minute)
	tick()
	tick()
	if len(w.audit) != 1 || w.audit[0] != "refused idle_hold refused "+HeldAttached {
		t.Fatalf("audit %q", w.audit)
	}
	w.humans[wsA] = 0
	w.reliable = false // the daemon cannot say: another reason, another line
	tick()
	if len(w.audit) != 2 || w.audit[1] != "refused idle_hold refused "+HeldAttachedUnsure {
		t.Fatalf("audit %q", w.audit)
	}
	w.reliable = true
	w.act[wsA] = Activity{LastActive: w.now} // quiet again for a moment: the hold is over, the workspace is not stopped yet
	tick()
	w.reliable = false // the same reason as before the hold ended: said again
	tick()
	if len(w.audit) != 3 || w.audit[2] != "refused idle_hold refused "+HeldAttachedUnsure {
		t.Fatalf("a reason that came back was not said again: %q", w.audit)
	}
	w.reliable = true
	w.act[wsA] = Activity{LastActive: w.now, Running: 1}
	tick()
	if len(w.audit) != 3 {
		t.Fatalf("a run was said to be quiet and held: %q", w.audit)
	}
	w.humErr = errors.New("no") // an audit write that fails is tried again, and a failed read of the humans is the unsure reason
	w.act[wsA] = Activity{}
	w.auditErr = map[string]error{"refused idle_hold": errors.New("disk")}
	tick()
	if len(w.audit) != 3 {
		t.Fatalf("a failed write was counted: %q", w.audit)
	}
	w.auditErr = nil
	tick()
	if len(w.audit) != 4 || w.audit[3] != "refused idle_hold refused "+HeldAttachedUnsure {
		t.Fatalf("audit %q", w.audit)
	}
}

// LIVE-23-D question 1: a rc.23 workspace with a process left behind is stopped after LeftoverIdleMinutes (240) of quiet, and after a Bridge restart, which forgets the count and the activity (both are
// in the Bridge's memory), by the record's own clock and the configured idle time. A dev server nobody asked for is not held for ever either way.
func TestAWorkspaceWithAProcessLeftBehindIsStoppedAfterTheLongTimeAndAfterARestartAfterTheConfiguredOne(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 30})
	w.add(wsA, workspace.StatusRunning, 5*time.Hour)
	w.act[wsA] = Activity{LastActive: w.now.Add(-3 * time.Hour), Left: 1}
	_ = w.m.Tick(context.Background())
	if w.has("stop") != 0 {
		t.Fatalf("stopped after 3 hours with a leftover: %v", w.log)
	}
	w.now = w.now.Add(61 * time.Minute) // 4 hours 1 minute
	_ = w.m.Tick(context.Background())
	if w.has("stop") != 1 {
		t.Fatalf("not stopped after 4 hours: %v", w.log)
	}
	// a restart: the evidence is empty, the record says when it last changed
	w2 := newWorld(t, Config{IdleStopMinutes: 30})
	w2.add(wsA, workspace.StatusRunning, 40*time.Minute)
	w2.act[wsA] = Activity{}
	_ = w2.m.Tick(context.Background())
	if w2.has("stop") != 1 {
		t.Fatalf("a restarted Bridge did not stop a workspace quiet by the record for 40 minutes: %v", w2.log)
	}
}

func TestAnAttachedHumanOrAnUnreadableEvidenceBlocksTheStop(t *testing.T) {
	for name, set := range map[string]func(*world){
		"a human attached (an exec the runner did not start)": func(w *world) { w.humans[wsA] = 1 },
		"the exec list is not reliable":                       func(w *world) { w.reliable = false },
		"the exec list cannot be read":                        func(w *world) { w.humErr = errors.New("daemon down") },
		"the Bridge's own evidence cannot be read":            func(w *world) { w.actErr = errors.New("manager down") },
	} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusRunning, 48*time.Hour)
		set(w)
		_ = w.m.Tick(context.Background())
		if w.has("stop") != 0 || w.status_(wsA) != workspace.StatusRunning {
			t.Errorf("%s: stopped (%v)", name, w.log)
		}
	}
	// without a Humans source nothing can be said about attached humans: no automatic stop
	w := newWorld(t, Config{})
	w.m = New(Deps{Config: Config{IdleStopMinutes: 60, WorkspaceStartPerHour: 1, ArtifactMaxBytes: 1 << 20}, Controls: ctl{w}, Records: recs{w}, Evidence: evid{w}, Sessions: sess{w}, Audit: aud{w}, ArtifactDir: w.dir, Now: func() time.Time { return w.now }})
	w.add(wsA, workspace.StatusRunning, 48*time.Hour)
	_ = w.m.Tick(context.Background())
	if w.has("stop") != 0 {
		t.Error("stopped without any evidence about humans")
	}
}

func TestTheDaemonsWordDecidesNotTheRecord(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 48*time.Hour)
	w.status[wsA] = workspace.StatusStopped // already stopped behind the record's back
	_ = w.m.Tick(context.Background())
	if w.has("stop") != 0 {
		t.Errorf("a stop was sent to a container the daemon says is stopped: %v", w.log)
	}
}

func TestAuditFailsClosedAndAFailedStopIsReported(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 48*time.Hour)
	w.auditErr["attempt"] = errors.New("journal latched")
	_ = w.m.Tick(context.Background())
	if w.has("stop") != 0 {
		t.Fatalf("a transition ran with no intent line: %v", w.log)
	}
	w = newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 48*time.Hour)
	w.stopErr = errors.New("daemon refused")
	_ = w.m.Tick(context.Background())
	if len(w.audit) != 2 || w.audit[1] != "result stop failed stop_failed" {
		t.Fatalf("audit %q", w.audit)
	}
	if w.status_(wsA) != workspace.StatusRunning {
		t.Fatalf("status %s", w.status_(wsA))
	}
}

func TestOneWorkspaceCannotHideAnother(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, 48*time.Hour)
	const wsB workspace.ID = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	w.add(wsB, workspace.StatusRunning, 48*time.Hour)
	w.act[wsA] = Activity{Unknown: 1}
	_ = w.m.Tick(context.Background())
	if w.status_(wsA) != workspace.StatusRunning || w.status_(wsB) != workspace.StatusStopped {
		t.Fatalf("A %s B %s", w.status_(wsA), w.status_(wsB))
	}
}

// ---- autostart (6.2) ---------------------------------------------------------------------------------------------------------------------------------------

func TestAPromptToAStoppedWorkspaceStartsItAndIsSentOnlyAfterTheHealthCheck(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.health = []error{errors.New("not yet"), errors.New("not yet")}
	sent := 0
	err := w.m.Prompt(context.Background(), wsA, func(context.Context) error {
		w.note("send")
		sent++
		return nil
	})
	if err != nil || sent != 1 {
		t.Fatalf("err %v sent %d", err, sent)
	}
	iStart, iSend := indexOf(w.log, "start"), indexOf(w.log, "send")
	firstOK := -1
	healths := 0
	for i, l := range w.log {
		if l == "health" {
			healths++
			if healths == 3 {
				firstOK = i
			}
		}
	}
	if iStart < 0 || firstOK < iStart || iSend < firstOK {
		t.Fatalf("order: %v (the prompt must follow the first healthy answer)", w.log)
	}
	if w.status_(wsA) != workspace.StatusRunning {
		t.Fatalf("status %s", w.status_(wsA))
	}
	if len(w.audit) != 2 || w.audit[0] != "attempt start  autostart" || w.audit[1] != "result start done autostart" {
		t.Fatalf("audit %q", w.audit)
	}
}

func TestAnAutostartThatIsNotHealthySendsNoPrompt(t *testing.T) {
	for name, set := range map[string]func(*world){
		"the health check never says yes": func(w *world) {
			w.health = []error{errors.New("a"), errors.New("b"), errors.New("c"), errors.New("d"), errors.New("e"), errors.New("f"), errors.New("g"), errors.New("h"), errors.New("i"), errors.New("j")}
		},
		"the start itself fails":        func(w *world) { w.startErr = errors.New("daemon refused") },
		"no health check is configured": func(w *world) { w.m.d.Health = nil },
	} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusStopped, time.Hour)
		set(w)
		if name == "the health check never says yes" {
			w.m.d.Health = func(context.Context, workspace.ID) error { w.note("health"); return errors.New("down") }
		}
		sent := 0
		err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { sent++; return nil })
		wantReason(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
		if sent != 0 {
			t.Errorf("%s: a prompt was sent to a workspace that is not healthy", name)
		}
		if strings.Contains(err.Error(), "daemon refused") {
			t.Errorf("%s: the cause leaked: %v", name, err)
		}
		if name != "no health check is configured" && w.status_(wsA) != workspace.StatusFailed && name != "the start itself fails" {
			t.Errorf("%s: the record says %s, not failed", name, w.status_(wsA))
		}
	}
}

func TestTheHealthWaitIsBounded(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.m.d.Health = func(ctx context.Context, _ workspace.ID) error { <-ctx.Done(); return ctx.Err() }
	w.m.d.HealthWait = 150 * time.Millisecond
	began := time.Now()
	err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { t.Error("sent"); return nil })
	wantReason(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if time.Since(began) > 3*time.Second {
		t.Fatalf("waited %v", time.Since(began))
	}
}

func TestAPromptToARunningWorkspaceStartsNothingAndAPromptToADormantOneIsForbidden(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusRunning, time.Hour)
	sent := 0
	if err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { sent++; return nil }); err != nil || sent != 1 || w.has("start") != 0 || w.has("health") != 0 {
		t.Fatalf("running: err %v sent %d log %v", err, sent, w.log)
	}
	const wsB workspace.ID = "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	w.add(wsB, workspace.StatusDormant, 24*time.Hour)
	err := w.m.Prompt(context.Background(), wsB, func(context.Context) error { sent++; return nil })
	wantReason(t, err, workspace.CodeForbidden, ReasonDormant)
	if sent != 1 || w.has("start") != 0 {
		t.Fatalf("a dormant workspace was started or prompted: %v", w.log)
	}
	for _, st := range []workspace.Status{workspace.StatusFailed, workspace.StatusCreating, workspace.StatusUnknown, workspace.StatusDeleted} {
		w.add(wsB, st, time.Hour)
		err := w.m.Prompt(context.Background(), wsB, func(context.Context) error { sent++; return nil })
		wantReason(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	}
	if sent != 1 {
		t.Fatal("a prompt went to a workspace that is neither running nor stopped")
	}
	err = w.m.Prompt(context.Background(), "ws_cccccccccccccccccccccccccc", func(context.Context) error { sent++; return nil })
	wantReason(t, err, workspace.CodeForbidden, workspace.ReasonUnknown)
}

func TestTheStartsPerHourAreCappedAndTheWindowSlides(t *testing.T) {
	w := newWorld(t, Config{WorkspaceStartPerHour: 2})
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		w.add(wsA, workspace.StatusStopped, time.Hour)
		if err := w.m.Prompt(ctx, wsA, func(context.Context) error { return nil }); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
	w.add(wsA, workspace.StatusStopped, time.Hour)
	starts := w.has("start")
	err := w.m.Prompt(ctx, wsA, func(context.Context) error { t.Error("sent"); return nil })
	wantReason(t, err, workspace.CodeUpstream, workspace.ReasonQuota)
	// FIX-2142 (P2-2 of #2156): the start cap says it is the start cap, with its number, never the count or disk bound
	var we *workspace.Error
	if !errors.As(err, &we) || we.Detail == nil || we.Detail.Quota != reasontext.QuotaStarts || we.Detail.Max != 2 {
		t.Fatalf("the start cap's detail: %+v", we)
	}
	if s := reasontext.Sentence(we.Reason, we.Detail); !strings.Contains(s, "workspace_start_per_hour") || strings.Contains(s, "max_workspaces") || strings.Contains(s, "GiB") {
		t.Fatalf("the start cap's sentence: %q", s)
	}
	if w.has("start") != starts {
		t.Fatal("the capped start was sent")
	}
	w.now = w.now.Add(61 * time.Minute)
	if err := w.m.Prompt(ctx, wsA, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("after the hour: %v", err)
	}
}

func TestTwoPromptsToOneStoppedWorkspaceStartItOnce(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.startDelay = 40 * time.Millisecond
	var wg sync.WaitGroup
	var sent int32
	var mu sync.Mutex
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { mu.Lock(); sent++; mu.Unlock(); return nil }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if w.has("start") != 1 || sent != 4 {
		t.Fatalf("starts %d sent %d", w.has("start"), sent)
	}
}

// #1710 P2-1 (task #1732): the idle stop takes the workspace's lock, so it never falls inside a send, even when the evidence has not seen the run yet (lifeSpawner counts a run
// before Prompt, but a stop must not depend on that alone). The send blocks; a Tick that finds the workspace idle waits for it and stops only after the send returned.
func TestAnIdleStopNeverFallsInsideASend(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.add(wsA, workspace.StatusRunning, 2*time.Hour) // idle by the clock, and the evidence says nothing runs
	inside, release, sent := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(sent)
		if err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { close(inside); <-release; return nil }); err != nil {
			t.Error(err)
		}
	}()
	<-inside
	ticked := make(chan struct{})
	go func() { defer close(ticked); _ = w.m.Tick(context.Background()) }()
	stops := func() int {
		w.mu.Lock()
		defer w.mu.Unlock()
		n := 0
		for _, l := range w.log {
			if l == "stop" {
				n++
			}
		}
		return n
	}
	select {
	case <-ticked:
		t.Fatal("the idle Tick finished while a send was in progress: it did not wait for the workspace's lock")
	case <-time.After(100 * time.Millisecond):
	}
	if n := stops(); n != 0 {
		t.Fatalf("%d stops while a send was in progress", n)
	}
	close(release)
	<-sent
	<-ticked
}

// ---- dormant (6.1, 6.3) -------------------------------------------------------------------------------------------------------------------------------------

func TestAWorkspaceStoppedLongEnoughIsExportedVerifiedArchivedAndThenDormant(t *testing.T) {
	w := newWorld(t, Config{DormantAfterDays: 14})
	w.add(wsA, workspace.StatusStopped, 15*24*time.Hour)
	w.sessions = 2
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	rec := w.recs[wsA]
	if rec.Status != workspace.StatusDormant || !strings.Contains(rec.Receipt, ":") {
		t.Fatalf("record %+v", rec)
	}
	// the receipt names the export and the manifest hash, and the export verifies against it
	stamp, sha, _ := strings.Cut(rec.Receipt, ":")
	if _, err := Verify(filepath.Join(w.dir, string(wsA), stamp), sha); err != nil {
		t.Fatalf("the recorded export does not verify: %v", err)
	}
	if x, ar, res := indexOf(w.log, "export"), indexOf(w.log, "archive"), indexOf(w.log, "audit result dormant"); x < 0 || ar < x || res < ar {
		t.Fatalf("order: %v (export, then archive of the sessions, then the line)", w.log)
	}
	if w.sessions != 0 {
		t.Fatal("sessions are still unarchived")
	}
	if len(w.audit) != 2 || w.audit[0] != "attempt dormant  dormant_after_days" || w.audit[1] != "result dormant done dormant_after_days" {
		t.Fatalf("audit %q", w.audit)
	}
}

func TestADormantTransitionWaitsForTheDaysAndTheOperatorsSwitch(t *testing.T) {
	for name, c := range map[string]struct {
		days  int
		since time.Duration
		want  bool
	}{
		"off (0 days)":     {0, 400 * 24 * time.Hour, false},
		"13 days of 14":    {14, 13 * 24 * time.Hour, false},
		"exactly 14 days":  {14, 14 * 24 * time.Hour, true},
		"1 day configured": {1, 25 * time.Hour, true},
		"1 day, 23 hours":  {1, 23 * time.Hour, false},
	} {
		w := newWorld(t, Config{DormantAfterDays: c.days})
		w.add(wsA, workspace.StatusStopped, c.since)
		_ = w.m.Tick(context.Background())
		if got := w.status_(wsA) == workspace.StatusDormant; got != c.want {
			t.Errorf("%s: dormant=%v want %v", name, got, c.want)
		}
	}
}

func TestWhatBlocksAStopBlocksEveryLaterTransition(t *testing.T) {
	for name, set := range map[string]func(*world){
		"an unknown execution":    func(w *world) { w.act[wsA] = Activity{Unknown: 1} },
		"a held guard":            func(w *world) { w.act[wsA] = Activity{GuardHeld: true} },
		"a running execution":     func(w *world) { w.act[wsA] = Activity{Running: 1} },
		"an attached human":       func(w *world) { w.humans[wsA] = 1 },
		"an unreliable exec list": func(w *world) { w.reliable = false },
		"unreadable evidence":     func(w *world) { w.actErr = errors.New("x") },
		"the daemon says it runs": func(w *world) { w.status[wsA] = workspace.StatusRunning },
	} {
		w := newWorld(t, Config{DormantAfterDays: 14})
		w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
		set(w)
		_ = w.m.Tick(context.Background())
		if w.status_(wsA) != workspace.StatusStopped || w.has("export") != 0 || w.has("archive") != 0 {
			t.Errorf("%s: went on (%v, %s)", name, w.log, w.status_(wsA))
		}
	}
}

func TestAnExportOverTheBoundOrThatDoesNotVerifyKeepsTheWorkspaceStopped(t *testing.T) {
	w := newWorld(t, Config{DormantAfterDays: 14, ArtifactMaxBytes: 100})
	w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	w.src = src("big", strings.Repeat("x", 500))
	w.sessions = 1
	_ = w.m.Tick(context.Background())
	if w.status_(wsA) != workspace.StatusStopped || w.has("archive") != 0 || w.sessions != 1 {
		t.Fatalf("over the bound: %s %v", w.status_(wsA), w.log)
	}
	if len(w.audit) != 2 || w.audit[1] != "result dormant failed export_over_bound" {
		t.Fatalf("audit %q", w.audit)
	}
	if es, _ := os.ReadDir(filepath.Join(w.dir, string(wsA))); len(es) != 0 {
		t.Fatalf("an export over the bound left %v", es)
	}
	// a source that fails: stopped, no archive, a closed reason, no text of the failure
	w = newWorld(t, Config{DormantAfterDays: 14})
	w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	w.src.err = errors.New("git: fatal: /secret/path")
	_ = w.m.Tick(context.Background())
	if w.status_(wsA) != workspace.StatusStopped || w.has("archive") != 0 || len(w.audit) != 2 || w.audit[1] != "result dormant failed export_failed" {
		t.Fatalf("%s %v %q", w.status_(wsA), w.log, w.audit)
	}
	for _, l := range w.audit {
		if strings.Contains(l, "secret") {
			t.Fatalf("the failure's text is in the audit: %q", l)
		}
	}
}

func TestAnExportThatFailsToVerifyIsNeverTrusted(t *testing.T) {
	w := newWorld(t, Config{DormantAfterDays: 14})
	w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	// a source that rewrites the first file of the export while it is still being made: the manifest holds the hash of what was streamed, the disk holds something else
	w.override = &tamper{inner: src("a.diff", "AAAA", "b.tar", "BBBB"), dir: filepath.Join(w.dir, string(wsA))}
	w.sessions = 1
	_ = w.m.Tick(context.Background())
	if w.status_(wsA) != workspace.StatusStopped || w.has("archive") != 0 {
		t.Fatalf("a tampered export was trusted: %s %v", w.status_(wsA), w.log)
	}
	if len(w.audit) != 2 || w.audit[1] != "result dormant failed export_unverified" {
		t.Fatalf("audit %q", w.audit)
	}
}

// tamper rewrites a file of the export, which lives in a directory of its own under dir, right after the exporter emitted everything.
type tamper struct {
	inner Source
	dir   string
}

func (tp *tamper) Export(ctx context.Context, id workspace.ID, emit func(Item) error) (NotKept, error) {
	nk, err := tp.inner.Export(ctx, id, emit)
	es, _ := os.ReadDir(tp.dir)
	for _, e := range es {
		_ = os.WriteFile(filepath.Join(tp.dir, e.Name(), "a.diff"), []byte("AAAB"), 0o600)
	}
	return nk, err
}

func TestWakeUnarchivesAndStartsAndOnlyADormantWorkspace(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusDormant, 30*24*time.Hour)
	w.status[wsA] = workspace.StatusStopped
	if err := w.m.Wake(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	if w.status_(wsA) != workspace.StatusRunning || indexOf(w.log, "unarchive") < 0 || indexOf(w.log, "start") < indexOf(w.log, "unarchive") {
		t.Fatalf("status %s log %v", w.status_(wsA), w.log)
	}
	if indexOf(w.log, "health") < indexOf(w.log, "start") || indexOf(w.log, "health") < 0 {
		t.Fatalf("no health check after the wake: %v", w.log)
	}
	if err := w.m.Wake(context.Background(), wsA); err == nil {
		t.Fatal("a running workspace was woken")
	}
	if err := w.m.Wake(context.Background(), "ws_cccccccccccccccccccccccccc"); err == nil {
		t.Fatal("an unknown workspace was woken")
	}
}

// ---- delete candidates (6.2, 6.3): reported, never deleted ------------------------------------------------------------------------------------------------------

func dormantWithExport(t *testing.T, w *world, stashes int) {
	t.Helper()
	w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	w.src.stashes = stashes
	w.m.d.Config.DormantAfterDays = 14
	w.m.d.Config.DeleteAfterDays = 30
	_ = w.m.Tick(context.Background())
	if w.status_(wsA) != workspace.StatusDormant {
		t.Fatalf("not dormant: %s %v", w.status_(wsA), w.log)
	}
	r := w.recs[wsA]
	r.UpdatedAt = w.now.Add(-40 * 24 * time.Hour) // dormant for 40 days
	w.recs[wsA] = r
}

func TestAWorkspaceWithStashesIsNeverACandidateAndIsReported(t *testing.T) {
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 2)
	c, err := w.m.Candidates(context.Background())
	if err != nil || len(c) != 1 || c[0].Eligible || c[0].Reason != "stashes" {
		t.Fatalf("candidates %+v %v", c, err)
	}
}

func TestACandidateNeedsTheSwitchTheAgeTheVerifiedExportAndArchivedSessions(t *testing.T) {
	w := newWorld(t, Config{})
	dormantWithExport(t, w, 0)
	c, err := w.m.Candidates(context.Background())
	if err != nil || len(c) != 1 || !c[0].Eligible || c[0].Reason != "" {
		t.Fatalf("candidates %+v %v", c, err)
	}
	// delete_after_days off: nobody
	w.m.d.Config.DeleteAfterDays = 0
	if c, _ := w.m.Candidates(context.Background()); len(c) != 0 {
		t.Fatalf("delete is off: %+v", c)
	}
	w.m.d.Config.DeleteAfterDays = 30
	// too young
	r := w.recs[wsA]
	r.UpdatedAt = w.now.Add(-29 * 24 * time.Hour)
	w.recs[wsA] = r
	if c, _ := w.m.Candidates(context.Background()); len(c) != 0 {
		t.Fatalf("29 days of 30: %+v", c)
	}
	r.UpdatedAt = w.now.Add(-40 * 24 * time.Hour)
	w.recs[wsA] = r
	// a session that is not archived
	w.sessions = 1
	if c, _ := w.m.Candidates(context.Background()); len(c) != 1 || c[0].Eligible || c[0].Reason != "sessions_not_archived" {
		t.Fatalf("%+v", c)
	}
	w.sessions = 0
	// the export changed after the receipt
	stamp, _, _ := strings.Cut(r.Receipt, ":")
	_ = os.WriteFile(filepath.Join(w.dir, string(wsA), stamp, "work.bundle"), []byte("changed"), 0o600)
	if c, _ := w.m.Candidates(context.Background()); len(c) != 1 || c[0].Eligible || c[0].Reason != "export_unverified" {
		t.Fatalf("%+v", c)
	}
	// no receipt at all
	r.Receipt = ""
	w.recs[wsA] = r
	if c, _ := w.m.Candidates(context.Background()); len(c) != 1 || c[0].Eligible || c[0].Reason != "no_receipt" {
		t.Fatalf("%+v", c)
	}
}

func TestTheLifecycleNeverDeletesAnything(t *testing.T) {
	// the Controls interface has no way to delete and no workspace is ever removed from the records; the guard also reads the sources
	for _, f := range []string{"manager.go", "export.go", "types.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, bad := range []string{".Delete(", "Records.Remove", ".Remove(ctx", "RemoveAll(m", "RemoveAll(d.Art"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s calls %q", f, bad)
			}
		}
	}
}

// ---- review #1179 (task #1181) -----------------------------------------------------------------------------------------------------------------------------

func neverHealthy(w *world) {
	w.m.d.Health = func(context.Context, workspace.ID) error { w.note("health"); return errors.New("down") }
}

// F1 (P2), probe P1: a failed health check leaves the record `failed`, and 6.1 says a failed workspace's compute is down: the daemon is told to stop it, and the line says so.
func TestAFailedHealthCheckStopsTheComputeAndTheLineSaysSo(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	neverHealthy(w)
	err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { t.Error("sent"); return nil })
	wantReason(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if w.status[wsA] != workspace.StatusStopped || w.has("stop") != 1 {
		t.Fatalf("the daemon says %s after %d stop(s): the compute of a failed workspace must be down (%v)", w.status[wsA], w.has("stop"), w.log)
	}
	if w.status_(wsA) != workspace.StatusFailed {
		t.Fatalf("the record says %s, not failed (the stop must come before the record is written)", w.status_(wsA))
	}
	if len(w.audit) != 2 || w.audit[1] != "result start failed health_failed" {
		t.Fatalf("audit %q", w.audit)
	}
	// the same Tick later has nothing to stop and nothing to do
	w.now = w.now.Add(72 * time.Hour)
	_ = w.m.Tick(context.Background())
	if w.has("stop") != 1 {
		t.Fatalf("a later Tick stopped again: %v", w.log)
	}
}

func TestIfTheStopFailsToo_TheLineSaysTheComputeIsStillUp(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	neverHealthy(w)
	w.stopErr = errors.New("daemon refused")
	_ = w.m.Prompt(context.Background(), wsA, func(context.Context) error { t.Error("sent"); return nil })
	if w.status[wsA] != workspace.StatusRunning || w.status_(wsA) != workspace.StatusFailed {
		t.Fatalf("daemon %s record %s", w.status[wsA], w.status_(wsA))
	}
	if len(w.audit) != 2 || w.audit[1] != "result start failed health_failed_compute_up" {
		t.Fatalf("audit %q", w.audit)
	}
}

// F1 (P2), probe P3: a record that cannot be written must never let the next prompt skip the health check.
func TestARecordThatCannotBeWrittenNeverLetsTheNextPromptSkipTheHealthCheck(t *testing.T) {
	for name, set := range map[string]func(*world){
		"the stop works (the daemon is down, the record is stale)":    func(w *world) {},
		"the stop fails too (the compute is up, the record is stale)": func(w *world) { w.stopErr = errors.New("daemon refused") },
	} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusStopped, time.Hour)
		neverHealthy(w)
		w.putErr = errors.New("disk full")
		set(w)
		sent := 0
		send := func(context.Context) error { sent++; return nil }
		_ = w.m.Prompt(context.Background(), wsA, send)
		wantLine := "result start failed record_failed"
		if w.stopErr != nil {
			wantLine = "result start failed health_failed_compute_up"
		}
		if got := w.audit[len(w.audit)-1]; got != wantLine {
			t.Fatalf("%s: the outcome line is %q, want %q", name, got, wantLine)
		}
		before := w.has("health")
		if before == 0 || sent != 0 {
			t.Fatalf("%s: first prompt: health %d sent %d", name, before, sent)
		}
		err := w.m.Prompt(context.Background(), wsA, send)
		if sent != 0 {
			t.Fatalf("%s: the second prompt reached the workspace with no passed health check (err %v, log %v)", name, err, w.log)
		}
		if w.has("health") <= before {
			t.Fatalf("%s: the second prompt made no health check (%d, then %d)", name, before, w.has("health"))
		}
		// once the health check passes, the flag is gone and the prompt is sent, with no further check
		w.m.d.Health = func(context.Context, workspace.ID) error { w.note("health"); return nil }
		w.putErr, w.stopErr = nil, nil
		if err := w.m.Prompt(context.Background(), wsA, send); err != nil || sent != 1 {
			t.Fatalf("%s: after the health passes: err %v sent %d", name, err, sent)
		}
		h := w.has("health")
		if err := w.m.Prompt(context.Background(), wsA, send); err != nil || sent != 2 || w.has("health") != h {
			t.Fatalf("%s: a healthy workspace was checked again or not prompted: err %v sent %d health %d->%d", name, err, sent, h, w.has("health"))
		}
	}
}

// F1 (c): a record that says stopped or failed while the daemon says running is not a workspace to send to without a health check.
func TestARecordThatSaysStoppedWhileTheDaemonSaysRunningIsCheckedBeforeAnyPrompt(t *testing.T) {
	for _, st := range []workspace.Status{workspace.StatusStopped} {
		w := newWorld(t, Config{})
		w.add(wsA, st, time.Hour)
		w.status[wsA] = workspace.StatusRunning // started behind the record's back
		sent := 0
		if err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { sent++; return nil }); err != nil || sent != 1 {
			t.Fatalf("%s: err %v sent %d", st, err, sent)
		}
		if i, h := indexOf(w.log, "health"), indexOf(w.log, "stop"); i < 0 || h >= 0 {
			t.Fatalf("%s: health %d, stop %d: a running workspace of a stale record is health-checked, not restarted: %v", st, i, h, w.log)
		}
		if w.has("start") != 0 {
			t.Fatalf("%s: started a running workspace: %v", st, w.log)
		}
		if w.status_(wsA) != workspace.StatusRunning {
			t.Fatalf("%s: the record was not corrected: %s", st, w.status_(wsA))
		}
		w = newWorld(t, Config{})
		w.add(wsA, st, time.Hour)
		w.status[wsA] = workspace.StatusRunning
		neverHealthy(w)
		sent = 0
		err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { sent++; return nil })
		wantReason(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
		if sent != 0 || w.has("stop") != 1 || w.status_(wsA) != workspace.StatusFailed {
			t.Fatalf("%s: unhealthy: sent %d stop %d record %s", st, sent, w.has("stop"), w.status_(wsA))
		}
	}
	// a failed record never gets a prompt, whatever the daemon says
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusFailed, time.Hour)
	w.status[wsA] = workspace.StatusRunning
	err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { t.Error("sent"); return nil })
	wantReason(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
}

// F5: the evidence is read again just before the stop, after the intent line.
func TestTheEvidenceIsReadAgainJustBeforeTheStop(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.add(wsA, workspace.StatusRunning, 48*time.Hour)
	w.actSeq = []Activity{{}, {Running: 1}} // idle when looked at, an execution by the time the stop would go out
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.has("stop") != 0 || w.status_(wsA) != workspace.StatusRunning {
		t.Fatalf("stopped a workspace that had become busy: %v", w.log)
	}
	if len(w.audit) != 2 || w.audit[1] != "result stop failed became_busy" {
		t.Fatalf("audit %q", w.audit)
	}
}

// F2 (P2), probe P2: a dormant attempt that fails after the export keeps one verified export and the next attempt reuses it.
func tickAt(w *world, n int) {
	for i := 0; i < n; i++ {
		w.now = w.now.Add(time.Minute)
		_ = w.m.Tick(context.Background())
	}
}

func exportDirs(t *testing.T, w *world) []string {
	es, err := os.ReadDir(filepath.Join(w.dir, string(wsA)))
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func TestADormantAttemptThatFailsAfterTheExportReusesItNextTime(t *testing.T) {
	for name, set := range map[string]struct {
		fail  func(*world)
		heal  func(*world)
		audit string
	}{
		"the archive fails":            {func(w *world) { w.archiveErr = errors.New("archive_per_hour") }, func(w *world) { w.archiveErr = nil }, "result dormant failed archive_failed"},
		"the record cannot be written": {func(w *world) { w.putErr = errors.New("disk full") }, func(w *world) { w.putErr = nil }, "result dormant failed record_failed"},
	} {
		w := newWorld(t, Config{DormantAfterDays: 14})
		w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
		w.sessions = 2
		set.fail(w)
		tickAt(w, 5)
		d := exportDirs(t, w)
		if len(d) != 1 {
			t.Fatalf("%s: 5 Ticks left %d exports %v: one pending export per workspace", name, len(d), d)
		}
		if got := w.audit[len(w.audit)-1]; got != set.audit {
			t.Fatalf("%s: last line %q", name, got)
		}
		if w.has("export") != 1 {
			t.Fatalf("%s: the source was asked %d times", name, w.has("export"))
		}
		set.heal(w)
		tickAt(w, 1)
		if w.status_(wsA) != workspace.StatusDormant {
			t.Fatalf("%s: not dormant: %s %v", name, w.status_(wsA), w.audit)
		}
		stamp, sha, _ := strings.Cut(w.recs[wsA].Receipt, ":")
		if stamp != d[0] || len(exportDirs(t, w)) != 1 {
			t.Fatalf("%s: the receipt names %s, the pending export was %s, dirs %v", name, stamp, d[0], exportDirs(t, w))
		}
		if _, err := Verify(filepath.Join(w.dir, string(wsA), stamp), sha); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if w.has("export") != 1 {
			t.Fatalf("%s: the source was asked again after the heal", name)
		}
	}
}

func TestAPendingExportThatNoLongerVerifiesIsNeverTrustedOrReused(t *testing.T) {
	w := newWorld(t, Config{DormantAfterDays: 14})
	w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	w.archiveErr = errors.New("archive_per_hour")
	tickAt(w, 1)
	d := exportDirs(t, w)
	if len(d) != 1 {
		t.Fatalf("exports %v", d)
	}
	_ = os.WriteFile(filepath.Join(w.dir, string(wsA), d[0], "work.bundle"), []byte("changed"), 0o600)
	w.archiveErr = nil
	tickAt(w, 1)
	if w.status_(wsA) != workspace.StatusDormant {
		t.Fatalf("not dormant: %s %q", w.status_(wsA), w.audit)
	}
	stamp, _, _ := strings.Cut(w.recs[wsA].Receipt, ":")
	if stamp == d[0] {
		t.Fatal("the tampered export became the receipt")
	}
	if got := exportDirs(t, w); len(got) != 2 {
		t.Fatalf("exports %v: the tampered one stays (nothing is deleted by a timer) and a new one is made", got)
	}
	if b, _ := os.ReadFile(filepath.Join(w.dir, string(wsA), d[0], "work.bundle")); string(b) != "changed" {
		t.Fatalf("the old export was touched: %q", b)
	}
}

func TestAnExportThatDidNotVerifyIsNotMadeAgainEveryTick(t *testing.T) {
	w := newWorld(t, Config{DormantAfterDays: 14})
	w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	w.override = &tamper{inner: src("a.diff", "AAAA"), dir: filepath.Join(w.dir, string(wsA))}
	tickAt(w, 5)
	if d := exportDirs(t, w); len(d) != 1 {
		t.Fatalf("5 Ticks with an export that does not verify left %d: %v", len(d), d)
	}
	if len(w.audit) != 2 || w.audit[1] != "result dormant failed export_unverified" {
		t.Fatalf("audit %q: one attempt, one line pair", w.audit)
	}
	if w.status_(wsA) != workspace.StatusStopped || w.has("archive") != 0 {
		t.Fatalf("%s %v", w.status_(wsA), w.log)
	}
}

func TestAfterADormantTheNextExportIsANewOne(t *testing.T) {
	w := newWorld(t, Config{DormantAfterDays: 14})
	w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	tickAt(w, 1)
	if w.status_(wsA) != workspace.StatusDormant {
		t.Fatal("not dormant")
	}
	first := exportDirs(t, w)
	// woken, stopped and idle for long again: a new export, the old one stays
	if err := w.m.Wake(context.Background(), wsA); err != nil {
		t.Fatal(err)
	}
	r := w.recs[wsA]
	r.Status, r.UpdatedAt = workspace.StatusStopped, w.now.Add(-30*24*time.Hour)
	w.recs[wsA] = r
	w.status[wsA] = workspace.StatusStopped
	tickAt(w, 1)
	if got := exportDirs(t, w); len(got) != 2 || got[0] != first[0] {
		t.Fatalf("exports %v after %v", got, first)
	}
}

func TestAnExportSurvivesEveryFailureAfterItWasMade(t *testing.T) {
	for name, set := range map[string]func(*world){
		"archive_failed": func(w *world) { w.archiveErr = errors.New("x") },
		"record_failed":  func(w *world) { w.putErr = errors.New("x") },
		"export_unverified": func(w *world) {
			w.override = &tamper{inner: src("a.diff", "AAAA"), dir: filepath.Join(w.dir, string(wsA))}
		},
	} {
		w := newWorld(t, Config{DormantAfterDays: 14})
		w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
		set(w)
		tickAt(w, 2)
		d := exportDirs(t, w)
		if len(d) != 1 {
			t.Fatalf("%s: %v", name, d)
		}
		for _, f := range []string{"manifest.json", "a.diff"} {
			if name != "export_unverified" || f != "a.diff" {
				if _, err := os.Lstat(filepath.Join(w.dir, string(wsA), d[0], f)); name != "export_unverified" && err != nil && f == "manifest.json" {
					t.Errorf("%s: %s is gone: %v", name, f, err)
				}
			}
		}
		if _, err := os.Lstat(filepath.Join(w.dir, string(wsA), d[0], "manifest.json")); err != nil {
			t.Errorf("%s: the manifest is gone: %v", name, err)
		}
	}
}

// ---- review #1182 (task #1183) -----------------------------------------------------------------------------------------------------------------------------

func bundleOf(t *testing.T, w *world, stamp string) string {
	b, err := os.ReadFile(filepath.Join(w.dir, string(wsA), stamp, "work.bundle"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// a week of work after the start: the source now exports something else
func newWork(w *world) { w.src = src("work.bundle", "B-AFTER-A-WEEK-OF-WORK", "tree.diff", "D") }

// stopAfterWork runs the idle stop of a started workspace.
func stopAfterWork(t *testing.T, w *world) {
	t.Helper()
	w.now = w.now.Add(2 * time.Hour)
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.status_(wsA) != workspace.StatusStopped {
		t.Fatalf("not stopped: %s %v", w.status_(wsA), w.log)
	}
}

// G1 (P2), B's probe N1: a pending export belongs to one stopped period. After the workspace was started again and worked, the next dormant attempt makes a new export.
func TestAPendingExportIsNeverReusedAfterTheWorkspaceWasStarted(t *testing.T) {
	for name, keep := range map[string]bool{
		"the record changes with a start (the binding to the record catches it)":      false,
		"the record does not change (only the manager's own forgetting can catch it)": true,
	} {
		w := newWorld(t, Config{DormantAfterDays: 14})
		w.keepUpdated = keep
		w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
		w.archiveErr = errors.New("archive_per_hour")
		tickAt(w, 1)
		first := exportDirs(t, w)
		if len(first) != 1 {
			t.Fatalf("%s: %v", name, first)
		}
		w.archiveErr = nil
		// a prompt starts it; it works; the source now has more
		if err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { return nil }); err != nil {
			t.Fatal(err)
		}
		newWork(w)
		stopAfterWork(t, w)
		w.now = w.now.Add(15 * 24 * time.Hour)
		if err := w.m.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if w.status_(wsA) != workspace.StatusDormant {
			t.Fatalf("%s: not dormant: %s %q", name, w.status_(wsA), w.audit)
		}
		stamp, _, _ := strings.Cut(w.recs[wsA].Receipt, ":")
		if stamp == first[0] || bundleOf(t, w, stamp) != "B-AFTER-A-WEEK-OF-WORK" {
			t.Fatalf("%s: the receipt names the export of before the work (%s, bundle %q)", name, stamp, bundleOf(t, w, stamp))
		}
		if d := exportDirs(t, w); len(d) != 2 || bundleOf(t, w, first[0]) != "B" {
			t.Fatalf("%s: exports %v: the old one stays untouched and a new one is made", name, d)
		}
	}
}

// the binding to the record alone: a restart nobody told the manager about (the provider started it) changes the record
func TestAPendingExportIsNotReusedWhenTheRecordChangedBehindTheManagersBack(t *testing.T) {
	w := newWorld(t, Config{DormantAfterDays: 14})
	w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	w.archiveErr = errors.New("archive_per_hour")
	tickAt(w, 1)
	first := exportDirs(t, w)
	w.archiveErr = nil
	r := w.recs[wsA]
	r.UpdatedAt = w.now.Add(time.Hour) // started and stopped by someone else; the record moved
	w.recs[wsA] = r
	newWork(w)
	w.now = w.now.Add(30 * 24 * time.Hour)
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	stamp, _, _ := strings.Cut(w.recs[wsA].Receipt, ":")
	if w.status_(wsA) != workspace.StatusDormant || stamp == first[0] || bundleOf(t, w, stamp) != "B-AFTER-A-WEEK-OF-WORK" {
		t.Fatalf("%s %s %q", w.status_(wsA), stamp, w.audit)
	}
}

// the manager's own forgetting alone: nothing in the record tells, but a start went through the manager
func TestAStartThroughTheManagerForgetsThePendingAndTheStuckExport(t *testing.T) {
	// pending
	w := newWorld(t, Config{DormantAfterDays: 14})
	w.keepUpdated = true
	w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	w.archiveErr = errors.New("x")
	tickAt(w, 1)
	w.archiveErr = nil
	if err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	w.m.mu.Lock()
	_, pend := w.m.pending[wsA]
	w.m.mu.Unlock()
	if pend {
		t.Fatal("the pending export survived a start")
	}
	// stuck (an export that did not verify): a start clears it, the next dormant attempt is made
	w2 := newWorld(t, Config{DormantAfterDays: 14})
	w2.keepUpdated = true
	w2.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	w2.override = &tamper{inner: src("a.diff", "AAAA"), dir: filepath.Join(w2.dir, string(wsA))}
	tickAt(w2, 3)
	if len(exportDirs(t, w2)) != 1 || w2.status_(wsA) != workspace.StatusStopped {
		t.Fatalf("exports %v", exportDirs(t, w2))
	}
	w2.override = nil
	if err := w2.m.Prompt(context.Background(), wsA, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	stopAfterWork(t, w2)
	w2.now = w2.now.Add(30 * 24 * time.Hour)
	if err := w2.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w2.status_(wsA) != workspace.StatusDormant {
		t.Fatalf("a start did not clear the stuck export: %s %q", w2.status_(wsA), w2.audit)
	}
}

func TestTheStuckExportIsAlsoBoundToTheRecord(t *testing.T) {
	w := newWorld(t, Config{DormantAfterDays: 14})
	w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	w.override = &tamper{inner: src("a.diff", "AAAA"), dir: filepath.Join(w.dir, string(wsA))}
	tickAt(w, 2)
	w.override = nil
	r := w.recs[wsA]
	r.UpdatedAt = w.now.Add(time.Hour)
	w.recs[wsA] = r
	w.now = w.now.Add(30 * 24 * time.Hour)
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if w.status_(wsA) != workspace.StatusDormant {
		t.Fatalf("a changed record did not clear the stuck export: %s %q", w.status_(wsA), w.audit)
	}
}

// G2 (P3), B's probe N2: a failed recheck of a workspace somebody is using stops nothing and sends nothing.
func TestAFailedRecheckNeverStopsTheComputeUnderAHumanOrAnExecution(t *testing.T) {
	for name, set := range map[string]func(*world){
		"an attached human":            func(w *world) { w.humans[wsA] = 1 },
		"a running execution":          func(w *world) { w.act[wsA] = Activity{Running: 1} },
		"a held guard":                 func(w *world) { w.act[wsA] = Activity{GuardHeld: true} },
		"an unknown execution":         func(w *world) { w.act[wsA] = Activity{Unknown: 1} },
		"an unreliable exec list":      func(w *world) { w.reliable = false },
		"evidence that cannot be read": func(w *world) { w.actErr = errors.New("manager down") },
	} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusStopped, time.Hour)
		w.status[wsA] = workspace.StatusRunning // the daemon says running, the record says stopped
		neverHealthy(w)
		set(w)
		sent := 0
		err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { sent++; return nil })
		wantReason(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
		if sent != 0 || w.has("stop") != 0 || w.status[wsA] != workspace.StatusRunning {
			t.Errorf("%s: sent %d, stops %d, daemon %s", name, sent, w.has("stop"), w.status[wsA])
		}
		if got := w.audit[len(w.audit)-1]; got != "result start failed health_failed_busy" {
			t.Errorf("%s: outcome line %q", name, got)
		}
		// the next prompt is still checked first (the workspace is not proven healthy)
		before := w.has("health")
		_ = w.m.Prompt(context.Background(), wsA, func(context.Context) error { sent++; return nil })
		if sent != 0 || w.has("health") <= before {
			t.Errorf("%s: the next prompt skipped the health check (sent %d)", name, sent)
		}
	}
}

// G2: the busy check is for a workspace that was already running. One the manager has just started is stopped when it is not healthy, whatever the evidence says (6.1).
func TestAFreshStartThatIsNotHealthyIsStoppedWhateverTheEvidenceSays(t *testing.T) {
	w := newWorld(t, Config{})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.act[wsA] = Activity{Unknown: 1}
	w.humans[wsA] = 1
	neverHealthy(w)
	_ = w.m.Prompt(context.Background(), wsA, func(context.Context) error { t.Error("sent"); return nil })
	if w.has("stop") != 1 || w.status[wsA] != workspace.StatusStopped || w.status_(wsA) != workspace.StatusFailed {
		t.Fatalf("stops %d daemon %s record %s", w.has("stop"), w.status[wsA], w.status_(wsA))
	}
	if got := w.audit[len(w.audit)-1]; got != "result start failed health_failed" {
		t.Fatalf("outcome line %q", got)
	}
}

// review #1184 H2 (P3), B's probe N5: a health recheck that finds the workspace in use writes no record, so only the manager's own forgetting can end the stopped period of the
// pending export. Somebody works in the workspace behind the manager's back (the daemon runs it, a human is attached) and stops it again: the dormant that follows must not take
// the export that was made before that work.
func TestARecheckThatWritesNoRecordStillForgetsThePendingExport(t *testing.T) {
	w := newWorld(t, Config{DormantAfterDays: 14})
	w.keepUpdated = true
	w.add(wsA, workspace.StatusStopped, 30*24*time.Hour)
	w.archiveErr = errors.New("archive_per_hour")
	tickAt(w, 1)
	first := exportDirs(t, w)
	if len(first) != 1 {
		t.Fatalf("exports %v", first)
	}
	w.archiveErr = nil
	// the daemon runs it without the manager; a human is attached; the health check fails
	w.status[wsA] = workspace.StatusRunning
	w.humans[wsA] = 1
	neverHealthy(w)
	before := w.recs[wsA]
	err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { t.Error("sent"); return nil })
	wantReason(t, err, workspace.CodeUpstream, workspace.ReasonUnavailable)
	if got := w.audit[len(w.audit)-1]; got != "result start failed health_failed_busy" {
		t.Fatalf("outcome line %q", got)
	}
	if !reflect.DeepEqual(w.recs[wsA], before) { // DeepEqual: the record holds a list since HP2
		t.Fatalf("the busy recheck wrote the record (%v), so the binding to the record would have caught the start", w.recs[wsA])
	}
	// the human works and stops it again
	newWork(w)
	w.humans[wsA] = 0
	w.status[wsA] = workspace.StatusStopped
	w.m.d.Health = nil
	w.now = w.now.Add(30 * 24 * time.Hour)
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	stamp, _, _ := strings.Cut(w.recs[wsA].Receipt, ":")
	if w.status_(wsA) != workspace.StatusDormant || stamp == first[0] || bundleOf(t, w, stamp) != "B-AFTER-A-WEEK-OF-WORK" {
		t.Fatalf("the receipt names the export of before the work: %s %s %q", w.status_(wsA), stamp, w.audit)
	}
	if d := exportDirs(t, w); len(d) != 2 || bundleOf(t, w, first[0]) != "B" {
		t.Fatalf("exports %v: the old one stays untouched and a new one is made", d)
	}
}

// D122: what a work run left behind (a dev server) never makes a workspace busy and never keeps it up for ever: its idle time is the configured one or LeftoverIdleMinutes, whichever
// is longer, counted from its last activity; a stop of the workspace ends what was left and the manager says so.
func (e evid) ForgetLeftover(id workspace.ID) {
	e.w.mu.Lock()
	defer e.w.mu.Unlock()
	a := e.w.act[id]
	a.Left = 0
	e.w.act[id] = a
	e.w.log = append(e.w.log, "forget")
}

func TestAWorkspaceWhoseLastRunLeftProcessesIsIdleStoppedAfterTheLongerIdleTime(t *testing.T) {
	for name, c := range map[string]struct {
		idle       int
		quiet      time.Duration
		left       int
		wantStopAt bool
	}{
		"nothing left, quiet 61 minutes":             {60, 61 * time.Minute, 0, true},
		"a leftover, quiet 61 minutes":               {60, 61 * time.Minute, 2, false},
		"a leftover, quiet 3 hours":                  {60, 3 * time.Hour, 1, false},
		"a leftover, quiet 239 minutes":              {60, 239 * time.Minute, 1, false},
		"a leftover, quiet exactly the limit":        {60, LeftoverIdleMinutes * time.Minute, 1, true},
		"a leftover, quiet 5 hours":                  {60, 5 * time.Hour, 1, true},
		"a longer configured time is not shortened":  {600, 5 * time.Hour, 1, false},
		"a longer configured time still ends it":     {600, 11 * time.Hour, 1, true},
		"a configured day is a day":                  {1440, 25 * time.Hour, 1, true},
		"a leftover and the configured time is less": {10, 11 * time.Minute, 1, false},
	} {
		w := newWorld(t, Config{IdleStopMinutes: c.idle})
		w.add(wsA, workspace.StatusRunning, 48*time.Hour)
		w.act[wsA] = Activity{LastActive: w.now.Add(-c.quiet), Left: c.left}
		if err := w.m.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := w.has("stop") == 1; got != c.wantStopAt {
			t.Errorf("%s: stopped=%v want %v (log %v)", name, got, c.wantStopAt, w.log)
		}
		if c.wantStopAt && c.left > 0 && w.has("forget") != 1 {
			t.Errorf("%s: the stop did not tell the evidence that what was left ended: %v", name, w.log)
		}
	}
}

func TestAnOperatorStopIsNotRefusedForALeftoverAndForgetsIt(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.add(wsA, workspace.StatusRunning, time.Minute)
	w.act[wsA] = Activity{LastActive: w.now, Left: 3}
	if err := w.m.StopNow(context.Background(), wsA); err != nil {
		t.Fatalf("a leftover blocks the operator's stop: %v", err)
	}
	if w.status_(wsA) != workspace.StatusStopped || w.act[wsA].Left != 0 || w.has("forget") != 1 {
		t.Fatalf("status %s, left %d, log %v", w.status_(wsA), w.act[wsA].Left, w.log)
	}
	// a stop that failed forgets nothing
	w2 := newWorld(t, Config{IdleStopMinutes: 60})
	w2.add(wsA, workspace.StatusRunning, 48*time.Hour)
	w2.act[wsA] = Activity{LastActive: w2.now.Add(-48 * time.Hour), Left: 1}
	w2.stopErr = errors.New("daemon says no")
	_ = w2.m.Tick(context.Background())
	if w2.has("forget") != 0 || w2.act[wsA].Left != 1 {
		t.Fatalf("a failed stop forgot the leftover: %v", w2.log)
	}
}

// R1907-C P3-4: a container the manager did not stop (the daemon, a reboot) is started anew by the manager: what a run left in the old one is gone, so the count is forgotten at that start,
// and never at the health re-check of a container that has been running.
func TestAStartOfAStoppedWorkspaceForgetsTheLeftoverAndAHealthRecheckDoesNot(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.act[wsA] = Activity{LastActive: w.now, Left: 2}
	if err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("start: %v", err)
	}
	if w.has("start") != 1 || w.act[wsA].Left != 0 || w.has("forget") != 1 {
		t.Fatalf("log %v left %d", w.log, w.act[wsA].Left)
	}
}

// The health re-check of a container that has been running (the record says otherwise) is a "start" line too, but nothing started anew: what a run left is still there.
func TestAHealthRecheckOfARunningContainerKeepsTheLeftover(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.add(wsA, workspace.StatusStopped, time.Hour)
	w.status[wsA] = workspace.StatusRunning // the daemon says it runs; the record is behind
	w.act[wsA] = Activity{LastActive: w.now, Left: 2}
	if err := w.m.Prompt(context.Background(), wsA, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("prompt: %v", err)
	}
	if len(w.audit) == 0 || !strings.Contains(strings.Join(w.audit, "|"), "health_recheck") {
		t.Fatalf("the re-check did not run: %q", w.audit)
	}
	if w.act[wsA].Left != 2 || w.has("forget") != 0 {
		t.Fatalf("left %d, log %v", w.act[wsA].Left, w.log)
	}
}

// FIX-2140 P2-1 (review #2147): a Manager with no Evidence holds the workspace (held_no_evidence) and says so; it must not read the evidence for the idle time.
func TestAManagerWithNoEvidenceSaysHeldNoEvidenceAndDoesNotPanic(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.add(wsA, workspace.StatusRunning, 48*time.Hour)
	w.m.d.Evidence = nil
	for i := 0; i < 2; i++ {
		if err := w.m.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if w.has("stop") != 0 || len(w.audit) != 1 || w.audit[0] != "refused idle_hold refused "+HeldNoEvidence {
		t.Fatalf("stopped or wrong line: %v %q", w.log, w.audit)
	}
}

// FIX-2140 P2-2 (review #2147): the clock of idle_hold is the record's (UpdatedAt), which is not activity. A run is activity, never idle: held_run is not said, so "quiet past its idle
// time and still held" is never written for a workspace with a run in it (ADR-038 A6 section 11).
func TestARunInTheWorkspaceIsNeverSaidToBeQuietAndHeld(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.add(wsA, workspace.StatusRunning, 48*time.Hour) // the record is old, the run is current
	w.act[wsA] = Activity{Running: 1}
	for i := 0; i < 3; i++ {
		if err := w.m.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if w.has("stop") != 0 || len(w.audit) != 0 {
		t.Fatalf("a run: %v %q", w.log, w.audit)
	}
	w.act[wsA] = Activity{GuardHeld: true} // a guard is said (it says nothing of activity either way: the record's clock, as ADR-038 A6 section 11 states)
	if err := w.m.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(w.audit) != 1 || w.audit[0] != "refused idle_hold refused "+HeldGuard {
		t.Fatalf("a guard: %q", w.audit)
	}
}

// FIX-2140 P3-1 (review #2147): the memory of what was said is dropped when the workspace is seen not running, so the same reason is said again after a stop and a start.
func TestAHeldReasonIsSaidAgainAfterTheWorkspaceWasStoppedAndStartedAgain(t *testing.T) {
	w := newWorld(t, Config{IdleStopMinutes: 60})
	w.add(wsA, workspace.StatusRunning, 48*time.Hour)
	w.humans[wsA] = 1
	tick := func() {
		t.Helper()
		if err := w.m.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	tick()
	tick()
	if len(w.audit) != 1 {
		t.Fatalf("audit %q", w.audit)
	}
	w.add(wsA, workspace.StatusStopped, 48*time.Hour) // stopped by hand between two ticks
	tick()
	w.add(wsA, workspace.StatusRunning, 48*time.Hour)
	tick()
	if len(w.audit) != 2 || w.audit[1] != "refused idle_hold refused "+HeldAttached {
		t.Fatalf("the same reason after a stop and a start was not said again: %q", w.audit)
	}
}
