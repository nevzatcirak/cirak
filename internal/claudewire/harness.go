// Package claudewire wires the ADR-021 Claude Code adapter into the Bridge, default off. Open
// builds the whole adapter (allowlist, version list, history store, writer locks, Executor)
// from one explicit Config or fails with a clear error and holds nothing: there is no partial
// enablement. A Bridge without a Config has no Harness, so a claudecode: session ID keeps its
// "not enabled" refusal and every OpenCode response is untouched.
package claudewire

import (
	"context"
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/owner"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// Config is everything Open needs. Nothing is read from the environment or from a Claude
// user's files except the allowlist file named by SessionsFile.
type Config struct {
	Command      string // CIRAK_CLAUDE_COMMAND: the root-owned wrapper (absolute path)
	SessionsFile string // CIRAK_CLAUDE_SESSIONS
	Versions     string // CIRAK_CLAUDE_VERSIONS (raw value, exact versions only)
	HistoryDir   string // CIRAK_CLAUDE_HISTORY_DIR
	LockDir      string // CIRAK_WRITER_LOCK_DIR (shared with the OpenCode writer)
	Home         string // child HOME (the Claude service user's)
	Lang         string // child LANG; default C.UTF-8
	Model        string
	// AllowedModels is harness.claude.models (exact aliases/full names). Empty keeps the
	// existing single Model; the runner enforces the list at spawn (ADR-030 S3).
	AllowedModels []string
	MaxTurns      int
	MaxBudgetUSD  string

	AllowedRoots    []string // CIRAK_ALLOWED_ROOTS
	AllowedSessions []string // CIRAK_ALLOWED_SESSIONS (every entry; claudecode: ones are used)
	ServiceUID      uint32

	// Test seams and optional limits; zero values take the production defaults.
	FS      claudecode.FS
	Spawner runner.Spawner
	Runner  runner.Config // limits only (RunMax, Grace, IntWait, ...); the rest is overwritten
}

// Harness is the running adapter.
type Harness struct {
	ex    *runner.Executor
	store *claudecode.Store
	locks *runner.Locks
	disc  *claudecode.Discovery // single-user root admission (slice S3); nil in the two-user mode
	// workers are the ADR-035 per-worker discoveries (one per worker root, over its CLAUDE_CONFIG_DIR), record the Q9 creation
	// record; both are empty without worker_roots.
	workers map[string]*claudecode.Discovery
	record  claudecode.WorkerRecord

	rootCheck atomic.Value // RootCheckFunc, installed by main once the Policy exists
	// wsRootCheck is the Policy's check of a workspace directory (WorkspaceRootCheckFunc, D101 item 1); not installed: every workspace directory is refused
	wsRootCheck atomic.Value
	// wsState holds the spellings of the workspaces' state directory ([]string, SetWorkspaceStateDirs; task #1657)
	wsState atomic.Value
	// WIRE-1d (D97 item 1): the registered workspaces' sessions (workspacesessions.go); nothing set means the host discovery alone, as before. home is the caller's real HOME.
	wsrc atomic.Value // WorkspaceSource
	// wsRights says the rights word of a session directory (WS-WRITE, SetWorkspaceRights); not installed: no workspace has any
	wsRights atomic.Value
	// WIRE-1g (D101 item 4): the closed reason each workspace was last left out of an answer (WorkspaceProblems), and the seams of its one rate-limited log line (nil: log.Printf, time.Now).
	wsmu     sync.Mutex
	wsProb   map[string]string
	wsLogged map[string]time.Time
	wsLogf   func(format string, args ...any)
	wsNow    func() time.Time
	home     string
	su       *claudecode.SingleUserRuntime // the runner's own runtime, kept so a test can ask its resolver (the wiring of OpenSingleUser)

	// D70: the native transcript tail (nativetail.go). uid is the service user's; tail and tree are test seams (nil: the production OSTail and OSTree).
	uid  uint32
	tail claudecode.TailFS
	tree claudecode.TreeFS
}

// ClaudeSessionIDs filters the claudecode: entries out of an ACL list. The OpenCode writer
// lock must not take them: the Claude locks (runner.AcquireLocks) own the same hashed lock
// names, and a second flock of one name in one process is refused (#236 P3-4).
func ClaudeSessionIDs(all []string) (claude, other []string) {
	for _, id := range all {
		if strings.HasPrefix(id, claudecode.SessionPrefix) {
			claude = append(claude, id)
		} else {
			other = append(other, id)
		}
	}
	return claude, other
}

// Open validates cfg and builds the adapter. On any error nothing stays open.
func Open(cfg Config) (*Harness, error) {
	versions, err := claudecode.ParseVersions(cfg.Versions)
	if err != nil {
		return nil, fmt.Errorf("claude: %w", err)
	}
	// The per-run values are checked once here, so a bad model, turn limit, budget or child
	// HOME stops the start instead of failing every run at spawn time.
	tools := []string{"Read", "Glob", "Grep"}
	if _, err := claudecode.ScrubEnv(nil, claudecode.EnvConfig{Home: cfg.Home, Lang: orDefault(cfg.Lang, "C.UTF-8")}); err != nil {
		return nil, fmt.Errorf("claude: %w", err)
	}
	if len(cfg.AllowedModels) > 0 {
		seen := map[string]bool{}
		for _, m := range cfg.AllowedModels {
			if !claudecode.ValidModelName(m) {
				return nil, errors.New("claude: harness.claude.models contains an invalid model name")
			}
			if seen[m] {
				return nil, errors.New("claude: harness.claude.models contains a duplicate")
			}
			seen[m] = true
		}
		if cfg.Model == "" {
			cfg.Model = cfg.AllowedModels[0]
		}
	} else if cfg.Model == "" {
		// Two-user mode requires a model. The A1 single-user wiring (a later slice) may pass
		// neither a model nor a list; D44 Q3 says it must then render no --model. Do not relax
		// this branch until that mode is wired and tested; two_user behaviour is unchanged.
		return nil, errors.New("claude: harness.claude.model is required when harness.claude.models is empty")
	}
	if _, err := claudecode.BuildArgv(claudecode.ArgvConfig{UUID: "00000000-0000-4000-8000-000000000000", Model: cfg.Model, MaxTurns: cfg.MaxTurns,
		MaxBudgetUSD: cfg.MaxBudgetUSD, Root: "/srv/claude-root", Tools: tools}); err != nil {
		return nil, fmt.Errorf("claude: %w", err)
	}
	fsys := cfg.FS
	if fsys == nil {
		fsys = claudecode.OSFS{}
	}
	sessions, err := claudecode.LoadSessions(fsys, cfg.SessionsFile, cfg.ServiceUID, cfg.AllowedRoots)
	if err != nil {
		return nil, fmt.Errorf("claude: allowlist: %w", err)
	}
	if len(sessions) == 0 {
		return nil, errors.New("claude: the session allowlist is empty")
	}
	acl, _ := ClaudeSessionIDs(cfg.AllowedSessions)
	if cfg.LockDir == "" {
		return nil, errors.New("claude: the writer lock directory is required")
	}
	store, err := claudecode.OpenStore(cfg.HistoryDir, claudecode.DefaultStoreConfig())
	if err != nil {
		return nil, fmt.Errorf("claude: history store: %w", err)
	}
	locks, err := runner.AcquireLocks(cfg.LockDir, sessions)
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("claude: writer locks: %w", err)
	}
	rc := cfg.Runner
	if rc.OnCreateRelease == nil {
		rc.OnCreateRelease = logCreateRelease
	}
	if rc.OnConcurrentWriter == nil {
		rc.OnConcurrentWriter = logConcurrentWriter
	}
	rc.Wrapper, rc.FS = cfg.Command, fsys
	rc.Env = claudecode.EnvConfig{Home: cfg.Home, Lang: orDefault(cfg.Lang, "C.UTF-8")}
	rc.Model, rc.AllowedModels, rc.MaxTurns, rc.MaxBudgetUSD = cfg.Model, cfg.AllowedModels, cfg.MaxTurns, cfg.MaxBudgetUSD
	rc.AllowedVersions, rc.Tools = versions, tools
	rc.Sessions, rc.AllowedSessions = sessions, acl
	rc.Locks, rc.History = locks, store
	if rc.Steps != nil { // LIVE-1 (#3001): the Board reads the end of the Bridge's own record for an agent it has not seen work (after a restart, or one that finished)
		rc.Steps.SetTailer(func(uuid string, n int64) (steps.Tail, error) { return runner.TailSteps(store, uuid, n) })
	}
	if cfg.Spawner != nil {
		rc.Spawner = cfg.Spawner
	} else {
		rc.Spawner = runner.ExecSpawner{}
	}
	ex, err := runner.New(rc)
	if err != nil {
		locks.Close()
		_ = store.Close()
		return nil, fmt.Errorf("claude: %w", err)
	}
	return &Harness{ex: ex, store: store, locks: locks, uid: cfg.ServiceUID}, nil
}

