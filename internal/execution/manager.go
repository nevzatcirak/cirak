// Package execution tracks in-memory, at-most-once submissions to existing sessions.
package execution

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/steps"
)

type Runner interface {
	Get(context.Context, string) (opencode.Session, error)
	Permissions(context.Context) ([]opencode.Permission, error)
	History(context.Context, string) ([]opencode.Message, error)
	Status(context.Context) (map[string]opencode.Status, error)
	Prompt(context.Context, string, string, string) error
	Abort(context.Context, string) error
}

// RequestRunner is the optional interface a Runner implements to receive the model/agent pair.
type RequestRunner interface {
	PromptRequest(context.Context, opencode.PromptRequest) error
}

// PromptSpec is one admission. Validate runs after the replay/pending/archive/busy checks and before
// the idempotency key is reserved; it may read the native server and must not submit.
type PromptSpec struct {
	Session  string
	Prompt   string
	Key      string
	Model    string
	Agent    string
	Validate func(context.Context) error
	// SettleOrphan (OC-ORPHAN #3212) asks the admission to give up an assistant message that never ended when the native evidence proves it an orphan (orphan.go). OrphanSettled, when set, gets the
	// native id of the message that was given up (for the audit line). Nothing is given up without the flag.
	SettleOrphan  bool
	OrphanSettled *string
}
type Error struct {
	Code        string `json:"code"`
	Message     string `json:"message"`
	Retryable   bool   `json:"retryable"`
	ExecutionID string `json:"execution_id,omitempty"`
	// ADR-024 section 4: three additive optional fields, used only by reply_permission.
	// AttemptID and Attempt accompany UNKNOWN_OUTCOME only; Reason is a closed enum
	// (permissionreply.go) and never replaces Code.
	AttemptID string `json:"attempt_id,omitempty"`
	Attempt   int    `json:"attempt,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func (e *Error) Error() string        { return e.Code + ": " + e.Message }
func Fail(code, message string) error { return &Error{Code: code, Message: message} }

// Unresolved describes an outcome requiring evidence, never a native failure.
type Unresolved struct {
	Reason        string     `json:"reason"`
	Since         time.Time  `json:"since"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
}

// LocalFailure is Bridge evidence of a failure before native Prompt invocation.
// RecordedAt is a local observation time, never a native completion timestamp.
type LocalFailure struct {
	Code       string    `json:"code"`
	RecordedAt time.Time `json:"recorded_at"`
}

type Execution struct {
	ID string `json:"execution_id"`
	// owner is the owner of the record (ADR-044 P1): empty for the fixed owner; read by the Bridge only (OwnerOf).
	owner     string // unexported: in no schema and no JSON of a tool (SetOwner, OwnerStored)
	SessionID string `json:"session_id"`
	MessageID string `json:"message_id"`
	// Model is the model this run was ASKED to use (the prompt's, else the agent's kept one, else the configured default); empty when none was named. It is never what ran.
	Model string `json:"model,omitempty"`
	// ModelRan is the model the run really used, as the harness's own stream said it (MODEL-PER-AGENT-2, D245 item 9); absent until the stream says it, and absent when it never does:
	// never the asked one in its place. ModelRanShort is its readable form made by a rule ("Opus 5.6"), absent when the rule does not know the shape.
	ModelRan      string `json:"model_ran,omitempty"`
	ModelRanShort string `json:"model_ran_short,omitempty"`
	// ModelFrom says where Model came from: "prompt" (named in this prompt, which is now the agent's model for later ones), "agent" (the agent's kept model) or absent (the configured default).
	ModelFrom      string      `json:"model_from,omitempty"`
	Agent          string      `json:"agent,omitempty"`
	State          string      `json:"state"`
	Error          string      `json:"error,omitempty"`
	Started        time.Time   `json:"started_at"`
	Updated        time.Time   `json:"updated_at"`
	Ended          *time.Time  `json:"ended_at,omitempty"`
	Unresolved     *Unresolved `json:"unresolved,omitempty"`
	MonitorEndedAt *time.Time  `json:"monitor_ended_at,omitempty"`
	// MonitorUntil is the latest time the Bridge follows this run in the background (the window, or monitor_max past it while the run shows signs of life); send_prompt says it (OC-RUN, #3177).
	MonitorUntil *time.Time    `json:"monitor_until,omitempty"`
	ReconciledAt *time.Time    `json:"reconciled_at,omitempty"`
	LocalFailure *LocalFailure `json:"local_failure,omitempty"`
	Liveness     *Liveness     `json:"liveness,omitempty"`
	// Limits is what THIS run may use (RUN-LIMITS, #2773): turns and minutes. Said by send_prompt for a Claude Code session; absent elsewhere.
	Limits *RunLimits `json:"limits,omitempty"`
	// RetryAttemptSince is the ADR-017 A2 first observation of the current retry
	// attempt (Bridge clock). It is report-only memory for retry_overdue on the
	// execution record, not part of the per-probe liveness block; it is cleared
	// when the attempt number changes, the retry ends or the status is no longer
	// retry.
	RetryAttemptSince *time.Time `json:"retry_attempt_since,omitempty"`
	// UnavailableSince is the ADR-017 A2 S3 first observation of the current
	// native-read failure window (Bridge clock), stored on the execution record,
	// not in the per-probe liveness block; it is cleared by a successful probe
	// or by any non-counting failure. Report-only memory.
	UnavailableSince *time.Time `json:"unavailable_since,omitempty"`
	// PermissionRejection is the ADR-018 (d) report-only block; see rejection.go.
	PermissionRejection *PermissionRejection `json:"permission_rejection,omitempty"`
	// PendingPermission and PendingPermissionCount are the ADR-024 S1 report-only
	// exposure of a pending native permission request; see pendingpermission.go.
	// They are present only while the state is waiting_for_permission.
	PendingPermission      *PendingPermission `json:"pending_permission,omitempty"`
	PendingPermissionCount *int               `json:"pending_permission_count,omitempty"`
	// PendingPermissionNote (ASK-STUCK #3217) says what can be done when a question waits and pending_permission is absent (the request is not verified as this run's: ADR-024 A1.1, the permission
	// incarnation is off by default): a closed sentence, no native text.
	PendingPermissionNote string `json:"pending_permission_note,omitempty"`
	// GuardReleasedAt is set only by the ADR-020 (b) operator release.
	GuardReleasedAt *time.Time `json:"guard_released_at,omitempty"`
	// ADR-021 §9, Claude Code harness only; all omitted for OpenCode, whose responses
	// stay byte-identical. ChildUnconfirmed is audit information on an unknown verdict
	// whose child may still be alive (rows 0, 9, 6a, 6b); the guard release tests the
	// child's present facts, not this flag.
	ChildUnconfirmed  bool               `json:"child_unconfirmed,omitempty"`
	PermissionDenials []PermissionDenial `json:"permission_denials,omitempty"`
	// CostUSDReported is the figure the CLI reported at the end of the run (total_cost_usd). For a RESUMED session it is the session's whole spend so far, not the run's own (RUN-COST, D229:
	// the Agent SDK's cost tracking says so); CostUSDRun is this run's own spend, the difference to the session's total before it, and is ABSENT when that is not known (a first record,
	// a total that went down, a run with no figure before it). Never a guess.
	CostUSDReported float64  `json:"cost_usd_reported,omitempty"`
	CostUSDRun      *float64 `json:"cost_usd_run,omitempty"`
	// Record is present only on an answer read from the history store because the Bridge's memory has no such execution (it restarted): where the answer comes from and what it lacks.
	Record *RecordNote `json:"record,omitempty"`
	Exit   *ExitInfo   `json:"exit,omitempty"`
	// LeftProcesses is how many processes a WORK run left behind in its workspace (D122: a dev server, `nohup`, `setsid`) when the run ended as proven: a number, never a name or a command
	// line. Claude Code harness, work runs in a workspace's container only; omitted when none stayed and for every other run.
	LeftProcesses int `json:"left_processes,omitempty"`
	// OutOfMemory (OUT-OF-MEMORY, task #2753, D219 (6)) says the daemon saw an out-of-memory kill of the workspace's container during the run: a process of the workspace was ended
	// (a build or an install the agent ran, live: `npm install` exit 137), or the run itself (then Error carries workspace_out_of_memory too). Only from the daemon's own word, never
	// from an exit of 137. Claude Code harness, runs in a workspace's container only; omitted otherwise.
	OutOfMemory *OutOfMemory `json:"out_of_memory,omitempty"`
	// StopReason names why the Bridge itself ended the run, when it did (ADR-035 S3: concurrent_writer, an interactive claude appeared on the
	// session during the run), or that the run reached a limit (RUN-LIMITS, #2773: limit_turns, limit_budget, limit_time; the state stays failed, or unknown for the clock).
	// Claude Code harness only; omitted otherwise.
	StopReason string `json:"stop_reason,omitempty"`
	// StopDetail names, for a concurrent_writer stop, the processes that tripped it (D93 item 1): pid, comm and the closed reason, at most eight. It
	// carries no path, no command line and nothing of environ.
	StopDetail []StopHolder `json:"stop_detail,omitempty"`
}

