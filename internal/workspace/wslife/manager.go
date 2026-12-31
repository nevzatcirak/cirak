package wslife

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// Deps is what a Manager needs. A missing source of evidence is never read as "nothing is happening": without Evidence or Humans no workspace is stopped, and without a Health
// check no workspace is started.
type Deps struct {
	Config   Config
	Controls Controls
	Records  Records
	Evidence Evidence
	Humans   Humans
	Sessions Sessions
	Source   Source
	Audit    Audit
	// Deleter turns delete on (W6): nil, the default, means nothing is ever deleted. It is the provider's Delete.
	Deleter Deleter
	// Cache is the provider's clear of a stopped workspace's cache (WS-CLEAN); nil refuses ClearCache. The Bridge sets it to the docker provider (WS-CLEAN-2).
	Cache CacheClearer
	// Manual turns the timers off: no workspace goes dormant or is deleted because of dormant_after_days or delete_after_days (WS-DELETE, ADR-038 A14); only the operator's Remove exports,
	// archives and deletes. Idle stop and autostart are not timers of this kind and stay on.
	Manual bool
	// Kind is the provider's kind ("host" or "docker"); a host workspace is never deleted.
	Kind        string
	ArtifactDir string
	// Archives keeps the record of the archives of agents (ARCHIVE-DOWNLOAD, D213). nil: nothing is recorded.
	Archives ArchiveRecorder
	// StartGuard is asked before a stopped workspace is started, by every start the manager makes (a prompt's autostart and the console's Start), before the start cap, the daemon and the
	// health check. A non-nil answer refuses the start as FORBIDDEN workspace_not_seeded and one audit line; what the guard said is never passed on (ADR-022 A1 WP2: a created, unseeded
	// workspace that is started can never be seeded). Nil asks nothing.
	StartGuard func(ctx context.Context, id workspace.ID) error
	// TemplateIdleMinutes is a template's own lifecycle.idle_stop_minutes (10 to 1440) by its name, 0 when it names none or is not known (task #2193: the key was parsed and never read).
	// A template's time is the idle time of the workspaces made from it; nil, or 0, leaves the lifecycle file's.
	TemplateIdleMinutes func(template string) int
	Health              func(ctx context.Context, id workspace.ID) error // nil refuses every start: no prompt is ever sent to a workspace nobody checked
	HealthWait          time.Duration                                    // 60 s when zero (section 6.2)
	HealthEvery         time.Duration                                    // the poll interval, 1 s when zero
	Now                 func() time.Time
}

// Manager is the lifecycle of section 6. One workspace's transitions are serialised; a Tick looks at every workspace once.
type Manager struct {
	d      Deps
	mu     sync.Mutex
	locks  map[workspace.ID]*sync.Mutex
	starts []time.Time // the autostarts of the last hour (workspace_start_per_hour)

	pending map[workspace.ID]pendingExport // the one verified, unconsumed export of a workspace whose dormant attempt failed after it (review #1179 F2), bound to the stopped period it was made in (review #1182 G1)
	stuck   map[workspace.ID]time.Time     // an export that did not verify, and the record's UpdatedAt of that period: no automatic dormant attempt again in it
	held    map[workspace.ID]string        // the reason of the last "held in use" line of the idle check, so one line is written per reason (LIVE-23-D)
	bad     map[workspace.ID]bool          // a health check failed and nothing since has passed: the next prompt is checked first (review #1179 F1)
}

// New makes a Manager.
func New(d Deps) *Manager {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.HealthWait <= 0 {
		d.HealthWait = 60 * time.Second
	}
	if d.HealthEvery <= 0 {
		d.HealthEvery = time.Second
	}
	return &Manager{d: d, locks: map[workspace.ID]*sync.Mutex{}, pending: map[workspace.ID]pendingExport{}, stuck: map[workspace.ID]time.Time{}, bad: map[workspace.ID]bool{}, held: map[workspace.ID]string{}}
}

func (m *Manager) lock(id workspace.ID) func() {
	m.mu.Lock()
	l := m.locks[id]
	if l == nil {
		l = &sync.Mutex{}
		m.locks[id] = l
	}
	m.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// pendingExport is a verified export and the record's UpdatedAt of the stopped period it was made in. A start changes the record (and the manager forgets it at once): an export made
// before the workspace ran again does not contain what it did, so it is never the receipt of a later dormant.
type pendingExport struct {
	res ExportResult
	at  time.Time
}

// forget drops the pending and the stuck export of a workspace (a start ends the stopped period they belong to).
func (m *Manager) forget(id workspace.ID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.pending, id)
	delete(m.stuck, id)
}

