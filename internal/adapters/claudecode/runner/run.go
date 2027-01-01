package runner

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// run is one execution: one child, one state machine, one history turn. Every
// access to the machine, the view and the child's signal state is under mu.
// Lock order: run.mu, then Executor.mu (never the reverse).
type run struct {
	e                    *Executor
	id, session, uuid    string
	root                 string
	jobTurns, jobMinutes int                  // RUN-LIMITS: the limits named for this one job (zero: the session's own), only ever lower
	model                string               // the effective per-run model (ADR-030 S3), "" when none is configured
	transcript           string               // single-user mode: the admitted transcript path (the --resume value)
	adm                  *claudecode.Admitted // single-user root admission: the resolved directory, transcript and chain
	startLimit           int                  // the limit of a workspace_runs_full refusal (StartRefusalLimit), 0 otherwise
	startRefusal         string               // the closed word of a Spawner refusal before any exec (StartRefusal); read only after done
	startDetail          *reasontext.Detail   // the numbers of that refusal (StartRefusalDetail, LIVE-1), nil when it has none
	oomMiB               int                  // OOM-SENTENCE: the child's Exit said the workspace ran out of memory in the run's window; its memory limit (0: not known); under mu
	oom                  bool
	initModel            string                // LIVE-1: the model id the run's own init event named, "" until it did; under mu
	create               bool                  // the ADR-035 S1 create bootstrap: the create argv, no transcript to resume
	workerRoot           string                // ADR-035 S2: the worker root of a worker run or of a create under a worker root, "" otherwise
	worker               *claudecode.WorkerRun // ADR-035 S2: the worker run computed by the preflight; nil for every read-only run
	ctr                  *ContainerView        // WIRE-1e-2 (D101 items 2, 3): the container view of a run the Spawner sends into a container; nil for a host run
	ctrTranscript        string                // the admitted transcript as the container sees it (the --resume value of a container run)
	runMax               time.Duration         // the wall-clock cap of this child (RunMax, or CreateRunMax for a bootstrap)
	workOnce             sync.Once             // LIMITS-IN-CONSOLE: the steps and the time of a run that works are read once, at its start
	workTurns            int
	workMax              time.Duration
	done                 chan struct{}
	mu                   sync.Mutex
	view                 execution.Execution
	m                    *claudecode.Machine
	liveness             *execution.ClaudeLiveness
	child                Child
	verdict              claudecode.Verdict
	decided, shut        bool
	pendingInt           bool
	startCtx             context.Context // START-23-2: ends when the run is interrupted or closed before its child exists, so the start of a stopped workspace is given up
	startCancel          context.CancelFunc
	pendingRelease       bool // a decided verdict frees the guard, but a child still runs
	graceStarted, exited bool
	gone                 bool // the child exited (a known exit) AND its process group is empty: nothing of the run is left alive (R4-INFLIGHT)
	timers               []*time.Timer
	esc                  int // escalation step: escNone, escInt (SIGINT sent), escTerm (SIGTERM sent), escDone (exhausted)
}

// Escalation steps of ADR-021 §4: SIGINT, a bounded wait, SIGTERM, a bounded wait, then
// the Bridge stops signalling. There is no further step, in particular no SIGKILL.
const (
	escNone = iota
	escInt
	escTerm
	escDone
)

func (r *run) snapshot() execution.Execution {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshotLocked()
}

// snapshotLocked computes the current liveness block and returns a deep copy.
// Caller holds mu.
func (r *run) snapshotLocked() execution.Execution {
	now := r.e.cfg.Now().UTC()
	r.view.Liveness = r.liveness.Assess(now)
	r.view.UnavailableSince = r.liveness.UnavailableSince()
	r.view.RetryAttemptSince = r.liveness.RetryAttemptSince()
	return clone(r.view)
}

func (r *run) verdictCopy() claudecode.Verdict {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.m.Verdict()
}

// feed gives the machine one step and carries out what it asks for.
func (r *run) feed(s claudecode.Step) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.after(r.m.Feed(s))
}

func (r *run) shutdown() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.shut = true
	r.after(r.m.Feed(claudecode.Step{Kind: claudecode.StepShutdown}))
}

// after carries out an Action and applies a newly decided verdict. Caller holds mu.
func (r *run) after(a claudecode.Action) {
	if a.Interrupt != "" {
		r.interrupt()
	}
	r.sync()
	r.refreshView()
}

// refreshView copies the Claude-only additive fields of ADR-021 §9 from the machine into the
// execution view. It runs after every step: child_unconfirmed and the exit class can change
// after the verdict was decided (an exhausted escalation, a late exit). The verdict itself is
// never re-decided here. Caller holds mu.
func (r *run) refreshView() {
	if !r.decided {
		return
	}
	v := r.m.Verdict()
	x := &r.view
	x.ChildUnconfirmed = v.ChildUnconfirmed
	x.CostUSDReported = v.CostUSD
	x.PermissionDenials = nil
	for _, d := range v.PermissionDenials {
		x.PermissionDenials = append(x.PermissionDenials, execution.PermissionDenial{ToolName: d.ToolName, Input: d.InputSummary})
	}
	if v.ExitClass != "" && v.ExitClass != "none" {
		x.Exit = &execution.ExitInfo{Class: v.ExitClass}
	}
}