// OutOfMemory is the note of an out-of-memory kill in a run's window: the workspace's memory limit then (0: not known) and the plain sentence with the way to the limit.
type OutOfMemory struct {
	LimitMiB int    `json:"limit_mib,omitempty"`
	Sentence string `json:"sentence"`
}

// RecordNote (RUN-RECORD, D229 item 1) says an execution's answer was read from the history store, not from a live run: Source is always "history_record"; EndedBy is "bridge_restart" for a run
// the restart cut (its end is not known: the state is "unknown", never "completed") and empty otherwise; Missing names the fields a record cannot give (the live run's guard, key, rights,
// liveness, denial detail and exit are not restored: nothing of the live run comes back to life from a record).
type RecordNote struct {
	Source  string   `json:"source"`
	EndedBy string   `json:"ended_by,omitempty"`
	Note    string   `json:"note"`
	Missing []string `json:"missing"`
}

// StopHolder is one process that tripped a concurrent_writer stop: its pid, its comm (at most 15 printable ASCII bytes, empty when unreadable) and the
// reason it counted (family_exe, node_claude or unreadable).
type StopHolder struct {
	PID    int    `json:"pid"`
	Comm   string `json:"comm,omitempty"`
	Reason string `json:"reason"`
}

// PermissionDenial is one entry of a Claude result's permission_denials, reduced to the
// tool and a bounded, redacted input summary (ADR-021 §7: report-only, never authority).
type PermissionDenial struct {
	ToolName string `json:"tool_name"`
	Input    string `json:"input,omitempty"`
}