// forgetDeleted drops everything the manager remembers of a workspace that was deleted (a start's forget leaves the not-proven-healthy mark alone: only a passed check clears it).
func (m *Manager) forgetDeleted(id workspace.ID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.pending, id)
	delete(m.stuck, id)
	delete(m.bad, id)
}

func unavailable() error {
	return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUnavailable}
}

// closed passes a closed workspace error through and hides anything else behind workspace_unavailable.
func closed(err error) error {
	var we *workspace.Error
	if errors.As(err, &we) {
		return we
	}
	return unavailable()
}

// busy is true when anything of Cirak's own evidence says the workspace is in use or cannot be told to be idle (section 6.1): an execution running, submitting, waiting for
// permission or unknown, a held guard, an attached human, or evidence that cannot be read. It also returns the last activity.
func (m *Manager) busy(ctx context.Context, id workspace.ID) (bool, time.Time) {
	why, last := m.holdWhy(ctx, id)
	return why != "", last
}

// The closed words of why a running workspace is held in use (LIVE-23-D, task #2122): the audit line of an idle stop that did not happen says one of them.
const (
	HeldNoEvidence     = "held_no_evidence"     // the Bridge has no evidence or no attached-human source wired, or cannot read its evidence
	HeldRun            = "held_run"             // an execution is running, submitting, waiting for permission or of unknown end
	HeldGuard          = "held_guard"           // a guard is held
	HeldAttached       = "held_attached"        // an exec the Bridge did not start, an open editor, or a Claude the agent found
	HeldAttachedUnsure = "held_attached_unsure" // the daemon or the agent could not say who is attached
)

// holdWhy is busy with its reason: "" when nothing holds the workspace, else one of the Held words. The order is the order of busy's rules.
func (m *Manager) holdWhy(ctx context.Context, id workspace.ID) (string, time.Time) {
	if m.d.Evidence == nil || m.d.Humans == nil {
		return HeldNoEvidence, time.Time{}
	}
	a, err := m.d.Evidence.Activity(ctx, id)
	switch {
	case err != nil:
		return HeldNoEvidence, time.Time{}
	case a.Running > 0 || a.Submitting > 0 || a.WaitingForPermission > 0 || a.Unknown > 0:
		return HeldRun, time.Time{}
	case a.GuardHeld:
		return HeldGuard, time.Time{}
	}
	n, reliable, err := m.d.Humans.Attached(ctx, id)
	switch {
	case err != nil || !reliable:
		return HeldAttachedUnsure, time.Time{}
	case n > 0:
		return HeldAttached, time.Time{}
	}
	return "", a.LastActive
}

// noteHeld writes ONE refused-stop line when a workspace that is quiet for its idle time is still held, and again only when the reason changes or after the hold ended: the person who asks
// why a workspace has run for a day finds the word in the audit instead of nothing (LIVE-23-D). A failed write is not fatal and is tried again at the next tick.
func (m *Manager) noteHeld(ctx context.Context, id workspace.ID, why string) {
	m.mu.Lock()
	same := m.held[id] == why
	m.mu.Unlock()
	if same {
		return
	}
	if err := m.line(ctx, PhaseRefused, Line{Transition: "idle_hold", Outcome: "refused", Reason: why, Workspace: id}); err != nil {
		return
	}
	m.mu.Lock()
	m.held[id] = why
	m.mu.Unlock()
}

func (m *Manager) clearHeld(id workspace.ID) {
	m.mu.Lock()
	delete(m.held, id)
	m.mu.Unlock()
}

// idleMinutes is the idle time of a workspace in minutes: its template's own when the template names one, else the lifecycle file's (0 turns the idle stop off).
func (m *Manager) idleMinutes(r workspace.Record) int {
	if m.d.TemplateIdleMinutes != nil {
		if n := m.d.TemplateIdleMinutes(r.Template); n > 0 {
			return n
		}
	}
	return m.d.Config.IdleStopMinutes
}