// interrupt starts the §4 escalation: SIGINT to the child's group now, SIGTERM after
// IntWait if the child has not exited, and after TermWait more the Bridge stops signalling
// and tells the machine the escalation is exhausted (StepEscalationExhausted: row 6b for a
// user interrupt, child_unconfirmed for a latched row). Nothing stronger is ever sent: a
// child that ignores both keeps its run, its guard and its slot until it exits (an
// operator action removes it, ADR-021 §4). A second interrupt while an escalation is in
// progress does not restart it. Without a child yet, the interrupt is remembered and sent
// as soon as it exists. Caller holds mu.
func (r *run) interrupt() {
	if r.child == nil {
		r.pendingInt = true
		r.cancelStartLocked() // a child that does not exist yet is not waited for: the start that would make it is given up
		return
	}
	if r.esc != escNone {
		return
	}
	r.esc = escInt
	_ = r.child.Signal(SigInt)
	r.timers = append(r.timers, time.AfterFunc(r.e.cfg.IntWait, r.escalateTerm))
}

// escalateTerm is the second step: SIGTERM, only if the child has not been reaped.
func (r *run) escalateTerm() {
	r.mu.Lock()
	defer r.mu.Unlock()
	// markExited sets esc to escDone under this same lock when the child is confirmed reaped,
	// so the step check below is the whole guard (a separate exited check was dead code).
	if r.esc != escInt {
		return
	}
	r.esc = escTerm
	_ = r.child.Signal(SigTerm)
	r.timers = append(r.timers, time.AfterFunc(r.e.cfg.TermWait, r.escalationExhausted))
}

// escalationExhausted ends the escalation with the child still alive: the Bridge stops
// signalling and the machine records child_unconfirmed (never a kill).
func (r *run) escalationExhausted() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.esc != escTerm {
		return
	}
	r.esc = escDone
	r.after(r.m.Feed(claudecode.Step{Kind: claudecode.StepEscalationExhausted}))
}

// userInterrupt is interrupt_execution (reason user). It does nothing to a run that is
// already decided (a latched or finished run was interrupted or ended by its own row) and
// returns the snapshot at request time either way.
func (r *run) userInterrupt() execution.Execution {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.decided && !r.m.Verdict().Decided {
		r.after(r.m.Feed(claudecode.Step{Kind: claudecode.StepUserInterrupt}))
		r.interrupt()
	}
	return r.snapshotLocked()
}

// initRefusalError words an init refusal: the code or reason, the closed list of failed checks and, for an extension refusal, the cleaned names and the host command.
// One helper for the definite failure and the unknown form, so the two never drift.
func (r *run) initRefusalError(code string, v claudecode.Verdict) string {
	out := code + ": " + v.InitDetail
	if len(v.ExtensionNames) > 0 {
		// D81: the names only, cleaned; never a path, URL or value the CLI reported
		out += " (" + strings.Join(v.ExtensionNames, ", ") + ")"
		if r.worker != nil {
			out += ": run `cirak claude extensions approve " + r.workerName() + "` on the host"
		} else {
			out += ": not in the baseline of the pinned version; a run in a workspace's container has no worker to approve them for" // no approve command exists here
		}
	}
	return out
}

// sync applies the first decided verdict: the execution view, the history
// turn_end, and the guard release when the verdict allows it.
func (r *run) sync() {
	v := r.m.Verdict()
	if !v.Decided || r.decided {
		return
	}
	r.decided, r.verdict = true, v
	// A terminal verdict and a cap/exit-grace latch never carry liveness: the
	// execution is done or its child is interrupted/abandoned (A2.7).
	r.liveness.Clear()
	now := r.e.cfg.Now().UTC()
	x := &r.view
	x.Liveness, x.UnavailableSince, x.RetryAttemptSince = nil, nil, nil
	x.State, x.Updated = v.State, now
	r.limitStop(x, v)
	r.loginVerdict(v)
	switch v.State {
	case "completed", "interrupted":
		x.Ended = &now
	case "failed":
		x.Error = v.Code + ": " + v.Detail
		if x.StopReason == claudecode.LoginEndedWord {
			x.Error = claudecode.LoginEndedWord + ": " + LoginSentence(r.loginKey(), r.startRefusal == "")
		} else if x.StopReason != "" {
			x.Error = v.Code + ": " + r.limitSentence(x.StopReason)
		}
		if v.Detail == "spawn_failed" && r.startRefusal != "" && r.startRefusal != claudecode.LoginEndedWord { // the Spawner refused before any exec with a closed word: the person is told which (HOTFIX-HOLDER FIX-1945)
			if t := StartRefusalTextDetail(r.startRefusal, r.startLimit, r.startDetail); t != "" {
				x.Error += ": " + t
			}
		}
		if v.Row == "0" && v.InitDetail != "" {
			x.Error = r.initRefusalError(v.Code, v) // an init refusal that is definite (the extension set): the closed detail, the names and the command, as the unknown form had
		}
		if v.Code == "PRE_SUBMISSION_UNAVAILABLE" {
			x.LocalFailure = &execution.LocalFailure{Code: v.Code, RecordedAt: now}
		} else {
			x.Ended = &now
		}
	case "unknown":
		reason := v.Reason
		if reason == "" {
			reason = "UNKNOWN_OUTCOME"
		}
		x.Unresolved = &execution.Unresolved{Reason: reason, Since: now}
		if x.StopReason == "limit_time" {
			x.Error = r.limitSentence(x.StopReason)
		}
		if x.StopReason == claudecode.LoginEndedWord {
			x.Error = claudecode.LoginEndedWord + ": " + LoginSentence(r.loginKey(), true)
		}
		if v.InitDetail != "" {
			// which init checks failed, as closed words and counts (R3-LIVE #809): the existing error field, so the tool contract is unchanged
			x.Error = r.initRefusalError(reason, v)
		}
	}
	r.sayOOM()
	// the names an extension refusal observed are recorded for `cirak claude extensions approve`, whether the verdict is the definite failure or the unknown form
	if r.worker != nil && r.e.cfg.SingleUser != nil && r.e.cfg.SingleUser.Worker != nil {
		recordObservedExtensions(r.e.cfg.SingleUser.Worker, r.worker.Name, v)
	}
	_ = r.e.cfg.History.EndTurn(r.uuid, r.id, claudecode.TurnEnd{State: v.State, Row: v.Row, Reason: v.Reason, Subtype: v.Subtype,
		TerminalReason: v.TerminalReason, ExitClass: v.ExitClass, NumTurns: v.NumTurns, Denials: len(v.PermissionDenials), CostUSD: v.CostUSD, Detail: v.InitDetail, Evidence: r.m.StartEvidence(), DeniedIDs: deniedIDs(v.PermissionDenials),
		Model: r.initModel, StopReason: x.StopReason})
	r.stepEnd(v.State, x.StopReason, now)
	if v.GuardReleased {
		if r.child != nil && !r.exited {
			// One child per session (§2): the verdict may be decided early, but the
			// guard is freed only after the child was reaped (markExited). A child
			// that cannot be confirmed reaped keeps the guard held.
			r.pendingRelease = true
		} else {
			r.e.release(r.session, r.id)
		}
	}
}