// ExitInfo is the exit class of a Claude child only: zero, nonzero, signal, unknown or none.
type ExitInfo struct {
	Class string `json:"class"`
}
type run struct {
	mu             sync.Mutex
	index          uint64 // the insertion index assigned at creation (ADR-031 S3); written once before the run is published
	view           Execution
	native         string
	runner         Runner
	model, agent   string
	messages       []opencode.Message
	abortRequested bool
	// Protected by mu; set once immediately before invoking Runner.Prompt.
	// A true value is conservative even if the transport sends no bytes.
	submissionAttempted           bool
	op                            chan struct{}
	monitorDone                   bool
	directory, canonicalDirectory string
	workspace                     os.FileInfo
	flight                        *reconciliation
	nextProbe                     time.Time
	probeError                    error
	observationValid              bool
	// ADR-017 A2 S1: Bridge-clock memory of the current retry attempt, guarded by
	// mu. retryAttemptSeen is the attempt value last observed (-1 when absent or
	// malformed); all zero means no retry is being tracked.
	retrySince       time.Time
	retryAttemptSeen int64
	// ADR-017 A2 S3: Bridge-clock start of the current native-read failure
	// window, guarded by mu (zero = no window).
	unavailableSince time.Time
	// ADR-024 A1 S7: the continuity epoch armed at admission ("" = none, never verifiable).
	submitEpoch string
	// ADR-034 S1: wake is created by a waiter and closed (then nil) by setViewLocked on every view change; waiting marks the one wait
	// allowed per execution. Both are guarded by mu.
	wake    chan struct{}
	waiting bool
	// toolLongSaid is the start of the tool whose "running long" remark wait_execution has already said (#2776); zero when none.
	toolLongSaid time.Time
	// OPENCODE-LIVE (#3089, D250): the callIDs (or message#index) of the tool parts the probe has already turned into a step, and whether each was marked failed (1 added, 2 failed). Touched only by the probe,
	// which runs under op, so it needs no lock. Bounded by maxStepParts.
	stepSeen map[string]uint8
	// BUG-UNKNOWN-BUSY (#993): the history read failure classes already logged for this run (a probe repeats every interval). Guarded by mu.
	historyFailuresLogged map[string]bool
	// OC-RUN (#3177): what the last looks saw, guarded by mu. quietSince is the start of the streak of looks that found nothing alive (native not busy or retrying, no permission
	// pending, the newest message not written to since the look before, or the read failed); quietLooks counts them. One look that is not quiet clears it. lastAlive and lastLookOK
	// are the last look's answer (the settlement of interrupt_execution reads them); progressAt is the newest time the native side wrote to the run's messages.
	quietSince time.Time
	quietLooks int
	lastAlive  bool
	lastIdle   bool // the last look read the status as idle or left the session out
	lastLookOK bool
	progressAt time.Time
	// CONSOLE-S5a: the manager to tell when the state changes, the title the native session had when the run began, and the state last told. Guarded by mu.
	mgr     *Manager
	title   string
	emitted string
}
type Manager struct {
	// board (OPENCODE-LIVE, #3089, D250) holds the steps and the model of the runs this Manager monitors, keyed by steps.OpenCodeKey. Only the probe writes it, from the history it already reads.
	board *steps.Board
	// observer is told of every change of an execution's state (SetObserver).
	observer atomic.Pointer[func(Event)]
	// waits counts the wait_execution calls in flight (ADR-034 S1); at most MaxWaits.
	waits atomic.Int32
	// waitLoops counts the snapshot iterations of all waits (a busy poll would make it grow with time; tests only).
	waitLoops atomic.Int64
	mu        sync.Mutex
	r         Runner
	runs      map[string]*run
	// nextIndex is the insertion-index counter (ADR-031 S3): each published run takes the next value, under mu.
	nextIndex uint64
	busy      map[string]string
	// ADR-022 5.1 / ADR-025 4.3: the lifecycle reservation kind. A separate table so no
	// execution ID, x.op or ADR-020 release can ever match it.
	lifecycle         map[string]string
	archiveCheck      atomic.Pointer[func(string) bool]
	incarnation       atomic.Pointer[incarnationBox]
	keys              map[string]string
	fingerprints      map[string][32]byte
	pending           map[string]chan struct{}
	ctx               context.Context
	cancel            context.CancelFunc
	wg                sync.WaitGroup
	timeout, interval time.Duration
	closed            bool
	reconcileTimeout  time.Duration
	reconcileSlots    chan struct{}
	admissionSlots    chan struct{}
	// ADR-017 option (a): report-only liveness. stallThreshold is the NO_PROGRESS
	// report threshold; clock is the liveness observation clock (tests replace it
	// before the first Send). noLiveness disables the report for comparison tests
	// only; it is never set outside this package.
	stallThreshold time.Duration
	// toolLongThreshold is the ADR-017 A2 S2 TOOL_RUNNING_LONG threshold
	// (tool_long_s, default 600 s). S3 wires the operator override; S2 applies
	// the default.
	toolLongThreshold time.Duration
	clock             func() time.Time
	noLiveness        bool
	// ADR-018 (d): optional in-memory witness for basis native_event.
	witness rejectionWitness
	// ADR-024 S1: optional source for the verified pending_permission object.
	permSource permissionSourceRef
	// ADR-024 S3: the reply_permission record map (memory-only, ADR-010), the native reply
	// seam, the attempt writer and the Bridge process start time (audit field).
	replyMu      sync.Mutex
	replies      map[replyKey]*replyRecord
	replier      replierRef
	attempts     attemptRef
	processStart string
	// releaseSleep replaces the ADR-020 settle sleep in tests only.
	releaseSleep func(context.Context, time.Duration) error
	// monitorMax is how long the monitor follows a run that is still natively busy when timeout passes (0: it does not). Set by
	// NewWithLiveness; New keeps the single 5 minute window.
	monitorMax time.Duration
	// settled is, per native session, the end of the newest run interrupt_execution settled (OC-RUN, #3177); guarded by mu.
	settled map[string]time.Time
	// orphanGap is the time between the two looks that call an unfinished message an orphan (OC-ORPHAN #3212).
	orphanGap time.Duration
	// orphaned is, per native session, the time of the newest write of an orphaned message that settle_orphan gave up; it is not dropped when the next prompt is admitted (guarded by mu).
	orphaned map[string]time.Time
}

func New(r Runner) *Manager { return NewWithTiming(r, 5*time.Minute, 500*time.Millisecond) }
func NewWithTiming(r Runner, timeout, interval time.Duration) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{board: steps.NewBoard(), r: r, runs: map[string]*run{}, busy: map[string]string{}, lifecycle: map[string]string{}, keys: map[string]string{}, fingerprints: map[string][32]byte{}, pending: map[string]chan struct{}{}, ctx: ctx, cancel: cancel, timeout: timeout, interval: interval, replies: map[replyKey]*replyRecord{}, processStart: time.Now().UTC().Format("2006-01-02T15:04:05Z"), reconcileTimeout: 5 * time.Second, orphanGap: 5 * time.Second, reconcileSlots: make(chan struct{}, 4), admissionSlots: make(chan struct{}, 4), stallThreshold: defaultStallThreshold, toolLongThreshold: defaultToolLongThreshold, clock: time.Now}
}
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.cancel()
	m.mu.Unlock()
	m.wg.Wait()
	m.mu.Lock()
	runs := make([]*run, 0, len(m.runs))
	for _, x := range m.runs {
		runs = append(runs, x)
	}
	m.mu.Unlock()
	for _, x := range runs {
		x.mu.Lock()
		if !terminal(x.view.State) {
			unresolved(x, "MANAGER_CLOSED", "bridge shutdown; native work may continue", time.Now().UTC(), false)
		}
		x.mu.Unlock()
	}
}
func token() string {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}

var lastMessageClock atomic.Uint64