// idleTime is how long a workspace is quiet before the idle stop: the configured time, and when the last work run left processes behind (D122) at least LeftoverIdleMinutes.
func (m *Manager) idleTime(ctx context.Context, id workspace.ID, minutes int) time.Duration {
	d := time.Duration(minutes) * time.Minute
	if m.d.Evidence == nil {
		return d // no evidence wired: nothing to read (FIX-2140 P2-1)
	}
	if a, err := m.d.Evidence.Activity(ctx, id); err == nil && a.Left > 0 {
		d = max(d, LeftoverIdleMinutes*time.Minute)
	}
	return d
}

// line writes one audit line; a nil Audit or a failed write is an error, and a transition that cannot be written does not run.
func (m *Manager) line(ctx context.Context, phase string, l Line) error {
	if m.d.Audit == nil {
		return errors.New("wslife: no audit writer")
	}
	return m.d.Audit.Line(ctx, phase, l)
}

// transition runs one transition between an intent line and an outcome line. act returns the closed reason of its failure ("" on success), and the counts of an export.
func (m *Manager) transition(ctx context.Context, id workspace.ID, name, reason string, act func() (failReason string, files int, bytes int64)) (ok bool, err error) {
	if err := m.line(ctx, PhaseAttempt, Line{Transition: name, Reason: reason, Workspace: id}); err != nil {
		return false, err // fail closed: nothing ran
	}
	fr, files, bytes := act()
	if fr == "" && (name == "stop" || name == "dormant" || name == "delete" || name == "start" && reason != "health_recheck") { // the container is stopped (or gone), or was started anew (a stop the manager did not make: the daemon, a reboot): what a run left in it ended with it (D122, R1907-C P3-4)
		if f, ok := m.d.Evidence.(LeftoverForgetter); ok {
			f.ForgetLeftover(id)
		}
	}
	l := Line{Transition: name, Outcome: "done", Reason: reason, Workspace: id, Files: files, Bytes: bytes}
	if fr != "" {
		l.Outcome, l.Reason, l.Files, l.Bytes = "failed", fr, 0, 0
	}
	if err := m.line(ctx, PhaseResult, l); err != nil {
		return fr == "", err
	}
	return fr == "", nil
}

// Tick looks at every workspace once: a running one for idle stop, a stopped one for dormancy. A failure of one workspace is its audit line; it never hides another.
func (m *Manager) Tick(ctx context.Context) error {
	recs, err := m.d.Records.List(ctx)
	if err != nil {
		return closed(err)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].ID < recs[j].ID })
	for _, r := range recs {
		if err := ctx.Err(); err != nil {
			return err
		}
		if r.Status != workspace.StatusRunning {
			m.clearHeld(r.ID) // what was said of a hold is forgotten when the workspace is seen not running (FIX-2140 P3-1)
		}
		switch r.Status {
		case workspace.StatusRunning:
			m.idle(ctx, r.ID)
		case workspace.StatusStopped:
			if !m.d.Manual {
				m.dormant(ctx, r.ID)
			}
		}
	}
	if !m.d.Manual {
		m.sweepDeletes(ctx)
	}
	return nil
}

func (m *Manager) idle(ctx context.Context, id workspace.ID) {
	defer m.lock(id)()
	r, err := m.d.Records.Get(ctx, id)
	if err != nil || r.Status != workspace.StatusRunning {
		return
	}
	if st, err := m.d.Controls.Status(ctx, id); err != nil || st != workspace.StatusRunning {
		if err == nil && st == workspace.StatusStopped {
			_ = m.settleStopped(ctx, r) // the daemon's word, not the record's: a container stopped behind the record's back no longer counts as running (STOP-BTN)
		}
		return
	}
	minutes := m.idleMinutes(r)
	if minutes <= 0 {
		return
	}
	why, last := m.holdWhy(ctx, id)
	if why != "" {
		// The clock here is the record's (UpdatedAt), which is not activity (ADR-038 A6 section 11). A run is activity, never idle, so held_run is not said (FIX-2140 P2-2).
		switch {
		case why == HeldRun:
			m.clearHeld(id) // activity ends what was said: the same reason is said again when it comes back
		case m.d.Now().Sub(r.UpdatedAt) >= m.idleTime(ctx, id, minutes):
			m.noteHeld(ctx, id, why)
		}
		return
	}
	m.clearHeld(id)
	since := r.UpdatedAt
	if last.After(since) {
		since = last
	}
	if m.d.Now().Sub(since) < m.idleTime(ctx, id, minutes) {
		return
	}
	_, _ = m.transition(ctx, id, "stop", "idle_stop", func() (string, int, int64) {
		if b, _ := m.busy(ctx, id); b {
			return "became_busy", 0, 0 // the evidence is read again after the intent line, just before the stop (review #1179 F5)
		}
		if err := m.d.Controls.Stop(ctx, id); err != nil {
			return "stop_failed", 0, 0
		}
		return "", 0, 0
	})
}