// sayOOM gives a failed or unknown end the out-of-memory sentence when the child's Exit said the workspace ran out of memory in the run's window (ADR-022 A2 5.5, OOM-SENTENCE): the
// error becomes "<code or reason>: workspace_out_of_memory: <sentence>". It runs when the verdict is decided: a verdict decided before the exit (an init refusal, the cap) was decided for
// another reason and is not told memory was its cause. Caller holds mu.
func (r *run) sayOOM() {
	if !r.oom {
		return
	}
	x := &r.view
	code := r.verdict.Code
	switch x.State {
	case "failed":
	case "unknown":
		if x.Unresolved != nil {
			code = x.Unresolved.Reason
		}
	default:
		return // a run that completed or was interrupted is not told it failed
	}
	x.Error = code + ": " + reasontext.Sentence("workspace_out_of_memory", &reasontext.Detail{Own: int64(r.oomMiB)})
}

// line records one stdout event: history first (only of this session, only while
// the turn is open), then the machine.
func (r *run) line(ev claudecode.Event) {
	ran := r.lineLocked(ev)
	if ran != "" {
		if f := r.e.modelRan.Load(); f != nil {
			(*f)(r.root, ran) // outside the run's lock: the Bridge's record is written here
		}
	}
}

// ranModelOf is the model a correlated event says the run uses: init's, or the main conversation's assistant message's (a subagent's message may be another model and says nothing of the run).
func ranModelOf(ev claudecode.Event) string {
	switch {
	case ev.Init != nil:
		return claudecode.RanModel(ev.Init.Model) // the id shape the record keeps
	case ev.Type == "assistant" && ev.Thread == claudecode.ThreadMain:
		return ev.Model
	}
	return ""
}

// lineLocked is line under the run's lock; it returns the model the event named, "" when it named none or changed nothing.
func (r *run) lineLocked(ev claudecode.Event) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	correlated := ev.SessionID == r.uuid
	ran := ""
	if m := ranModelOf(ev); correlated && m != "" && m != r.view.ModelRan {
		r.view.ModelRan, r.view.ModelRanShort = m, claudecode.ShortModelName(m)
		ran = m
	}
	if correlated && ev.Init != nil && ev.Init.Version != "" {
		r.e.setVersion(ev.Init.Version)
	}
	if correlated && !r.decided {
		for _, b := range ev.Blocks {
			b := b
			_ = r.e.cfg.History.Append(r.uuid, r.id, claudecode.Record{Kind: claudecode.KindAssistantBlock, Block: &b, Thread: ev.Thread})
		}
		for _, tr := range ev.ToolResults {
			outcome := "" // the stream's own is_error only (TOOL-OUTCOME, task #1618): never the text of the output; absent reads as not recorded
			if tr.IsError != nil {
				outcome = claudecode.OutcomeNoError
				if *tr.IsError {
					outcome = "error"
				}
			}
			_ = r.e.cfg.History.Append(r.uuid, r.id, claudecode.Record{Kind: claudecode.KindToolResult, ToolUseID: tr.ToolUseID, Content: tr.Content, Thread: ev.Thread, Outcome: outcome})
		}
	}
	if correlated && ev.Type == "result" && !r.graceStarted && !r.exited {
		r.graceStarted = true
		r.timers = append(r.timers, time.AfterFunc(r.e.cfg.Grace, func() { r.graceExpired() }))
	}
	if correlated && !r.decided {
		r.feedLiveness(ev)
		r.stepLine(ev)
	}
	r.after(r.m.Feed(claudecode.Step{Kind: claudecode.StepLine, Event: ev}))
	return ran
}