// OpenCode ascending IDs encode milliseconds and a 12-bit counter in 6 bytes.
// Random-only IDs can reorder user history and break the native context builder.
func messageID() string {
	var clock uint64
	for {
		previous := lastMessageClock.Load()
		clock = uint64(time.Now().UnixMilli()) << 12
		if clock <= previous {
			clock = previous + 1
		}
		if lastMessageClock.CompareAndSwap(previous, clock) {
			break
		}
	}
	return fmt.Sprintf("msg_%012x%s", clock&((1<<48)-1), token()[:14])
}
func terminal(s string) bool { return s == "completed" || s == "failed" || s == "interrupted" }

// UnresolvedRun names one execution whose verdict is unknown while its child is GONE (it exited and its process group is empty):
// it still counts as in flight (the session guard is held, D14 Q3), but nothing is running. Only closed, bounded identifiers.
type UnresolvedRun struct {
	SessionID   string `json:"session_id"`
	ExecutionID string `json:"execution_id"`
}

// InFlightRun names one execution that counts as in flight, for the operator guard (#3211). It carries closed,
// bounded identifiers and one closed word only: no title, prompt or path.
const (
	InFlightWorking   = "working"
	InFlightNoAnswer  = "no_answer"
	MaxInFlightListed = 10
)

type InFlightRun struct {
	SessionID   string `json:"session_id"`
	ExecutionID string `json:"execution_id"`
	Started     string `json:"started"`
	State       string `json:"state"`
}

// InFlight returns the number of executions a restart would lose: every run
// whose state is not terminal (submitting, running or unknown). It is the
// read-only source of the ADR-029 S3 restart guard, never a release or a
// native read. It copies the run pointers under m.mu and then locks each run
// alone, the same lock order as DashboardSnapshot.
func (m *Manager) InFlight() int {
	m.mu.Lock()
	runs := make([]*run, 0, len(m.runs))
	for _, x := range m.runs {
		runs = append(runs, x)
	}
	m.mu.Unlock()
	n := 0
	for _, x := range runs {
		x.mu.Lock()
		if !terminal(x.view.State) {
			n++
		}
		x.mu.Unlock()
	}
	return n
}

// InFlightRuns names up to MaxInFlightListed of the executions InFlight counts, with the same lock order: it copies the run pointers
// under m.mu and then locks each run alone. A run whose state is unknown after its monitor ended and whose last good look found the
// harness idle (and not alive) is no_answer; every other run counted in flight is working.
func (m *Manager) InFlightRuns() []InFlightRun {
	m.mu.Lock()
	runs := make([]*run, 0, len(m.runs))
	for _, x := range m.runs {
		runs = append(runs, x)
	}
	m.mu.Unlock()
	out := make([]InFlightRun, 0, len(runs))
	for _, x := range runs {
		x.mu.Lock()
		if !terminal(x.view.State) {
			word := InFlightWorking
			if x.view.State == "unknown" && x.monitorDone && x.lastLookOK && !x.lastAlive && x.lastIdle {
				word = InFlightNoAnswer
			}
			out = append(out, InFlightRun{SessionID: x.view.SessionID, ExecutionID: x.view.ID, Started: x.view.Started.UTC().Format(time.RFC3339), State: word})
		}
		x.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Started != out[j].Started {
			return out[i].Started < out[j].Started
		}
		return out[i].ExecutionID < out[j].ExecutionID
	})
	if len(out) > MaxInFlightListed {
		out = out[:MaxInFlightListed]
	}
	return out
}
func promptFingerprint(prompt, model, agent string) [32]byte {
	h := sha256.New()
	for _, value := range []string{prompt, model, agent} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(value)))
		_, _ = h.Write(n[:])
		_, _ = h.Write([]byte(value))
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func (m *Manager) Send(ctx context.Context, session, prompt, key string) (Execution, error) {
	return m.SendWithRunner(ctx, m.r, session, prompt, key)
}

// SendWithRunner permits a directory-scoped client while keeping one global session guard.
func (m *Manager) SendWithRunner(ctx context.Context, r Runner, session, prompt, key string) (Execution, error) {
	x, _, err := m.SendWithRunnerOutcome(ctx, r, session, prompt, key)
	return x, err
}

// SendWithRunnerOutcome is SendWithRunner plus the manager's own admission
// decision for audit; it keeps the legacy four-string Prompt body and no
// per-prompt selection.
func (m *Manager) SendWithRunnerOutcome(ctx context.Context, r Runner, session, prompt, key string) (Execution, bool, error) {
	return m.SendPrompt(ctx, r, PromptSpec{Session: session, Prompt: prompt, Key: key})
}