func (m *Manager) dormant(ctx context.Context, id workspace.ID) {
	defer m.lock(id)()
	r, err := m.d.Records.Get(ctx, id)
	days := m.d.Config.DormantAfterDays
	if err != nil || r.Status != workspace.StatusStopped || days <= 0 || m.d.Source == nil || m.d.Sessions == nil || m.d.ArtifactDir == "" {
		return
	}
	if m.d.Now().Sub(r.UpdatedAt) < time.Duration(days)*24*time.Hour {
		return
	}
	if st, err := m.d.Controls.Status(ctx, id); err != nil || st != workspace.StatusStopped {
		return
	}
	if b, _ := m.busy(ctx, id); b {
		return
	}
	m.mu.Lock()
	at, stuck := m.stuck[id]
	if stuck && !at.Equal(r.UpdatedAt) {
		delete(m.stuck, id) // the record moved since: another stopped period
		stuck = false
	}
	m.mu.Unlock()
	if stuck {
		return // an export that did not verify is not made again every Tick (review #1179 F2); the line of that attempt stands
	}
	_, _ = m.transition(ctx, id, "dormant", "dormant_after_days", m.dormantAct(ctx, id, r, false))
}

// dormantAct is the body of the dormant transition: the export of 6.3 (or the one verified export a failed attempt left), the archive of the sessions and the record. refuseStashes is the
// operator's removal, which stops at a workspace with stashes before it archives anything.
func (m *Manager) dormantAct(ctx context.Context, id workspace.ID, r workspace.Record, refuseStashes bool) func() (string, int, int64) {
	return func() (string, int, int64) {
		// one pending export per workspace: a verified export that a later step failed to use is re-verified and reused, never made again; one that no longer verifies is never trusted
		m.mu.Lock()
		p, havePending := m.pending[id]
		res := p.res
		if havePending && !p.at.Equal(r.UpdatedAt) {
			delete(m.pending, id) // made before the workspace ran again: never reused (review #1182 G1)
			havePending = false
		}
		m.mu.Unlock()
		if havePending {
			if _, err := Verify(res.Dir, res.Manifest); err != nil {
				havePending = false
				m.mu.Lock()
				delete(m.pending, id)
				m.mu.Unlock()
			}
		}
		if !havePending {
			var err error
			res, err = Export(ctx, m.d.ArtifactDir, id, m.d.Source, m.d.Config.ArtifactMaxBytes, m.d.Now())
			switch {
			case errors.Is(err, ErrOverBound):
				return "export_over_bound", 0, 0 // the workspace stays stopped, never dormant
			case err != nil:
				var we *workspace.Error
				if errors.As(err, &we) && ExportFailedReason(we.Reason) {
					return we.Reason, 0, 0 // the part that failed: the journal line and the person's words say it (FIX-NO-REPO-REMOVE, #2812)
				}
				return "export_failed", 0, 0
			}
			if _, err := Verify(res.Dir, res.Manifest); err != nil {
				m.mu.Lock()
				m.stuck[id] = r.UpdatedAt
				m.mu.Unlock()
				return "export_unverified", 0, 0 // the export stays where it is; nothing is archived on an export that does not verify
			}
			m.mu.Lock()
			m.pending[id] = pendingExport{res: res, at: r.UpdatedAt}
			m.mu.Unlock()
		}
		if refuseStashes && res.NotKept.Stashes > 0 {
			return "stashes", 0, 0 // a removal never takes a stash with it (the export keeps its verified copy for the next try)
		}
		if _, err := m.d.Sessions.ArchiveAll(ctx, id); err != nil {
			return "archive_failed", 0, 0
		}
		r.Status, r.Receipt, r.UpdatedAt = workspace.StatusDormant, res.Stamp+":"+res.Manifest, m.d.Now()
		if err := m.d.Records.Put(ctx, r); err != nil {
			return "record_failed", 0, 0
		}
		m.mu.Lock()
		delete(m.pending, id)
		m.mu.Unlock()
		return "", res.Files, res.Bytes
	}
}

