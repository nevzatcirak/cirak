package wslife

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 sections 6.1 and 6.2 and the W5 row: idle stop on Cirak's own evidence, autostart with a health check before any prompt, dormancy after a verified export, audit lines,
// and no delete.

type world struct {
	t          *testing.T
	mu         sync.Mutex
	log        []string
	recs       map[workspace.ID]workspace.Record
	status     map[workspace.ID]workspace.Status // the daemon's word
	act        map[workspace.ID]Activity
	actErr     error
	humans     map[workspace.ID]int
	reliable   bool
	humErr     error
	sessions   int // not archived
	archived   int
	audit      []string
	auditErr   map[string]error // "phase transition" -> error
	health     []error          // consumed in order, then nil
	healthN    int
	startErr   error
	startDelay time.Duration // a slow start, so unserialised prompts would overlap
	stopErr    error
	src        *fakeSource
	override   Source // replaces src when set
	now        time.Time
	dir        string
	m          *Manager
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
	r.Status, r.UpdatedAt = workspace.StatusRunning, c.w.now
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
	r.Status, r.UpdatedAt = workspace.StatusStopped, c.w.now
	c.w.recs[id] = r
	return nil
}
func (c ctl) Status(_ context.Context, id workspace.ID) (workspace.Status, error) {
	c.w.mu.Lock()
	defer c.w.mu.Unlock()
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
	r.w.recs[x.ID] = x
	return nil
}

type evid struct{ w *world }

func (e evid) Activity(_ context.Context, id workspace.ID) (Activity, error) {
	return e.w.act[id], e.w.actErr
}

type hum struct{ w *world }

func (h hum) Attached(_ context.Context, id workspace.ID) (int, bool, error) {
	return h.w.humans[id], h.w.reliable, h.w.humErr
}

type sess struct{ w *world }

func (s sess) ArchiveAll(_ context.Context, _ workspace.ID) (int, error) {
	s.w.note("archive")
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

func TestAnythingTheBridgeStillHoldsBlocksTheStop(t *testing.T) {
	for name, a := range map[string]Activity{
		"a running execution":                 {Running: 1},
		"a submitting execution":              {Submitting: 1},
		"an execution waiting for permission": {WaitingForPermission: 2},
		"an unknown execution":                {Unknown: 1},
		"a held guard with no execution":      {GuardHeld: true},
		"everything at once":                  {Running: 1, Submitting: 1, WaitingForPermission: 1, Unknown: 1, GuardHeld: true},
	} {
		w := newWorld(t, Config{})
		w.add(wsA, workspace.StatusRunning, 48*time.Hour)
		w.act[wsA] = a
		if err := w.m.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
		if w.has("stop") != 0 || w.status_(wsA) != workspace.StatusRunning || len(w.audit) != 0 {
			t.Errorf("%s: stopped (%v, %q)", name, w.log, w.audit)
		}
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