// SendPrompt admits one prompt with an optional model/agent pair. Validate runs after the
// replay/pending/archive/busy checks and before the key is reserved; a validation failure returns
// without reserving the key or submitting. The effective pair is fingerprinted and stored on the run.
func (m *Manager) SendPrompt(ctx context.Context, r Runner, spec PromptSpec) (Execution, bool, error) {
	session, prompt, key := spec.Session, spec.Prompt, spec.Key
	if !opencode.ValidID(session, "ses") || strings.TrimSpace(prompt) == "" || len(prompt) > 32768 || len(key) < 8 || len(key) > 128 {
		return Execution{}, false, Fail("INVALID_INPUT", "invalid session, prompt or idempotency key")
	}
	k := session + "\x00" + key
	hash := promptFingerprint(prompt, spec.Model, spec.Agent)
	validated := false
retry:
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return Execution{}, false, Fail("UNKNOWN_OUTCOME", "manager closed")
	}
	if id, ok := m.keys[k]; ok {
		if m.fingerprints[k] != hash {
			m.mu.Unlock()
			return Execution{}, false, Fail("IDEMPOTENCY_CONFLICT", "idempotency key reused with different payload")
		}
		x := m.runs[id]
		m.mu.Unlock()
		if scoped, ok := r.(directoryScoped); ok && x.directory != "" && scoped.Directory() != "" && scoped.Directory() != x.directory {
			return Execution{}, false, Fail("FORBIDDEN", "execution workspace changed")
		}
		if err := validateSession(ctx, x, opencode.Session{ID: x.native, Directory: x.directory}); err != nil {
			if errors.Is(err, errFSTimeout) {
				// V1: identity unverified, so no snapshot; nothing new is submitted.
				return Execution{}, false, fsUnavailable("workspace filesystem check did not complete; replay not verified, nothing submitted")
			}
			return Execution{}, false, err
		}
		x.mu.Lock()
		defer x.mu.Unlock()
		return snapshot(x.view), true, nil
	}
	if pending, ok := m.pending[k]; ok {
		if m.fingerprints[k] != hash {
			m.mu.Unlock()
			return Execution{}, false, Fail("IDEMPOTENCY_CONFLICT", "idempotency key reused with different payload")
		}
		m.mu.Unlock()
		select {
		case <-pending:
			goto retry
		case <-ctx.Done():
			return Execution{}, false, ctx.Err()
		}
	}
	// ADR-025 4.5: the archive check shares this critical section with the busy check and the
	// reservation, after the replay and pending-key branches above (a replay returns an earlier
	// execution and submits nothing). An archive that committed is seen here; one in flight holds
	// the lifecycle reservation and is seen as SESSION_BUSY. Memory only, no I/O.
	if m.archivedLocked(session) {
		m.mu.Unlock()
		return Execution{}, false, &Error{Code: "FORBIDDEN", Message: "session is archived", Reason: "session_archived"}
	}
	if m.busy[session] != "" || m.lifecycle[session] != "" {
		holder := m.busy[session]
		held := m.runs[holder]
		m.mu.Unlock()
		return Execution{}, false, m.busyError(holder, held)
	}
	if spec.Validate != nil && !validated {
		m.mu.Unlock()
		if err := spec.Validate(ctx); err != nil {
			return Execution{}, false, err
		}
		validated = true
		goto retry
	}
	// Reserve before any network IO, without blocking unrelated sessions.
	id := token()
	m.busy[session] = id
	m.pending[k] = make(chan struct{})
	m.fingerprints[k] = hash
	// Admission is managed work too: Close cancels and joins native preflight
	// reads before returning ownership to its caller. Add under the closed gate.
	m.wg.Add(1)
	m.mu.Unlock()
	defer m.wg.Done()
	ctx, cancel := m.readContext(ctx)
	defer cancel()
	// Wake same-key callers only after preflight has accepted or rejected.
	defer func() {
		m.mu.Lock()
		close(m.pending[k])
		delete(m.pending, k)
		if _, accepted := m.keys[k]; !accepted {
			delete(m.fingerprints, k)
		}
		m.mu.Unlock()
	}()
	release := func() {
		m.mu.Lock()
		if m.busy[session] == id {
			delete(m.busy, session)
		}
		m.mu.Unlock()
	}
	// Queueing consumes the same admission deadline; many distinct sessions must
	// not create unbounded concurrent native preflights. Reconciliation has its
	// own slots so admission cannot consume read-side recovery capacity.
	if err := take(ctx, m.admissionSlots); err != nil {
		release()
		return Execution{}, false, err
	}
	defer give(m.admissionSlots)
	directory, canonical := "", ""
	var workspace os.FileInfo
	{
		reader := r
		meta, err := reader.Get(ctx, session)
		if err != nil {
			release()
			return Execution{}, false, err
		}
		if meta.ID != session || !filepath.IsAbs(meta.Directory) {
			release()
			return Execution{}, false, Fail("FORBIDDEN", "native session identity mismatch")
		}
		directory = meta.Directory
		if scoped, ok := r.(directoryScoped); ok && scoped.Directory() != "" && scoped.Directory() != directory {
			release()
			return Execution{}, false, Fail("FORBIDDEN", "native workspace changed")
		}
		// P1/P2: bounded. A check that does not complete releases the reservation
		// through the existing path; nothing is sent and the key is not accepted.
		resolved, err := evalSymlinks(ctx, directory)
		if errors.Is(err, errFSTimeout) {
			release()
			return Execution{}, false, fsUnavailable("workspace filesystem check did not complete; nothing submitted")
		}
		if err != nil || resolved != directory || filepath.Clean(directory) != directory {
			release()
			return Execution{}, false, Fail("FORBIDDEN", "native workspace unavailable")
		}
		canonical = resolved
		workspace, err = stat(ctx, canonical)
		if errors.Is(err, errFSTimeout) {
			release()
			return Execution{}, false, fsUnavailable("workspace filesystem check did not complete; nothing submitted")
		}
		if err != nil || !workspace.IsDir() {
			release()
			return Execution{}, false, Fail("FORBIDDEN", "native workspace unavailable")
		}
	}
	statuses, err := r.Status(ctx)
	if err != nil {
		release()
		return Execution{}, false, err
	}
	if s, ok := statuses[session]; ok && s.Type != "idle" {
		release()
		return Execution{}, false, Fail("SESSION_BUSY", "native session busy")
	}
	history, err := readAdmissionHistory(ctx, r, session)
	if err != nil {
		release()
		return Execution{}, false, err
	}
	if opencode.UnfinishedAssistant(history) && !m.abandonedOnly(session, history) {
		if err := m.orphanAdmission(ctx, r, spec, history); err != nil {
			release()
			return Execution{}, false, err
		}
	}
	{
		p := r
		permissions, e := p.Permissions(ctx)
		if e != nil {
			release()
			return Execution{}, false, e
		}
		for _, v := range permissions {
			if v.SessionID == session {
				// ASK-STUCK (#3217): a question whose run is gone (a run of this session is known here, and the session's guard is held by THIS admission alone) does not hold the session: it is refused
				// (audited, as a stop does) and the list is read again. With no run known (a restart) nothing is refused here: that is OC-ORPHAN's.
				if id := m.lastRunOf(session); id != "" && m.rejectPendingOfSession(ctx, r, session, directory, id) > 0 {
					if again, e2 := p.Permissions(ctx); e2 == nil && pendingCount(again, session) == 0 {
						break
					}
				}
				release()
				return Execution{}, false, Fail("SESSION_BUSY", "native permission pending")
			}
		}
	}
	if err = ctx.Err(); err != nil {
		release()
		return Execution{}, false, err
	}
	now := time.Now().UTC()
	// The epoch armed BEFORE the prompt is submitted: if the instance is replaced before the native write
	// lands, the run carries the old epoch and stays unverifiable (A1.3(c)).
	submitEpoch := m.admissionEpoch(ctx)
	x := &run{native: session, runner: r, model: spec.Model, agent: spec.Agent, op: make(chan struct{}, 1), directory: directory, canonicalDirectory: canonical, workspace: workspace, submitEpoch: submitEpoch, mgr: m, view: Execution{ID: id, SessionID: "opencode:" + session, MessageID: messageID(), Model: spec.Model, Agent: spec.Agent, State: "submitting", Started: now, Updated: now, MonitorUntil: m.monitorUntil(now)}}
	x.view.SetOwner(ownerFrom(ctx))
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		release()
		return Execution{}, false, Fail("UNKNOWN_OUTCOME", "manager closed")
	}
	m.nextIndex++
	x.index = m.nextIndex
	m.runs[id] = x
	delete(m.settled, session)
	m.keys[k] = id
	m.fingerprints[k] = hash
	m.wg.Add(1)
	m.mu.Unlock()
	initial := snapshot(x.view)
	if k := steps.OpenCodeKey(session); k != "" {
		m.board.Begin(k, now) // a new run of the session: its counters begin again, the steps of earlier runs stay as older steps
	}
	x.mu.Lock()
	x.emitLocked() // the first state, submitting
	x.mu.Unlock()
	go m.work(x, prompt)
	return initial, false, nil
}