// waitHealthy polls the health check for at most HealthWait. A nil check never passes: no prompt is ever sent to a workspace nobody checked.
func (m *Manager) waitHealthy(ctx context.Context, id workspace.ID) bool {
	if m.d.Health == nil {
		return false
	}
	hctx, cancel := context.WithTimeout(ctx, m.d.HealthWait)
	defer cancel()
	for {
		if err := m.d.Health(hctx, id); err == nil {
			return true
		}
		select {
		case <-hctx.Done():
			return false
		case <-time.After(m.d.HealthEvery):
		}
	}
}

func (m *Manager) setBad(id workspace.ID, v bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if v {
		m.bad[id] = true
	} else {
		delete(m.bad, id)
	}
}

// healthFailed is what a failed health check leaves behind (review #1179 F1): section 6.1 says a failed workspace's compute is down, so the workspace is stopped first; then the
// record says failed; and the workspace stays marked as not proven healthy for as long as the compute may be up or the record could not be written. The closed reason says what
// is true: health_failed_compute_up (the stop failed too) before record_failed (the record could not be written) before health_failed.
func (m *Manager) healthFailed(ctx context.Context, id workspace.ID, noHealthCheck, recheck bool) (string, int, int64) {
	if recheck {
		// a workspace that was already running when it was checked may be in use: nothing is stopped under a human or an execution (6.1), and nothing is sent (review #1182 G2)
		if b, _ := m.busy(ctx, id); b {
			m.setBad(id, true)
			return "health_failed_busy", 0, 0
		}
	}
	stopErr := m.d.Controls.Stop(ctx, id)
	var putErr error
	if r, err := m.d.Records.Get(ctx, id); err != nil {
		putErr = err
	} else {
		r.Status, r.UpdatedAt = workspace.StatusFailed, m.d.Now()
		putErr = m.d.Records.Put(ctx, r)
	}
	m.setBad(id, true)
	switch {
	case stopErr != nil:
		return "health_failed_compute_up", 0, 0
	case putErr != nil:
		return "record_failed", 0, 0
	case noHealthCheck:
		return "no_health_check", 0, 0
	}
	return "health_failed", 0, 0
}

// startHealthy starts the workspace and waits for it to report healthy for at most HealthWait; a workspace that does not is stopped and recorded failed.
func (m *Manager) startHealthy(ctx context.Context, id workspace.ID) (string, int, int64) {
	return m.startHealthyKeeping(ctx, id, nil)
}

var closedWord = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// startRefusal is the refusal of the provider's Start that a person must be told as itself (FIX-G1, task #2170): a *workspace.Error with a closed reason other than workspace_unavailable
// (workspace_host_full, workspace_quota, workspace_disk_full, workspace_work_old, ...), with its numbers (Detail). Anything else, an open error, the daemon's own text, is not passed on: it stays
// workspace_unavailable, and nothing of its text is kept or told.
func startRefusal(err error) *workspace.Error {
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason == "" || we.Reason == workspace.ReasonUnavailable || !closedWord.MatchString(we.Reason) {
		return nil
	}
	return &workspace.Error{Code: we.Code, Reason: we.Reason, Detail: we.Detail}
}

// startHealthyKeeping is startHealthy, and a closed refusal of the provider's Start is put in *refused (when given) and its audit word is start_refused_<reason> (a closed word), not start_failed.
func (m *Manager) startHealthyKeeping(ctx context.Context, id workspace.ID, refused **workspace.Error) (string, int, int64) {
	if err := m.d.Controls.Start(ctx, id); err != nil {
		if re := startRefusal(err); re != nil {
			if refused != nil {
				*refused = re
			}
			return "start_refused_" + re.Reason, 0, 0
		}
		return "start_failed", 0, 0
	}
	m.forget(id) // the workspace runs again: what was exported before is not what it will have
	if !m.waitHealthy(ctx, id) {
		return m.healthFailed(ctx, id, m.d.Health == nil, false)
	}
	m.setBad(id, false)
	return "", 0, 0
}