func orDefault(s, d string) string {
	if s != "" {
		return s
	}
	return d
}

// Close interrupts every live child (never kills one), then releases the history store and
// the writer locks. A child that ignored the interrupt keeps its lock until the process ends.
func (h *Harness) Close() []string {
	if h == nil {
		return nil
	}
	abandoned := h.ex.Close()
	if len(abandoned) == 0 {
		h.locks.Close()
		_ = h.store.Close()
	}
	return abandoned
}

// Executor returns the process side (admin release, tests).
func (h *Harness) Executor() *runner.Executor { return h.ex }

// ---- the surface the MCP layer routes to ----

// Sessions are the allowlisted sessions, in allowlist order.
func (h *Harness) Sessions() []claudecode.Session { return h.ex.Sessions() }

// Session looks up one allowlisted session by its canonical claudecode:<uuid> ID.
func (h *Harness) Session(id string) (claudecode.Session, bool) {
	for _, s := range h.ex.Sessions() {
		if s.ID == id {
			return s, true
		}
	}
	return claudecode.Session{}, false
}

// State is the Claude session state of ADR-021 §6: there is no native evidence, so it is
// "running" while the Bridge runs a child, "unknown" while an unknown or unreaped execution
// holds the guard, otherwise "idle" (only "the Bridge holds no guard and runs no child").
func (h *Harness) State(id string) string {
	held, state := h.ex.SessionGuard(id)
	switch {
	case !held:
		return "idle"
	case state == "running" || state == "submitting":
		return "running"
	default:
		return "unknown"
	}
}