// feedLiveness feeds one correlated event to the A2 S4 report. Caller holds mu.
func (r *run) feedLiveness(ev claudecode.Event) {
	now := r.e.cfg.Now().UTC()
	switch {
	case ev.Init != nil:
		r.liveness.Init(now)
	case ev.Retry != nil:
		hint, source := execution.ClaudeRetryCause(ev.Retry.ErrorStatus, ev.Retry.ErrorStatusNull, ev.Retry.Error, ev.Retry.NoResponse)
		r.liveness.Retry(now, ev.Retry.Attempt, ev.Retry.HasAttempt, ev.Retry.MaxRetries, ev.Retry.HasMax, ev.Retry.RetryDelayMS, hint, source)
	case ev.Type == "assistant":
		tools := make([]execution.ClaudeTool, 0, len(ev.Blocks))
		for _, b := range ev.Blocks {
			if b.Type == "tool_use" {
				tools = append(tools, execution.ClaudeTool{CallID: b.ID, Name: b.Name, Since: now})
			}
		}
		r.liveness.Assistant(now, tools)
	case ev.Type == "user":
		ids := make([]string, 0, len(ev.ToolResults))
		for _, tr := range ev.ToolResults {
			ids = append(ids, tr.ToolUseID)
		}
		r.liveness.ToolResult(now, ids)
	case ev.Type == "result":
		// The result is terminal evidence; the block is cleared at once, even if
		// the verdict itself waits for EOF and the exit (A2.7).
		r.liveness.Clear()
	default:
		// tool_progress and an unrelated system event clear the retry state but do
		// not count as progress; only the listed events are progress.
		r.liveness.OtherEvent()
	}
}

// streamFailure records a reader failure for the report. A decoder bound is a
// reader failure but never counts; a raw stdout read error counts only while the
// run is undecided (the child is still attached). A terminal row, cap or exit
// grace is never a native-unavailable class. It is called from the reader
// goroutine without run.mu and takes it.
func (r *run) streamFailure(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.decided || r.m.Verdict().Decided {
		return
	}
	counting := !errors.Is(err, claudecode.ErrLineTooLong) && !errors.Is(err, claudecode.ErrStreamTooLarge)
	r.liveness.Unavailable(r.e.cfg.Now().UTC(), counting)
}

func (r *run) graceExpired() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.exited {
		return
	}
	r.after(r.m.Feed(claudecode.Step{Kind: claudecode.StepGraceExpired}))
}

func (r *run) capFired() { r.feed(claudecode.Step{Kind: claudecode.StepCap}) }

// attach records the started child, sends an interrupt that arrived before it
// existed, and starts the wall-clock cap.
func (r *run) attach(c Child) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.child = c
	r.view.State, r.view.Updated = "running", r.e.cfg.Now().UTC()
	if r.decided {
		r.view.State = r.verdict.State
	}
	runMax := r.runMax
	if runMax <= 0 {
		runMax = r.e.cfg.RunMax
		if r.ctr != nil && r.ctr.Works() && !r.create {
			_, runMax = r.workLimits() // RUN-LIMITS (D224 (1)); the console's value, LIMITS-IN-CONSOLE
		}
	}
	runMax = capFor(runMax, r.jobMinutes) // RUN-LIMITS: a job's own time, never more than the session's
	turns, _ := r.runLimits()
	r.view.Limits = &execution.RunLimits{MaxTurns: turns, MaxMinutes: int((runMax + time.Minute - 1) / time.Minute)} // RUN-ANSWERS (#3019): what THIS run was started with, the job's lower limits included
	r.timers = append(r.timers, time.AfterFunc(runMax, r.capFired))
	if r.pendingInt {
		r.pendingInt = false
		r.interrupt()
	}
}

func (r *run) stopTimers() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.timers {
		t.Stop()
	}
}

// markExited records the result of Wait. Only a Wait that returned a known status
// counts as a reap: it sets exited and frees a guard whose release was deferred. A Wait
// that returned Exit{Unknown:true} confirms nothing, so the child may still be alive:
// exited stays false and the guard stays held (the only recovery is a Bridge restart,
// the guard being memory-only).
//
// groupEmpty is the #242 residual check: the wrapper's known exit is not proof that the CLI
// behind `sudo` is gone, so a deferred guard release also needs the child's process group to
// be empty. With members left the guard stays held (a row 1 failed run stays held until a
// Bridge restart; an unknown run can be released by the operator once the group is empty).
func (r *run) markExited(x Exit, groupEmpty bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if x.Unknown {
		return
	}
	r.exited = true
	r.gone = groupEmpty
	r.esc = escDone
	if r.pendingRelease && groupEmpty {
		r.pendingRelease = false
		r.e.release(r.session, r.id)
	}
}