// Stopped says, WITHOUT the workspace's lock, whether the daemon reports the workspace stopped. It is the question of a preflight that must not wait behind another transition (a start, a stop, a
// cache clear): a state that changes after the answer ends in the inner check's own closed word or in the Prompt of the run's Start, never in a wait. An error is "not stopped".
func (m *Manager) Stopped(ctx context.Context, id workspace.ID) bool {
	st, err := m.d.Controls.Status(ctx, id)
	return err == nil && st == workspace.StatusStopped
}

// Prompt makes sure the workspace is running and healthy, then calls send. A stopped workspace is started (counted against workspace_start_per_hour) and must report healthy
// within HealthWait before send is called; otherwise the answer is UPSTREAM workspace_unavailable and no prompt is sent. A dormant workspace is FORBIDDEN workspace_dormant.
// A workspace the daemon says is running while its record says otherwise, or after a failed health check whose consequences could not all be written, is checked first: no path
// reaches send without a health check that passed in this process or a record that says running (review #1179 F1).
func (m *Manager) Prompt(ctx context.Context, id workspace.ID, send func(context.Context) error) error {
	defer m.lock(id)()
	if err := m.ensureRunning(ctx, id, "autostart"); err != nil {
		return err
	}
	return send(ctx)
}

// ensureRunning is the part of Prompt before the send, with the workspace's lock held: a stopped workspace is started (counted, audited under reason) and must be healthy; a running
// one the record or a failed check calls into question is checked first. It is what StartNow calls with no prompt.
func (m *Manager) ensureRunning(ctx context.Context, id workspace.ID, reason string) error {
	r, err := m.d.Records.Get(ctx, id)
	if err != nil {
		return closed(err)
	}
	switch r.Status {
	case workspace.StatusDormant:
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: ReasonDormant}
	case workspace.StatusRunning, workspace.StatusStopped:
	default:
		return unavailable()
	}
	st, err := m.d.Controls.Status(ctx, id)
	if err != nil {
		return unavailable()
	}
	switch st {
	case workspace.StatusRunning:
		m.mu.Lock()
		bad := m.bad[id]
		m.mu.Unlock()
		if r.Status != workspace.StatusRunning || bad {
			ok, err := m.transition(ctx, id, "start", "health_recheck", func() (string, int, int64) {
				m.forget(id) // it is running
				if !m.waitHealthy(ctx, id) {
					return m.healthFailed(ctx, id, m.d.Health == nil, true)
				}
				r.Status, r.UpdatedAt = workspace.StatusRunning, m.d.Now()
				if err := m.d.Records.Put(ctx, r); err != nil {
					return "record_failed", 0, 0
				}
				m.setBad(id, false)
				return "", 0, 0
			})
			if err != nil || !ok {
				return unavailable()
			}
		}
	case workspace.StatusStopped:
		if g := m.d.StartGuard; g != nil && g(ctx, id) != nil {
			_ = m.line(ctx, PhaseRefused, Line{Transition: "start", Outcome: "refused", Reason: "not_seeded", Workspace: id})
			return &workspace.Error{Code: workspace.CodeForbidden, Reason: ReasonNotSeeded}
		}
		if !m.allowStart() {
			_ = m.line(ctx, PhaseRefused, Line{Transition: "start", Outcome: "refused", Reason: "start_cap", Workspace: id})
			// FIX-2142 (P2-2 of #2156): the start cap is told as itself, with its number, never as the count or disk bound of workspace_quota's other causes
			return &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota, Detail: &reasontext.Detail{Quota: reasontext.QuotaStarts, Max: m.d.Config.WorkspaceStartPerHour}}
		}
		var refused *workspace.Error
		ok, err := m.transition(ctx, id, "start", reason, func() (string, int, int64) { return m.startHealthyKeeping(ctx, id, &refused) })
		if refused != nil { // the provider refused the start with a closed reason (and its numbers): the person is told that, not "unavailable"
			return refused
		}
		if err != nil || !ok {
			return unavailable()
		}
	default:
		return unavailable()
	}
	return nil
}

// allowStart counts one start in the last hour, or says the cap is reached.
// StartsInHour is the starts of the last hour and workspace_start_per_hour (0: no cap), read without taking a start (ROOM, D222: the room is said before a session is opened).
func (m *Manager) StartsInHour() (used, max int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.d.Now()
	for _, t := range m.starts {
		if now.Sub(t) < time.Hour {
			used++
		}
	}
	return used, m.d.Config.WorkspaceStartPerHour
}