// finalizeUnsubmitted commits local terminal evidence and releases only this run's
// reservation. The accepted key/IDs remain immutable tombstones until restart.
func (m *Manager) finalizeUnsubmitted(x *run) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.submissionAttempted || terminal(x.view.State) {
		return
	}
	now := time.Now().UTC()
	x.setViewLocked(func(v *Execution) {
		v.State = "failed"
		v.Error = "PRE_SUBMISSION_UNAVAILABLE: native Prompt was not invoked"
		v.LocalFailure = &LocalFailure{Code: "PRE_SUBMISSION_UNAVAILABLE", RecordedAt: now}
		v.Updated = now
		v.Unresolved = nil
		v.Ended = nil
		v.ReconciledAt = nil
		v.MonitorEndedAt = &now
	})
	x.messages = nil
	x.observationValid = false
	x.monitorDone = true
	m.mu.Lock()
	if m.busy[x.native] == x.view.ID {
		delete(m.busy, x.native)
	}
	m.mu.Unlock()
}

func (m *Manager) work(x *run, prompt string) {
	defer m.wg.Done()
	// The monitor window is m.timeout; a run that is still natively busy (or waiting for a permission) then, keeps being followed up
	// to monitorMax, because a turn longer than the window is not lost (#993). The context carries the hard cap.
	limit := m.timeout
	if m.monitorMax > limit {
		limit = m.monitorMax
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(m.ctx, limit)
	defer cancel()
	defer func() {
		x.mu.Lock()
		defer x.mu.Unlock()
		now := time.Now().UTC()
		if !x.monitorDone {
			x.monitorDone = true
			x.setViewLocked(func(v *Execution) { v.MonitorEndedAt = &now })
		}
		if !terminal(x.view.State) && m.ctx.Err() != nil {
			unresolved(x, "MANAGER_CLOSED", "bridge shutdown; native work may continue", now, false)
		}
	}()
	// Recheck filesystem identity and routing immediately before submission. This
	// detects observed replacements, not an atomic lease on native path lookup.
	meta, err := x.runner.Get(ctx, x.native)
	if err == nil {
		x.mu.Lock()
		x.title = meta.Title // for the observer only (the History store cleans and bounds it)
		x.mu.Unlock()
		// V2: any failure, including a check that does not complete, finalizes the
		// run as never submitted (Prompt is not invoked before this point).
		err = validateSession(ctx, x, meta)
	}
	if err != nil || ctx.Err() != nil {
		m.finalizeUnsubmitted(x)
		return
	}
	// This is the conservative invocation boundary. Once marked, always invoke
	// Prompt exactly once, even if cancellation races with the call. No later
	// timeout, missing history or reason string may clear this marker.
	x.mu.Lock()
	if terminal(x.view.State) || x.submissionAttempted {
		x.mu.Unlock()
		return
	}
	if ctx.Err() != nil {
		x.mu.Unlock()
		m.finalizeUnsubmitted(x)
		return
	}
	x.submissionAttempted = true
	x.mu.Unlock()
	// Accepted work is detached from the caller. No retry of Prompt, even on timeout.
	var promptErr error
	if x.model != "" || x.agent != "" {
		rr, ok := x.runner.(RequestRunner)
		if !ok {
			x.mu.Lock()
			unresolved(x, "SUBMISSION_UNCONFIRMED", "runner does not support per-prompt selection", time.Now().UTC(), false)
			x.mu.Unlock()
			return
		}
		promptErr = rr.PromptRequest(ctx, opencode.PromptRequest{Session: x.native, Prompt: prompt, MessageID: x.view.MessageID, Model: x.model, Agent: x.agent})
	} else {
		promptErr = x.runner.Prompt(ctx, x.native, prompt, x.view.MessageID)
	}
	if promptErr != nil {
		x.mu.Lock()
		unresolved(x, "SUBMISSION_UNCONFIRMED", "submission not confirmed; never replay blindly", time.Now().UTC(), false)
		x.mu.Unlock()
		return
	}
	x.mu.Lock()
	if terminal(x.view.State) {
		x.mu.Unlock()
		return
	}
	x.setViewLocked(func(v *Execution) {
		v.State = "running"
		v.Updated = time.Now().UTC()
	})
	x.mu.Unlock()
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	extended := false
	for {
		if m.observe(ctx, x) {
			return
		}
		if time.Since(started) >= m.timeout {
			if m.monitorShouldEnd(x) {
				x.mu.Lock()
				if !terminal(x.view.State) {
					unresolved(x, "MONITOR_EXPIRED", "background monitor expired; native work may continue", time.Now().UTC(), false)
				}
				x.mu.Unlock()
				return
			}
			if !extended { // a longer poll in the extended phase: hours of 500 ms probes would hammer the native server
				extended = true
				ticker.Reset(max(10*m.interval, 5*time.Second))
			}
		}
		select {
		case <-ctx.Done():
			x.mu.Lock()
			if !terminal(x.view.State) {
				unresolved(x, "MONITOR_EXPIRED", "background monitor expired; native work may continue", time.Now().UTC(), false)
			}
			x.mu.Unlock()
			return
		case <-ticker.C:
		}
	}
}

// minQuietLooks is how many looks in a row must have found nothing alive before the monitor may end past the window: one bad look (a read that failed once, a busy native server, a status
// list that leaves the session out for a moment) never ends it (OC-RUN, #3177).
const minQuietLooks = 3

// monitorShouldEnd says whether the monitor ends now that the window is over. Without a monitorMax (New, the tests) it ends at the window, as before. With one it goes on until monitorMax
// (the context's cap) unless the last looks, several in a row and over the no-progress bound, found the run not alive: native neither busy nor retrying, no permission waiting, nothing
// written to its messages, or the reads failing. What the person sees of a run that is not finished stays the same: unknown, MONITOR_EXPIRED, with the guard kept.
func (m *Manager) monitorShouldEnd(x *run) bool {
	if m.monitorMax <= m.timeout {
		return true
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.quietLooks >= minQuietLooks && !x.quietSince.IsZero() && m.clock().Sub(x.quietSince) >= m.stallThreshold
}

// noteLookLocked records one look: alive (native busy or retrying, or a permission pending), the newest progress time the look read (nil when none), or a failed read (ok false). It runs
// under x.mu. A look that is alive, or in which the newest message moved on, clears the quiet streak; any other look extends it.
func (x *run) noteLookLocked(now time.Time, ok, alive, idle bool, progress *time.Time) {
	x.lastLookOK, x.lastAlive, x.lastIdle = ok, alive, idle
	moved := false
	if progress != nil && progress.After(x.progressAt) {
		x.progressAt = *progress
		moved = true
	}
	if alive || moved {
		x.quietSince, x.quietLooks = time.Time{}, 0
		return
	}
	if x.quietSince.IsZero() {
		x.quietSince = now
	}
	x.quietLooks++
}

func (m *Manager) observe(ctx context.Context, x *run) bool {
	if err := take(ctx, x.op); err != nil {
		return false
	}
	defer give(x.op)
	_ = m.probe(ctx, x, false)
	x.mu.Lock()
	defer x.mu.Unlock()
	return terminal(x.view.State)
}
func (m *Manager) find(id string) (*run, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	x := m.runs[id]
	if x == nil {
		return nil, Fail("NOT_FOUND", "execution not found")
	}
	return x, nil
}

// busyError is the SESSION_BUSY of a session whose guard is held. When the holder is a run whose monitor is over and whose outcome is unknown, it says what to do next (interrupt_execution
// with that execution settles it when OpenCode says the session is idle or absent and nothing is written any more) and is retryable: that way exists (OC-RUN, #3177). Otherwise it is as
// before. It takes no lock but the holder's own.
func (m *Manager) busyError(id string, x *run) error {
	if x == nil {
		return Fail("SESSION_BUSY", "session has an active or uncertain execution")
	}
	x.mu.Lock()
	state, over := x.view.State, x.monitorDone
	x.mu.Unlock()
	if state == "unknown" && over {
		return &Error{Code: "SESSION_BUSY", Retryable: true, ExecutionID: id, Message: "session has an uncertain execution (" + id + ", unknown: its monitor ended): call interrupt_execution with that execution_id; it settles the run when OpenCode says the session is idle or absent and nothing is being written any more, then send the prompt again"}
	}
	return &Error{Code: "SESSION_BUSY", ExecutionID: id, Message: "session has an active or uncertain execution (" + id + "): wait_execution for it, or interrupt_execution to stop it"}
}

// monitorUntil is when the background monitor stops following a run that started at t: the window, or monitorMax when that is longer.
func (m *Manager) monitorUntil(t time.Time) *time.Time {
	d := m.timeout
	if m.monitorMax > d {
		d = m.monitorMax
	}
	u := t.Add(d)
	return &u
}

// settleable says (under x.mu) that the run may be settled by interrupt_execution: its monitor is over, the look just made read the native side as idle or absent (and not alive), and
// the newest message of the run has not been written to for the no-progress bound.
func (m *Manager) settleable(x *run) bool {
	if !x.monitorDone || !x.lastLookOK || x.lastAlive || !x.lastIdle || x.abortRequested {
		return false
	}
	ref := x.view.Started
	if x.progressAt.After(ref) {
		ref = x.progressAt
	}
	return m.clock().Sub(ref) >= m.stallThreshold
}

// abandonedOnly says that every unfinished assistant message of the session was created at or before the end of a run that interrupt_execution settled (the native side was idle or
// absent and the message quiet): such a message is not a reason to refuse the next prompt. Any newer unfinished message still is. The record is dropped when the prompt is admitted.
func (m *Manager) abandonedOnly(session string, history []opencode.Message) bool {
	m.mu.Lock()
	cutoff, ok := m.settled[session]
	if o, oo := m.orphaned[session]; oo && (!ok || o.After(cutoff)) { // OC-ORPHAN: an orphan given up stays given up (until the Bridge restarts; then the evidence is read again)
		cutoff, ok = o, true
	}
	m.mu.Unlock()
	if !ok {
		return false
	}
	for _, msg := range history {
		if msg.Info.Role == "assistant" && msg.Info.Time.Completed <= 0 && msg.Info.Time.Created > cutoff.UnixMilli() {
			return false
		}
	}
	return true
}

// settleInterrupted ends the run as interrupted and frees the guard. The caller holds x.mu and has checked settleable.
func (m *Manager) settleInterrupted(x *run) Execution {
	now := time.Now().UTC()
	ended, cutoff := now, now
	if !x.progressAt.IsZero() {
		ended, cutoff = x.progressAt.UTC(), x.progressAt.UTC()
	}
	m.mu.Lock()
	if m.settled == nil {
		m.settled = map[string]time.Time{}
	}
	m.settled[x.native] = cutoff // the assistant messages written up to here belong to a turn that was given up: they no longer refuse the next prompt
	m.mu.Unlock()
	x.setViewLocked(func(v *Execution) {
		v.State = "interrupted"
		v.Updated = now
		v.Ended = &ended
		v.Unresolved = nil
		v.Error = ""
		v.PermissionRejection = nil
		v.PendingPermission, v.PendingPermissionCount, v.PendingPermissionNote = nil, nil, ""
	})
	m.setLiveness(x, nil)
	m.mu.Lock()
	if m.busy[x.native] == x.view.ID {
		delete(m.busy, x.native)
	}
	m.mu.Unlock()
	return snapshot(x.view)
}

// Snapshot never calls the native API. MCP uses it to authorize BEFORE reconciliation.
func (m *Manager) Snapshot(ctx context.Context, id string) (Execution, error) {
	if err := ctx.Err(); err != nil {
		return Execution{}, err
	}
	x, err := m.find(id)
	if err != nil {
		return Execution{}, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return snapshot(x.view), nil
}

// SessionGuard reports whether this Manager holds the busy guard for a native
// session and, if so, the held execution's state. It performs no native I/O and
// never holds m.mu and run.mu together. A reservation whose run is not published
// yet reports "submitting". A terminal run is released in the same run.mu
// critical section that made it terminal, so observing one means the guard moved;
// re-read, and stay conservative if the race persists.
func (m *Manager) SessionGuard(session string) (held bool, state string) {
	for attempt := 0; attempt < 3; attempt++ {
		m.mu.Lock()
		id := m.busy[session]
		x := m.runs[id]
		lifecycle := m.lifecycle[session] != ""
		m.mu.Unlock()
		if id == "" {
			if lifecycle {
				// ADR-022 5.1: a lifecycle reservation has no run; the conservative value.
				return true, "submitting"
			}
			return false, ""
		}
		if x == nil {
			return true, "submitting"
		}
		x.mu.Lock()
		state = x.view.State
		x.mu.Unlock()
		if !terminal(state) {
			return true, state
		}
	}
	return true, "unknown"
}

// ActiveExecution is the id of the execution that holds the session's guard now, or "" (MSG-1, ADR-043: the execution a waiting message waits behind). A lifecycle reservation has no
// execution and is not reported here.
func (m *Manager) ActiveExecution(session string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.busy[session]
}

func (m *Manager) Get(ctx context.Context, id string) (Execution, error) {
	if err := ctx.Err(); err != nil {
		return Execution{}, err
	}
	x, err := m.find(id)
	if err != nil {
		return Execution{}, err
	}
	if err = m.refresh(ctx, x); err != nil {
		return Execution{}, err
	}
	return m.Snapshot(ctx, id)
}
func (m *Manager) Result(ctx context.Context, id string) (Execution, []opencode.Message, error) {
	if err := ctx.Err(); err != nil {
		return Execution{}, nil, err
	}
	x, err := m.find(id)
	if err != nil {
		return Execution{}, nil, err
	}
	if err = m.refresh(ctx, x); err != nil {
		return Execution{}, nil, err
	}
	if err = ctx.Err(); err != nil {
		return Execution{}, nil, err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	return snapshot(x.view), copyMessages(x.messages), nil
}
func (m *Manager) Interrupt(ctx context.Context, id string) (Execution, error) {
	x, err := m.find(id)
	if err != nil {
		return Execution{}, err
	}
	if !m.beginRead() {
		return Execution{}, Fail("UNKNOWN_OUTCOME", "manager closed")
	}
	defer m.wg.Done()
	bounded, cancel := m.readContext(ctx)
	defer cancel()
	if err = take(bounded, m.reconcileSlots); err != nil {
		return Execution{}, err
	}
	defer give(m.reconcileSlots)
	if err = take(bounded, x.op); err != nil {
		return Execution{}, err
	}
	defer give(x.op)
	x.mu.Lock()
	v := snapshot(x.view)
	attempted := x.submissionAttempted
	x.mu.Unlock()
	if terminal(v.State) {
		return v, Fail("INVALID_INPUT", "execution already terminal")
	}
	if !attempted || v.State == "submitting" {
		return v, Fail("SESSION_BUSY", "submission in progress; wait for acknowledgement")
	}
	// Serialize fresh evidence and explicit Abort with the monitor/reconciler.
	// A newly proven terminal result must never be aborted by this request.
	if err = m.probe(bounded, x, true); err != nil {
		return Execution{}, err
	}
	x.mu.Lock()
	if terminal(x.view.State) {
		v := snapshot(x.view)
		x.mu.Unlock()
		return v, Fail("INVALID_INPUT", "execution already terminal")
	}
	if !x.observationValid {
		v := snapshot(x.view)
		x.mu.Unlock()
		return v, Fail("UNKNOWN_OUTCOME", "native identity/state unavailable; interruption not submitted")
	}
	// OC-RUN (#3177, ADR-020): a run whose monitor is over, whose native side says idle or absent (read just now) and whose newest message is not written to any more is settled here as
	// interrupted, with the end the messages show, and the guard is freed: nothing is left to abort. Never by time alone (the look must say idle or absent), never while native is busy,
	// retrying or has a permission waiting.
	if m.settleable(x) {
		v := m.settleInterrupted(x)
		x.mu.Unlock()
		return v, nil
	}
	requested := x.abortRequested
	session, directory, execID := x.native, x.directory, x.view.ID
	x.mu.Unlock()
	// ASK-STUCK (#3217): the questions the session has pending are refused BEFORE the abort (also on a second stop, when the first one has ended the run and left its question behind).
	m.rejectPendingOfSession(bounded, x.runner, session, directory, execID)
	if err = bounded.Err(); err != nil {
		return Execution{}, err
	}
	if !requested {
		if err = validateSession(bounded, x, opencode.Session{ID: x.native, Directory: x.directory}); err != nil {
			if errors.Is(err, errFSTimeout) {
				// V3: no Abort without a completed identity check; state and guard unchanged.
				return Execution{}, fsUnavailable("workspace filesystem check did not complete; interruption not submitted")
			}
			return Execution{}, err
		}
		if err = x.runner.Abort(bounded, x.native); err != nil {
			x.mu.Lock()
			unresolved(x, "ABORT_UNCONFIRMED", "abort not confirmed", time.Now().UTC(), false)
			v := snapshot(x.view)
			x.mu.Unlock()
			return v, err
		}
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	x.abortRequested = true
	x.setViewLocked(func(v *Execution) { v.Updated = time.Now().UTC() })
	return snapshot(x.view), nil
}