// waitGroupEmpty polls the child's process group until it is empty or GroupWait ends. A
// failing check counts as "not empty": every unknown fails closed.
func (r *run) waitGroupEmpty(c Child) bool {
	deadline := time.Now().Add(r.e.cfg.GroupWait)
	for {
		if empty, err := c.GroupEmpty(); err == nil && empty {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (r *run) isShut() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.shut
}

// startContextLocked is the context of the start of this run's child (Spec.Ctx), made on first use. Caller holds mu.
func (r *run) startContextLocked() context.Context {
	if r.startCtx == nil {
		r.startCtx, r.startCancel = context.WithCancel(context.Background())
	}
	return r.startCtx
}

// cancelStartLocked ends the start context. Caller holds mu.
func (r *run) cancelStartLocked() {
	r.startContextLocked()
	r.startCancel()
}

// startContext is the context for Spawner.Start: already over when the run was interrupted or closed before this point.
func (r *run) startContext() context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	ctx := r.startContextLocked()
	if r.pendingInt || r.shut {
		r.startCancel()
	}
	return ctx
}

// spawnFailed ends a run whose child was never made: a refusal of the Spawner with a closed word is kept for the person (and a create's definite refusal), whatever else it was is
// only "spawn_failed".
func (e *Executor) spawnFailed(r *run, err error) {
	var sr StartRefusal
	if errors.As(err, &sr) {
		r.startRefusal = sr.StartRefusedWord()
		var sl StartRefusalLimit
		if errors.As(err, &sl) {
			r.startLimit = sl.StartRefusedLimit()
		}
		var sd StartRefusalDetail
		if errors.As(err, &sd) {
			r.startDetail = sd.StartRefusedDetail() // LIVE-1 (task #2120): the numbers of the refusal, for its sentence
		}
	}
	r.feed(claudecode.Step{Kind: claudecode.StepSpawnFailed})
}

// readyContainer completes a Pending container view: the Spawner starts the workspace and gives the whole view, and the run's machine is made again from it (the init event of a work
// run shows the work tools). Nothing was sent to any child yet, and the machine has seen no step.
func (e *Executor) readyContainer(r *run) error {
	cs, ok := e.cfg.Spawner.(ContainerStarter)
	if !ok {
		return errors.New("runner: a container run with a pending view and no starter")
	}
	v, err := cs.StartContainer(r.startContext(), r.root)
	if err != nil {
		return err
	}
	if v.Pending || !claudecode.ContainerWorkDir(v.Dir) || (v.Rights != "" && v.Rights != RightsRead && v.Rights != RightsWork) {
		return errors.New("runner: the container view of a started workspace is not whole")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctr.Dir != v.Dir || r.ctr.ClaudeHost != v.ClaudeHost {
		return errors.New("runner: the container view changed while the workspace started")
	}
	r.ctr = &v
	if !r.create {
		r.m = e.containerMachine(r)
	}
	return nil
}

// work is the life of one child: spawn, prompt over stdin, decode, wait.
func (e *Executor) work(r *run, prompt string) {
	defer close(r.done)
	defer e.childDone()
	defer r.stopTimers()
	defer func() {
		r.mu.Lock()
		r.cancelStartLocked() // nothing waits on the start once the run is over
		r.mu.Unlock()
	}()

	if err := e.loginStart(r); err != nil { // LOGIN-ENDED (#2951): a login that ended refuses the start once, before a run is spent
		e.spawnFailed(r, err)
		return
	}
	if r.ctr != nil && r.ctr.Pending {
		// START-23-2: the workspace is stopped. The call that sent the prompt has long been answered; its start goes on here, interruptible, and a refusal of it is this run's closed word.
		if err := e.readyContainer(r); err != nil {
			e.spawnFailed(r, err)
			return
		}
	}
	argv, envCfg, err := e.buildArgv(r)
	if err == nil {
		err = e.checkArgv(r, argv)
	}
	var env []string
	if err == nil {
		env, err = claudecode.ScrubEnv(nil, envCfg)
	}
	if err != nil {
		r.feed(claudecode.Step{Kind: claudecode.StepSpawnFailed})
		return
	}
	if err == nil && r.adm != nil {
		// ADR-021 A1 section 3.3 item 8: immediately before exec, the whole chain (/ down to the project directory and the
		// transcript path) is re-checked; a component, a device or an inode that changed since admission refuses the start.
		err = r.adm.Recheck(e.cfg.SingleUser.Tree)
	}
	if err != nil {
		r.feed(claudecode.Step{Kind: claudecode.StepSpawnFailed})
		return
	}
	if r.isShut() {
		return // closed before any child existed: nothing was sent, the verdict stays as latched
	}
	child, err := e.cfg.Spawner.Start(Spec{Path: e.cfg.Wrapper, Argv: argv, Env: env, Dir: r.root, Ctx: r.startContext()})
	if err != nil {
		e.spawnFailed(r, err)
		return
	}
	r.attach(child)
	r.watchHolders()

	n, werr := child.WriteStdin([]byte(prompt))
	_ = child.CloseStdin()
	if werr != nil || n < len(prompt) {
		r.feed(claudecode.Step{Kind: claudecode.StepStdinFailed, Accepted: n})
		// Whatever the verdict, a child that did not get its prompt is not left running.
		r.mu.Lock()
		r.interrupt()
		r.mu.Unlock()
	}

	dec := claudecode.NewDecoder(child.Stdout(), claudecode.Limits{})
	broken := false
	var streamErr error
	for {
		ev, err := dec.Next()
		if err == nil {
			r.line(ev)
			continue
		}
		streamErr = err
		broken = err != io.EOF
		break
	}
	if broken {
		// The stream is unusable. It is fed BEFORE EOF and exit (§3 row 8 depends on
		// the order), and the rest of stdout is drained and discarded so the child can
		// finish; the wall-clock cap still bounds it.
		r.streamFailure(streamErr)
		r.feed(claudecode.Step{Kind: claudecode.StepStreamBroken})
		// Bounded (#236 P3-6): a child that keeps writing cannot hold this loop for the
		// whole wall-clock cap. At the bound the loop stops reading; the stream is broken
		// already, so the verdict does not depend on what is left, and the cap, the exit
		// grace and the §4 escalation still end a child that now blocks on a full pipe.
		_, _ = io.CopyN(io.Discard, child.Stdout(), e.cfg.DrainMax)
	}
	r.feed(claudecode.Step{Kind: claudecode.StepEOF})
	x := child.Wait()
	groupEmpty := true
	if !x.Unknown {
		groupEmpty = r.waitGroupEmpty(child)
	}
	if !x.Unknown && groupEmpty && x.OutOfMemory { // FIX-2267 (review #2272 P3-4): only an exit that stays known (below, a live group makes it unknown) is told memory ended it
		r.mu.Lock()
		r.oom, r.oomMiB = true, x.MemoryMiB // read by sync when the exit decides the verdict
		r.mu.Unlock()
	}
	if !x.Unknown && groupEmpty && (x.OutOfMemory || x.MemoryKilled) { // OUT-OF-MEMORY (task #2753): the note of the result, from the daemon's word only; said before the terminal state is
		r.mu.Lock()
		r.view.OutOfMemory = &execution.OutOfMemory{LimitMiB: x.MemoryMiB, Sentence: reasontext.MemoryKilled(x.MemoryMiB)}
		r.mu.Unlock()
	}
	r.markExited(x, groupEmpty)
	if !x.Unknown && groupEmpty && x.Left > 0 && r.ctr != nil && r.ctr.Works() { // D122: only a work run in a workspace's container has a count; a host run or a read-only run never does, whatever its child says: said before the terminal state is, so the first status that says the run ended says how many processes stayed
		r.mu.Lock()
		r.view.LeftProcesses = x.Left
		r.mu.Unlock()
	}
	if !groupEmpty {
		// A known wrapper exit with the group still populated: the exit status of the wrapper
		// does not prove the run ended (ADR-021 §4 process tree). The machine gets an unknown
		// exit, so the verdict is unknown and nothing releases the guard.
		x = Exit{Unknown: true}
	}
	r.feed(claudecode.Step{Kind: claudecode.StepExit, ExitCode: x.Code, ExitSignal: x.Signal, ExitUnknown: x.Unknown})
	e.autoReleaseCreate(r, r.verdictCopy()) // task #1284: a create refused at init verification does not keep its guard
}

// buildArgv builds the argv and the environment configuration of the run's profile: the two-user shape, the S1 create
// bootstrap, the ADR-035 worker shape or the single-user read-only shape.
func (e *Executor) buildArgv(r *run) ([]string, claudecode.EnvConfig, error) {
	envCfg := e.cfg.Env
	su := e.cfg.SingleUser
	switch {
	case su == nil:
		argv, err := claudecode.BuildArgv(claudecode.ArgvConfig{UUID: r.uuid, Model: r.model, MaxTurns: r.turns(e.cfg.MaxTurns), MaxBudgetUSD: e.cfg.MaxBudgetUSD,
			Root: r.root, Tools: e.cfg.Tools, ConfigDir: e.cfg.ConfigDir})
		return argv, envCfg, err
	case r.create && r.ctr != nil:
		// D101 item 2: the bootstrap in a workspace's container, rendered from the container's own paths
		argv, err := claudecode.BuildContainerCreateArgv(claudecode.CreateArgvConfig{UUID: r.uuid, Model: r.model, Root: r.ctr.Dir})
		envCfg.SingleUser = true
		return argv, envCfg, err
	case r.ctr != nil && r.ctr.Works():
		// WS-WRITE (D119): a run that may write and run commands, in a workspace whose container is the boundary
		// RUN-LIMITS (D224 (1)): a run that works has the worker's limits, not the read-only question's
		workTurns, _ := r.workLimits()
		argv, err := claudecode.BuildContainerWorkArgv(claudecode.ContainerWorkArgvConfig{UUID: r.uuid, Model: r.model, MaxTurns: r.turns(workTurns), MaxBudgetUSD: e.cfg.WorkMaxBudgetUSD,
			Root: r.ctr.Dir, Transcript: r.ctrTranscript})
		envCfg.SingleUser = true // no CLAUDE_CODE_SUBPROCESS_ENV_SCRUB (D123): it would make every Bash command ask for bubblewrap, which the container cannot give
		return argv, envCfg, err
	case r.ctr != nil:
		// D101 item 2: a read-only resume in a workspace's container: the transcript and the settings as the container sees them
		argv, err := claudecode.BuildContainerArgv(claudecode.ContainerArgvConfig{UUID: r.uuid, Model: r.model, MaxTurns: r.turns(e.cfg.MaxTurns), MaxBudgetUSD: e.cfg.MaxBudgetUSD,
			Root: r.ctr.Dir, Tools: e.cfg.Tools, Transcript: r.ctrTranscript})
		envCfg.SingleUser = true
		return argv, envCfg, err
	case r.create:
		// ADR-035 S1: the create-only shape, checked by its own allow-pattern (never the resume checkers). Under a worker root the
		// bootstrap runs with that worker's CLAUDE_CONFIG_DIR, so the session is created where its worker runs look for it.
		argv, err := claudecode.BuildCreateArgv(claudecode.CreateArgvConfig{UUID: r.uuid, Model: r.model, Root: r.root, Home: su.Home, Deny: su.Deny})
		envCfg.SingleUser = true
		if r.workerRoot != "" {
			w, werr := claudecode.WorkerName(r.workerRoot)
			if werr != nil || su.Worker == nil {
				return nil, envCfg, errors.New("runner: the worker of the create is not configured")
			}
			envCfg.CreateConfigDir = su.Worker.Policy.ConfigDir(w)
			envCfg.CreateAccountExtensions = su.Worker.Policy.AccountExtensions
		}
		return argv, envCfg, err
	case r.worker != nil:
		w := su.Worker
		argv, err := claudecode.BuildWorkerArgv(claudecode.WorkerArgvConfig{UUID: r.uuid, Model: r.model, MaxTurns: r.turns(w.MaxTurns),
			MaxBudgetUSD: w.MaxBudgetUSD, Transcript: r.transcript, Run: *r.worker})
		envCfg.Worker = claudecode.WorkerEnvOf(*r.worker)
		return argv, envCfg, err
	default:
		argv, err := claudecode.BuildArgv(claudecode.ArgvConfig{UUID: r.uuid, Model: r.model, MaxTurns: r.turns(e.cfg.MaxTurns), MaxBudgetUSD: e.cfg.MaxBudgetUSD,
			Root: r.root, Tools: e.cfg.Tools, SingleUser: &claudecode.SingleUser{Home: su.Home, Transcript: r.transcript, Deny: su.Deny}})
		envCfg.SingleUser = true
		return argv, envCfg, err
	}
}

// checkArgv applies the ONE allow-pattern of the run's profile (ADR-035 3.5): a switch, never an ||, so an argv of another
// shape (a worker argv for a read-only run, a resume argv for a create) is refused at exec time.
func (e *Executor) checkArgv(r *run, argv []string) error {
	su := e.cfg.SingleUser
	switch {
	case su == nil:
		return claudecode.CheckArgv(argv)
	case r.create && r.ctr != nil:
		return claudecode.CheckArgvContainerCreate(argv)
	case r.ctr != nil && r.ctr.Works():
		return claudecode.CheckArgvContainerWork(argv)
	case r.ctr != nil:
		return claudecode.CheckArgvContainer(argv)
	case r.create:
		return claudecode.CheckArgvCreate(argv, su.Home, su.Deny)
	case r.worker != nil:
		return claudecode.CheckArgvWorker(argv, *r.worker)
	default:
		return claudecode.CheckArgvSingleUser(argv, su.Home, su.Deny)
	}
}

// unreaped reports whether the run's child was started and is not confirmed reaped: either
// the run is still working, or its Wait returned an unknown status (#253 P3-3: the pipeline
// ended, but the child, or a member of its group, may still be alive and the guard stays held).
func (r *run) unreaped() bool {
	select {
	case <-r.done:
	default:
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.child != nil && !r.exited
}

// ---- ADR-035 slice S3: a holder that appears mid-run -------------------------------------------------------------------

// watchHolders starts the 30 s scan of a worker run (ADR-035 section 4). A holder that appears while Cirak's own run goes makes the Bridge
// interrupt its OWN child through the existing interrupt path: the run ends interrupted with stop_reason concurrent_writer and the guard is
// released normally (Q4). It never signals the other process. A scan that fails mid-run does not interrupt (nothing was proved) and the next
// tick tries again.
func (r *run) watchHolders() {
	w := r.e.cfg.SingleUser
	if w == nil || w.Worker == nil || w.Worker.Holders == nil || r.worker == nil || r.create {
		return // a create bootstrap carries r.worker for the extension policy only: there is no transcript to hold yet
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.scheduleHolderTick()
}

// scheduleHolderTick arms the next scan. Caller holds mu.
func (r *run) scheduleHolderTick() {
	if r.decided || r.exited || r.shut {
		return
	}
	r.timers = append(r.timers, time.AfterFunc(r.e.cfg.SingleUser.Worker.HolderTick, r.holderTick))
}

func (r *run) holderTick() {
	w := r.e.cfg.SingleUser.Worker
	r.mu.Lock()
	if r.decided || r.exited || r.shut {
		r.mu.Unlock()
		return
	}
	dir := r.root
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), claudecode.DefaultScanBound+time.Second)
	hits, err := w.Holders.HolderHits(ctx, dir, r.e.ownPIDs(), claudecode.OwnRun{PID: r.childPID(), UUID: r.uuid})
	cancel()
	var tripped []claudecode.HolderHit
	defer func() { // after mu is released: the one log line of a concurrent_writer decision (D93 item 1)
		if tripped != nil && r.e.cfg.OnConcurrentWriter != nil {
			r.e.cfg.OnConcurrentWriter(r.session, r.id, tripped)
		}
	}()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.decided || r.exited || r.shut {
		return
	}
	if err == nil && len(hits) > 0 {
		if r.m.Verdict().Decided {
			return
		}
		r.view.StopReason = "concurrent_writer"
		tripped = hits
		for i, h := range hits {
			if i == claudecode.MaxHolderPIDs {
				break
			}
			r.view.StopDetail = append(r.view.StopDetail, execution.StopHolder{PID: h.PID, Comm: h.Comm, Reason: h.Reason})
		}
		r.after(r.m.Feed(claudecode.Step{Kind: claudecode.StepUserInterrupt}))
		r.interrupt()
		return
	}
	r.scheduleHolderTick()
}

// workerName is the worker of this run (empty for a run that is not a worker run).
func (r *run) workerName() string {
	if r.worker == nil {
		return "<worker>"
	}
	return r.worker.Name
}

// childPID is the pid of the run's own child, 0 before it starts (D93 item 2: the root of the descendant exception).
func (r *run) childPID() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.child == nil {
		return 0
	}
	return r.child.Pid()
}

// deniedIDs are the tool_use ids of the result's permission_denials, for the history's turn_end (TOOL-OUTCOME); the store bounds and closes the list.
func deniedIDs(ds []claudecode.Denial) []string {
	var out []string
	for _, d := range ds {
		if d.ToolUseID != "" {
			out = append(out, d.ToolUseID)
		}
	}
	return out
}

// limitStop sets the own word of a run that ended at a limit (RUN-LIMITS, #2773): stop_reason limit_turns, limit_budget or limit_time. The state stays what it was (failed, or unknown for
// the wall-clock cap), so an older client that reads only the state is unchanged; a stop the Bridge itself made (concurrent_writer) keeps its word.
func (r *run) limitStop(x *execution.Execution, v claudecode.Verdict) {
	if x.StopReason != "" {
		return
	}
	switch {
	case v.LoginEnded && v.State != "completed", v.Detail == "spawn_failed" && r.startRefusal == claudecode.LoginEndedWord: // LOGIN-ENDED (#2951)
		x.StopReason = claudecode.LoginEndedWord
	case v.State == "failed" && v.Code == "ERROR_MAX_TURNS":
		x.StopReason = "limit_turns"
	case v.State == "failed" && v.Code == "ERROR_MAX_BUDGET_USD":
		x.StopReason = "limit_budget"
	case v.State == "unknown" && v.Reason == "MONITOR_EXPIRED" && v.Detail == "wall_clock_cap":
		x.StopReason = "limit_time"
	}
}

// jobMinute is the length of one of the minutes a job may name (max_minutes); a test shortens it to see a job's own time end a run.
var jobMinute = time.Minute

// capFor is the wall-clock cap with a job's own minutes: the lower of the two, zero minutes meaning none named.
func capFor(runMax time.Duration, jobMinutes int) time.Duration {
	if j := time.Duration(jobMinutes) * jobMinute; j > 0 && j < runMax {
		return j
	}
	return runMax
}

// turns is the turn limit of this run: the session's own, or the lower one named for this job.
func (r *run) turns(def int) int {
	if r.jobTurns > 0 && r.jobTurns < def {
		return r.jobTurns
	}
	return def
}

// workLimits are the steps and the time of this run that works: the console's value of its project or the configured one, read once and kept for the whole run (LIMITS-IN-CONSOLE).
func (r *run) workLimits() (int, time.Duration) {
	r.workOnce.Do(func() { r.workTurns, r.workMax = r.e.workLimits(r.root) })
	return r.workTurns, r.workMax
}

// runLimits are the turns and the wall-clock cap this run was started with (a job's own lower limits included).
func (r *run) runLimits() (turns int, runMax time.Duration) {
	e := r.e
	switch {
	case r.worker != nil && e.cfg.SingleUser != nil && e.cfg.SingleUser.Worker != nil:
		turns, runMax = e.cfg.SingleUser.Worker.MaxTurns, r.runMax
	case r.ctr != nil && r.ctr.Works() && !r.create:
		turns, runMax = r.workLimits()
	default:
		turns, runMax = e.cfg.MaxTurns, r.runMax
		if runMax <= 0 {
			runMax = e.cfg.RunMax
		}
	}
	return r.turns(turns), capFor(runMax, r.jobMinutes)
}

// limitSentence says which limit ended the run, that its work is kept and how to go on (RUN-LIMITS item 3). It names no path and no output text.
func (r *run) limitSentence(reason string) string {
	turns, runMax := r.runLimits()
	var what string
	switch reason {
	case "limit_turns":
		what = "the run reached its limit of " + strconv.Itoa(turns) + " turns"
	case "limit_budget":
		what = "the run reached its budget limit"
	default:
		what = "the run reached its time limit of " + strconv.Itoa(int((runMax+time.Minute-1)/time.Minute)) + " min"
	}
	return what + "; its work is kept in the agent's copy; send another prompt to go on"
}

// stepKey is the run's agent on the steps Board, "" for a run that is not an agent's in a workspace (a host run, a create). Caller holds mu or is the starter.
func (r *run) stepKey() string {
	if r.e.cfg.Steps == nil || r.ctr == nil || r.create {
		return ""
	}
	return steps.Key(r.ctr.ClaudeHost, r.ctr.Dir)
}

// stepBegin notes that the agent's run starts (LIVE-1, #3001).
func (r *run) stepBegin() {
	if k := r.stepKey(); k != "" {
		r.e.cfg.Steps.Begin(k, r.e.cfg.Now().UTC())
	}
}

// stepLine notes the steps of one event: a text of the assistant is a thought, a tool use a step of the kind its name and input give, a tool result that failed (or ended well) marks its own step. Only the kind and a
// file's base name are kept (steps.Classify). Caller holds mu.
func (r *run) stepLine(ev claudecode.Event) {
	if ev.Init != nil {
		r.initModel = ev.Init.Model
	}
	k := r.stepKey()
	if k == "" {
		return
	}
	b, now := r.e.cfg.Steps, r.e.cfg.Now().UTC()
	if ev.Init != nil {
		b.SetModel(k, ev.Init.Model)
	}
	helper := strings.HasPrefix(ev.Thread, "sub:")
	for _, bl := range ev.Blocks {
		switch bl.Type {
		case "text":
			b.Add(k, "", steps.Think, "", helper, now)
		case "tool_use":
			kind, name := steps.Classify(bl.Name, bl.Input)
			b.Add(k, bl.ID, kind, name, helper, now)
		}
	}
	for _, tr := range ev.ToolResults {
		switch {
		case tr.IsError == nil: // the result says neither: nothing is known of how it ended
		case *tr.IsError:
			b.Fail(k, tr.ToolUseID)
		default: // LIVE-NITS (#3100 item 6): it ended well, so a newest test that passed takes the red of the tests away
			b.Pass(k, tr.ToolUseID)
		}
	}
}

// stepEnd notes how the agent's run ended. Caller holds mu.
func (r *run) stepEnd(state, stopReason string, at time.Time) {
	if k := r.stepKey(); k != "" {
		r.e.cfg.Steps.Finish(k, steps.EndOf(state, stopReason), at)
	}
}