func (m *Manager) allowStart() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.d.Now()
	kept := m.starts[:0]
	for _, t := range m.starts {
		if now.Sub(t) < time.Hour {
			kept = append(kept, t)
		}
	}
	m.starts = kept
	if m.d.Config.WorkspaceStartPerHour > 0 && len(m.starts) >= m.d.Config.WorkspaceStartPerHour {
		return false
	}
	m.starts = append(m.starts, now)
	return true
}

// Wake is the operator's manual activation of a dormant workspace (X2): its sessions are unarchived, then it is started and must be healthy. It is not counted against the cap.
func (m *Manager) Wake(ctx context.Context, id workspace.ID) error {
	defer m.lock(id)()
	r, err := m.d.Records.Get(ctx, id)
	if err != nil {
		return closed(err)
	}
	if r.Status != workspace.StatusDormant || m.d.Sessions == nil {
		return &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}
	}
	if g := m.d.StartGuard; g != nil && g(ctx, id) != nil { // a wake starts the container too: the same guard as every other start (ADR-022 A1 D120)
		_ = m.line(ctx, PhaseRefused, Line{Transition: "wake", Outcome: "refused", Reason: "not_seeded", Workspace: id})
		return &workspace.Error{Code: workspace.CodeForbidden, Reason: ReasonNotSeeded}
	}
	var refused *workspace.Error
	ok, err := m.transition(ctx, id, "wake", "wake_manual", func() (string, int, int64) {
		if err := m.d.Sessions.UnarchiveAll(ctx, id); err != nil {
			return "unarchive_failed", 0, 0
		}
		r.Status, r.UpdatedAt = workspace.StatusStopped, m.d.Now()
		if err := m.d.Records.Put(ctx, r); err != nil {
			return "record_failed", 0, 0
		}
		return m.startHealthyKeeping(ctx, id, &refused)
	})
	if refused != nil {
		return refused
	}
	if err != nil || !ok {
		return unavailable()
	}
	return nil
}

// Candidate is a dormant workspace the operator's delete_after_days would reach, with why it is not eligible. Nothing is deleted here (W6).
type Candidate struct {
	ID       workspace.ID
	Eligible bool
	Reason   string // why not (no_receipt, export_unverified, stashes, sessions_not_archived, sessions_unknown), or "" when eligible
}

var stampRe = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z$`)

// exportReason is why a dormant workspace's record is not a basis for a delete, or "" when it is: a receipt, an export that re-verifies now, no stashes, every session archived.
func (m *Manager) exportReason(ctx context.Context, r workspace.Record) string {
	stamp, sha, found := strings.Cut(r.Receipt, ":")
	if !found || !stampRe.MatchString(stamp) || !receiptHex.MatchString(sha) {
		return "no_receipt"
	}
	nk, err := Verify(filepath.Join(m.d.ArtifactDir, string(r.ID), stamp), sha)
	switch {
	case err != nil:
		return "export_unverified"
	case nk.Stashes > 0:
		return "stashes"
	case m.d.Sessions == nil:
		return "sessions_unknown"
	}
	n, err := m.d.Sessions.NotArchived(ctx, r.ID)
	switch {
	case err != nil:
		return "sessions_unknown"
	case n > 0:
		return "sessions_not_archived"
	}
	return ""
}

// Candidates reports the dormant workspaces older than delete_after_days (nothing when the key is off). One is eligible only with a receipt, an export that re-verifies now, no
// stash, and every session archived (section 6.2, 6.3). It deletes nothing and writes no line: it is a report.
func (m *Manager) Candidates(ctx context.Context) ([]Candidate, error) {
	days := m.d.Config.DeleteAfterDays
	if days <= 0 {
		return nil, nil
	}
	recs, err := m.d.Records.List(ctx)
	if err != nil {
		return nil, closed(err)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].ID < recs[j].ID })
	var out []Candidate
	for _, r := range recs {
		if r.Status != workspace.StatusDormant || m.d.Now().Sub(r.UpdatedAt) < time.Duration(days)*24*time.Hour {
			continue
		}
		c := Candidate{ID: r.ID, Reason: m.exportReason(ctx, r)}
		c.Eligible = c.Reason == ""
		out = append(out, c)
	}
	return out, nil
}