// Version is the version last seen in an init ("" before any run).
func (h *Harness) Version() string { return h.ex.Version() }

// Send admits one execution (ADR-010 semantics over the Executor).
func (h *Harness) Send(ctx context.Context, session, prompt, key, principal, model string) (execution.Execution, bool, error) {
	jl := claudecode.JobLimitsFrom(ctx)
	return h.ex.Send(ctx, runner.Request{Session: session, Prompt: prompt, Key: key, Principal: principal, Owner: owner.Stored(owner.OwnerOf(principal)), Model: model, ModelFrom: claudecode.ModelFromOf(ctx), MaxTurns: jl.MaxTurns, MaxMinutes: jl.MaxMinutes})
}

// RunLimits is mcp.ClaudeLimitsSource: the limits of a session with these rights ("work": a run that works in a workspace; anything else: a read-only question).
func (h *Harness) RunLimits(rights string) (turns, minutes int) {
	return h.ex.RunLimits(rights == "work")
}

// SetModelRan gives the harness the function that is told, once for each change, of the model a run in a directory really uses (MODEL-PER-AGENT-2); nil takes it away.
func (h *Harness) SetModelRan(f func(dir, model string)) {
	if h == nil || h.ex == nil {
		return
	}
	h.ex.SetModelRan(f)
}

// SetWorkLimits gives the harness the console's value of how long agents work in a project (LIMITS-IN-CONSOLE, D228): of is asked at the start of each run that works, with the project of the
// run's workspace (a run in no project's workspace takes the configured limits). A zero field is "not set". nil takes it away.
func (h *Harness) SetWorkLimits(of func(project string) (turns int, runMax time.Duration)) {
	if h == nil || h.ex == nil {
		return
	}
	if of == nil {
		h.ex.SetWorkLimitsOf(nil)
		return
	}
	h.ex.SetWorkLimitsOf(func(dir string) (int, time.Duration) {
		project, _, _, _, ok := h.ClientPlace(context.Background(), dir)
		if !ok {
			return 0, 0
		}
		return of(project)
	})
}

// RunLimitsOf is mcp.ClaudeDirLimitsSource (LIMITS-IN-CONSOLE, D228): the limits of the session of one directory, and whether the console's value of its project is what they are.
func (h *Harness) RunLimitsOf(dir, rights string) (turns, minutes int, console bool) {
	return h.ex.RunLimitsFrom(dir, rights == "work")
}

// Model is the configured single model; the MCP layer uses it as the effective value when no
// allowlist is configured.
func (h *Harness) Model() string { return h.ex.Model() }

// Owns reports whether the execution belongs to this adapter.
func (h *Harness) Owns(id string) bool { return h.ex.Owns(id) }

// HolderState is the single-writer answer for one session (ADR-037 S2; ADR-035 section 4 S3; D74): "none", "found" with the holders' pids, or "unknown".
// The console reads it, read-only, before it lets a human open a writer terminal. The single_user mode scans by session id (D74) and, with the worker
// profile, also by directory; the two-user mode has no scan and answers "unknown", never "none".
func (h *Harness) HolderState(ctx context.Context, uuid, dir string) (string, []int) {
	return h.ex.HolderState(ctx, uuid, dir)
}

// ReserveLifecycle is the Claude session's lifecycle reservation (ADR-025 A1): archive_session and unarchive_session hold it, so no run starts
// during the change, and it is refused while a run holds the session.
func (h *Harness) ReserveLifecycle(session string) (func(), error) {
	return h.ex.ReserveLifecycle(session)
}

// SetArchiveCheck installs the overlay lookup (keyed by the canonical claudecode:<uuid> ID) that refuses a new run on an archived session.
func (h *Harness) SetArchiveCheck(f func(session string) bool) { h.ex.SetArchiveCheck(f) }

// CheckRemoval is the read-only half of a session's removal (ADR-036 S2): the refusal RemoveSession would return before its first unlink.
func (h *Harness) CheckRemoval(a claudecode.Admitted) error { return CheckRemoval(a) }

// RemoveSession removes one admitted session's data (ADR-036 S2, remove_unix.go): delete_session calls it once, after every guard and the
// intent line.
func (h *Harness) RemoveSession(a claudecode.Admitted, onUnlink func(string)) (claudecode.Removal, error) {
	return RemoveSession(a, onUnlink)
}

// Get is get_execution_status.
func (h *Harness) Get(id string) (execution.Execution, error) { return h.ex.Get(id) }

// Wait blocks until the run of an execution has ended (its child was reaped) or ctx is done, and returns the snapshot (CHAT-TRUTH #2750: the end of a Claude Code run wakes wait_execution, no polling).
func (h *Harness) Wait(ctx context.Context, id string) (execution.Execution, error) {
	return h.ex.Wait(ctx, id)
}

// Interrupt is interrupt_execution (reason user).
func (h *Harness) Interrupt(id string) (execution.Execution, error) { return h.ex.Interrupt(id) }

// History reads the Bridge's own record of a session's turns.
func (h *Harness) History(session string) (claudecode.ReadResult, error) {
	uuid, err := claudecode.ParseSessionID(session)
	if err != nil {
		return claudecode.ReadResult{}, err
	}
	return h.store.Read(uuid)
}

// FindExecution says which of the sessions an execution id belongs to, from the store's index (FIX-2841): a session is read once, not for every question. Session of the answer is the
// canonical claudecode:<uuid> id.
func (h *Harness) FindExecution(exec string, sessions []string) claudecode.FoundExecution {
	byUUID := make(map[string]string, len(sessions))
	uuids := make([]string, 0, len(sessions))
	for _, id := range sessions {
		if u, err := claudecode.ParseSessionID(id); err == nil {
			byUUID[u] = id
			uuids = append(uuids, u)
		}
	}
	f := h.store.FindExecution(exec, uuids)
	if f.Found {
		f.Session = byUUID[f.Session]
		if f.Session == "" {
			f.Found = false
		}
	}
	return f
}

// InFlight is the read-only count of Claude Code executions that are not terminal (the admin status adds it to the OpenCode count).
func (h *Harness) InFlight() int { return h.ex.InFlight() }

// InFlightRuns names the bounded in-flight runs of the executor (admin.Status's list, #3211).
func (h *Harness) InFlightRuns() []execution.InFlightRun { return h.ex.InFlightRuns() }

// UnresolvedExited lists, bounded, the executions that still count in flight although their child is gone (R4-INFLIGHT): the admin
// status carries it so `cirak status` and the restart refusal can name them.
func (h *Harness) UnresolvedExited() []execution.UnresolvedRun { return h.ex.UnresolvedExited() }

// ReleaseGuard is the admin release (ADR-020 extension, slice 4).
func (h *Harness) ReleaseGuard(ctx context.Context, session, executionID string, opt claudecode.ReleaseOptions) (claudecode.ReleaseEvidence, error) {
	return h.ex.ReleaseGuard(ctx, session, executionID, opt)
}
