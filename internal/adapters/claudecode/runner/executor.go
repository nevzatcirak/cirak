package runner

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/reasontext"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// Config is everything an Executor needs. Nothing here is read from the
// environment or from a Claude user's files.
type Config struct {
	Wrapper string // absolute path (CIRAK_CLAUDE_COMMAND), validated by ValidateWrapper
	FS      claudecode.FS
	Env     claudecode.EnvConfig

	Model string
	// AllowedModels is harness.claude.models: the exact allowlist for a per-run --model.
	// Empty keeps the existing single Model. New refuses an invalid entry, and Send
	// enforces the list at the lowest choke point (ADR-030 section 2.2/3.1).
	AllowedModels []string
	MaxTurns      int
	MaxBudgetUSD  string
	// ConfigDir is the test-only CLAUDE_CONFIG_DIR deny rule (§8.3 item 6); production
	// leaves it empty.
	ConfigDir string

	// AllowedVersions (CIRAK_CLAUDE_VERSIONS, parsed by claudecode.ParseVersions) must be a
	// non-empty list of exact versions and Tools a valid profile: New refuses anything else,
	// so no wiring can skip the §8.5 check.
	AllowedVersions []string
	Tools           []string

	Sessions []claudecode.Session
	// AllowedSessions is CIRAK_ALLOWED_SESSIONS: every allowlisted session must also
	// be listed here (§6). New enforces it, so no wiring can skip the check.
	AllowedSessions []string
	Locks           *Locks
	History         *claudecode.Store
	// Steps (LIVE-1, #3001) is where the steps of the runs that work in a workspace are noted for the console's live view: a kind, a time and at most a file's base name, never a command, an
	// address, a prompt or an output. nil notes nothing.
	Steps *steps.Board
	// LoginEnds (LOGIN-ENDED, #2951) remembers the logins that ended, for each login and not for each agent; nil remembers nothing.
	LoginEnds *claudecode.LoginEnds
	Spawner   Spawner

	// RootCheck re-validates a session root at admission (default: absolute,
	// a directory, no symlink in the path).
	RootCheck func(root string) error

	// SingleUser selects the ADR-021 A1 single-user mode (slice S2): Wrapper is then the claude binary itself, executed
	// directly with the caller's real HOME (no wrapper, no second user), and the argv, the inline settings and the
	// environment are the single-user shapes. Nil is the two-user mode, unchanged.
	SingleUser *claudecode.SingleUserRuntime

	RunMax time.Duration // wall-clock cap per child (default 15 min)
	// WorkMaxTurns, WorkRunMax and WorkMaxBudgetUSD are the limits of a run with rights "work" in a workspace's container (RUN-LIMITS, #2773, D224 (1)): the worker's, not the read-only
	// question's MaxTurns and RunMax. Zero takes the worker's defaults (300 turns, 3 h); an empty budget keeps MaxBudgetUSD.
	WorkMaxTurns int
	WorkRunMax   time.Duration
	// WorkLimitsOf (LIMITS-IN-CONSOLE, D228) is the console's value of how long an agent works in the project of the run's directory: the most steps and the longest time; a zero field is "not
	// set", the configured value above stays. It is asked at the start of each run that works (never for a read-only run), so a change counts from the next run, without a restart; the run keeps
	// the answer it started with. nil: no console value.
	WorkLimitsOf     func(dir string) (turns int, runMax time.Duration)
	WorkMaxBudgetUSD string
	// CreateRunMax is the wall-clock cap of a create bootstrap (ADR-035 2.2 item 5: create_run_max, 120 s); settable only so
	// a test can shorten it.
	CreateRunMax time.Duration
	// CreateReleaseSettle is the settle window of the automatic guard release of a create refused at init verification (task #1284); zero is DefaultReleaseSettle.
	// Settable so a test can shorten it.
	CreateReleaseSettle time.Duration
	// OnCreateRelease receives the outcome of that automatic release (the runner has no logger of its own): the session, the execution, the release evidence and the error
	// (nil: released). Nil: nothing is reported.
	OnCreateRelease func(session, execution string, ev ReleaseEvidence, err error)
	// OnConcurrentWriter receives every concurrent_writer decision of a worker run (D93 item 1; the runner has no logger of its own): the session,
	// the execution and the processes that tripped it (pid, comm, reason; never a path, a command line or environ). nil logs nothing.
	OnConcurrentWriter func(session, execution string, hits []claudecode.HolderHit)
	// NewUUID draws the uuid of a new session (default NewSessionUUID); a test seam only.
	NewUUID func() (string, error)
	// NoProgressS and ToolLongS are the ADR-017 A2 S4 liveness thresholds
	// (seconds). ToolLongS is capped at RunMax when the adapter is on (D32 Q12).
	NoProgressS int
	ToolLongS   int
	Grace       time.Duration // exit grace after a result (default 10 s)
	GroupWait   time.Duration // after a known exit, how long the child's process group may stay populated before the exit is treated as unconfirmed (default 1 s)
	IntWait     time.Duration // §4: wait after SIGINT before SIGTERM (default 10 s)
	TermWait    time.Duration // §4: wait after SIGTERM before the escalation is exhausted (default 5 s)
	DrainMax    int64         // bytes read and discarded after a broken stream (default 64 MiB)
	CloseWait   time.Duration // how long Close waits for interrupted children before it abandons them (default 15 s); nothing is ever killed
	MaxChildren int           // concurrent children (default 4)
	Now         func() time.Time
}

// Request is one send_prompt.
type Request struct {
	Session   string // claudecode:<uuid>
	Prompt    string
	Key       string // idempotency key, 8..128 bytes
	Principal string
	// Owner is the owner the run is recorded with, as a record stores it ("" is the fixed owner); the caller decides it (ADR-044 P1).
	Owner string
	// Model is the optional per-run Claude model/alias. Empty selects the first
	// harness.claude.models entry, or the existing single Model.
	Model string
	// ModelFrom says where Model came from (claudecode.ModelFromPrompt or ModelFromAgent; "" the configured default): it is told in the run's view, nothing more.
	ModelFrom string
	// MaxTurns and MaxMinutes lower the limits of this one run (RUN-LIMITS, #2773): never above the session's own. Zero: the session's.
	MaxTurns, MaxMinutes int
}

// Executor admits executions and runs one child per execution, at most one per
// session (ADR-010 semantics, ADR-021 §2). Its state is memory only.
type Executor struct {
	cfg      Config
	sessions map[string]claudecode.Session

	mu     sync.Mutex
	closed bool
	runs   map[string]*run
	busy   map[string]string
	// lifecycle holds the ADR-025 A1 lifecycle reservations (lifecycle.go): a token per session, never an execution ID.
	lifecycle    map[string]string
	archiveCheck atomic.Pointer[func(string) bool]
	// workLimits is the console's value of how long agents work, given after the Executor is made (the projects are opened later than the Claude adapter): it takes the place of cfg.WorkLimitsOf.
	workLimits2 atomic.Pointer[func(string) (int, time.Duration)]
	// modelRan (MODEL-PER-AGENT-2) is told, outside every lock of a run, when the stream names the model a run in a directory really uses (root is the run's directory, as the session knows it).
	// The Bridge keeps it with the agent. Set after the Executor is made (the workspaces' records are opened later); nil: nobody is told.
	modelRan atomic.Pointer[func(root, model string)]
	keys     map[string]string
	// lastEnd is the end of the Bridge's last run on each session (memory only: a restart forgets it, and the quiet-transcript check then treats
	// any recent write as foreign, ADR-035 section 4).
	lastEnd  map[string]time.Time
	fps      map[string][32]byte
	pending  map[string]chan struct{}
	closing  chan struct{} // closed by the first Close
	version  string        // claude_code_version of the last init seen (informational)
	children int
	wg       sync.WaitGroup
}

// New validates cfg and returns an Executor. It refuses an invalid wrapper and a
// session whose writer lock this process does not hold.
func New(cfg Config) (*Executor, error) {
	if cfg.History == nil || cfg.Locks == nil || cfg.Spawner == nil {
		return nil, errors.New("runner: history store, locks and spawner are required")
	}
	if cfg.FS == nil {
		cfg.FS = claudecode.OSFS{}
	}
	if cfg.RootCheck == nil {
		cfg.RootCheck = checkRoot
	}
	if cfg.RunMax <= 0 {
		cfg.RunMax = 15 * time.Minute
	}
	if cfg.CreateRunMax <= 0 {
		cfg.CreateRunMax = 120 * time.Second
	}
	if cfg.WorkMaxTurns <= 0 {
		cfg.WorkMaxTurns = claudecode.WorkerMaxTurnsDefault
	}
	if cfg.WorkRunMax <= 0 {
		cfg.WorkRunMax = claudecode.WorkerRunMaxDefault
	}
	if cfg.WorkMaxBudgetUSD == "" {
		cfg.WorkMaxBudgetUSD = cfg.MaxBudgetUSD
	}
	if cfg.NewUUID == nil {
		cfg.NewUUID = NewSessionUUID
	}
	if cfg.NoProgressS <= 0 {
		cfg.NoProgressS = 120
	}
	if cfg.ToolLongS <= 0 {
		cfg.ToolLongS = 600
	}
	// D32 Q12: a tool threshold at or above the wall-clock cap can never fire;
	// the effective value is the cap.
	if max := int(cfg.RunMax / time.Second); max > 0 && cfg.ToolLongS > max {
		cfg.ToolLongS = max
	}
	if cfg.Grace <= 0 {
		cfg.Grace = 10 * time.Second
	}
	if cfg.GroupWait <= 0 {
		cfg.GroupWait = time.Second
	}
	if cfg.IntWait <= 0 {
		cfg.IntWait = 10 * time.Second
	}
	if cfg.TermWait <= 0 {
		cfg.TermWait = 5 * time.Second
	}
	if cfg.DrainMax <= 0 {
		cfg.DrainMax = 64 << 20
	}
	if cfg.CloseWait <= 0 {
		cfg.CloseWait = 15 * time.Second
	}
	if cfg.MaxChildren <= 0 {
		cfg.MaxChildren = 4
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if err := checkCommand(cfg); err != nil {
		return nil, err
	}
	if su := cfg.SingleUser; su != nil && su.Worker != nil {
		w, err := workerDefaults(*su.Worker)
		if err != nil {
			return nil, err
		}
		cp := *su
		cp.Worker = &w
		cfg.SingleUser = &cp
	}
	if err := claudecode.CheckVersions(cfg.AllowedVersions); err != nil {
		return nil, err
	}
	if err := claudecode.CheckToolProfile(cfg.Tools); err != nil {
		return nil, err
	}
	if err := claudecode.CheckSessionACL(cfg.Sessions, cfg.AllowedSessions); err != nil {
		return nil, err
	}
	e := &Executor{cfg: cfg, sessions: map[string]claudecode.Session{}, runs: map[string]*run{}, busy: map[string]string{}, lifecycle: map[string]string{},
		keys: map[string]string{}, lastEnd: map[string]time.Time{}, fps: map[string][32]byte{}, pending: map[string]chan struct{}{}, closing: make(chan struct{})}
	for _, s := range cfg.Sessions {
		if !cfg.Locks.Held(s.ID) {
			return nil, errors.New("runner: the writer lock of " + s.ID + " is not held")
		}
		e.sessions[s.ID] = s
	}
	// A turn_start without a turn_end belongs to a run the previous process never
	// finished: mark it restart_gap (§5). Execution state is memory only and starts
	// empty; the marker is the only trace.
	for _, s := range cfg.Sessions {
		if _, err := cfg.History.RecoverOpenTurns(s.UUID()); err != nil {
			return nil, errors.New("runner: history recovery failed for " + s.ID)
		}
	}
	return e, nil
}

// checkCommand validates the executable: the two-user wrapper rules (ADR-021 section 1), or, in the single-user mode
// (ADR-021 A1), the command rules, the home, the child HOME, the deny list and the transcript resolver.
func checkCommand(cfg Config) error {
	if err := checkCommandConfig(cfg); err != nil {
		return err
	}
	return checkCommandFile(cfg)
}

// checkCommandFile is the host half of checkCommand: the wrapper or the single-user command file as it is on the host.
func checkCommandFile(cfg Config) error {
	if su := cfg.SingleUser; su != nil {
		return claudecode.ValidateSingleUserCommand(cfg.FS, cfg.Wrapper, su.UID)
	}
	return claudecode.ValidateWrapper(cfg.FS, cfg.Wrapper)
}

// checkCommandConfig is the half of checkCommand that checks the configuration, not a host file: it holds for a run in a container too.
func checkCommandConfig(cfg Config) error {
	su := cfg.SingleUser
	if su == nil {
		return nil
	}
	switch {
	case su.Transcript == nil && su.Resolve == nil:
		return errors.New("runner: the single-user mode needs a transcript resolver")
	case su.Resolve != nil && su.Tree == nil:
		return errors.New("runner: the single-user root admission needs the filesystem of its pre-exec recheck")
	case cfg.Env.Home != su.Home:
		return errors.New("runner: the single-user child HOME must be the caller's home")
	}
	_, err := claudecode.SingleUserDenyEntries(su.Home, su.Deny)
	return err
}

// checkCommandFor is the preflight's command check for a run in dir (D97 item 2, task #1585). A run the Spawner sends into a container does not use the host's wrapper or
// command file: the host file check is replaced by the Spawner's own preflight of what the container gets (the provider's spawner checks: the workspace known, the apps
// volume as pinned, the rootless daemon, the run cap, the token, the pinned settings.json mounted read-only). The configuration checks hold for every run.
func (e *Executor) checkCommandFor(dir string) error {
	later, err := e.commandCheckFor(dir)
	if err != nil || later == nil {
		return err
	}
	return later()
}

// commandCheckFor is checkCommandFor in two parts (START-23-2, review #2103 P3-1): the checks that need no container are made now (the configuration, the host's command file) and an
// error is returned; the Spawner's own preflight of a container run is returned as later, to be run by the caller AFTER every other refusal of the run that does not need the
// container. That check may take time or start a stopped workspace, so a run that will be refused for any other reason must never reach it. later is nil for a host run.
func (e *Executor) commandCheckFor(dir string) (later func() error, err error) {
	if err := checkCommandConfig(e.cfg); err != nil {
		return nil, err
	}
	if cp, ok := e.cfg.Spawner.(ContainerPreflighter); ok {
		if check, mine := cp.ContainerPreflight(dir); mine {
			if check == nil {
				return nil, errors.New("runner: a container run without a preflight")
			}
			return check, nil
		}
	}
	return nil, checkCommandFile(e.cfg)
}

// preflightText is what a person is told when the preflight of a run refuses it: the closed word of a refusal of the Spawner (and its sentence, when the word has one: the workspace's
// container is one of another release, its body is not the pinned one, its runs are full) and nothing else; any other failure is the generic sentence, as it always was (START-23, task
// #2099: "the wrapper failed validation" said neither why nor what to do for a workspace an earlier release made).
func preflightText(err error) string {
	var sr StartRefusal
	if errors.As(err, &sr) {
		var d *reasontext.Detail
		var sd StartRefusalDetail
		if errors.As(err, &sd) {
			d = sd.StartRefusedDetail()
		}
		if t := StartRefusalTextDetail(sr.StartRefusedWord(), 0, d); t != "" {
			return t
		}
	}
	return "the wrapper failed validation"
}

func checkRoot(root string) error {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return errors.New("root is not absolute and clean")
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil || real != root {
		return errors.New("root is not a real path (symlink alias or missing)")
	}
	if info, err := (claudecode.OSFS{}).Lstat(root); err != nil || !info.Mode.IsDir() {
		return errors.New("root is not a directory")
	}
	return nil
}

func token() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func clone(x execution.Execution) execution.Execution {
	if x.Unresolved != nil {
		u := *x.Unresolved
		x.Unresolved = &u
	}
	if x.Limits != nil {
		l := *x.Limits
		x.Limits = &l
	}
	if x.LocalFailure != nil {
		l := *x.LocalFailure
		x.LocalFailure = &l
	}
	if x.Ended != nil {
		t := *x.Ended
		x.Ended = &t
	}
	if x.GuardReleasedAt != nil {
		t := *x.GuardReleasedAt
		x.GuardReleasedAt = &t
	}
	if x.RetryAttemptSince != nil {
		t := *x.RetryAttemptSince
		x.RetryAttemptSince = &t
	}
	if x.UnavailableSince != nil {
		t := *x.UnavailableSince
		x.UnavailableSince = &t
	}
	if x.StopDetail != nil {
		x.StopDetail = append([]execution.StopHolder(nil), x.StopDetail...)
	}
	x.Liveness = execution.CloneLiveness(x.Liveness)
	return x
}

func busyErr(msg string, retryable bool) error {
	return &execution.Error{Code: "SESSION_BUSY", Message: msg, Retryable: retryable}
}

// Send admits one execution. replay is true when the same session, key and
// payload returned the existing execution without a new child.
func (e *Executor) Send(ctx context.Context, req Request) (execution.Execution, bool, error) {
	uuid, perr := claudecode.ParseSessionID(req.Session)
	if perr != nil || strings.TrimSpace(req.Prompt) == "" || len(req.Prompt) > 32768 || len(req.Key) < 8 || len(req.Key) > 128 {
		return execution.Execution{}, false, execution.Fail("INVALID_INPUT", "invalid session, prompt or idempotency key")
	}
	adm, aerr := e.admitByRoot(ctx, req.Session, uuid)
	if aerr != nil {
		return execution.Execution{}, false, aerr
	}
	m, merr := e.effectiveModel(req.Model)
	if merr != nil {
		return execution.Execution{}, false, merr
	}
	req.Model = m
	k := req.Session + "\x00" + req.Key
	fp := promptModelFingerprint(req.Prompt, req.Model+"\x00"+strconv.Itoa(req.MaxTurns)+"\x00"+strconv.Itoa(req.MaxMinutes))
retry:
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return execution.Execution{}, false, execution.Fail("UNKNOWN_OUTCOME", "manager closed")
	}
	if id, ok := e.keys[k]; ok {
		if e.fps[k] != fp {
			e.mu.Unlock()
			return execution.Execution{}, false, execution.Fail("IDEMPOTENCY_CONFLICT", "idempotency key reused with different payload")
		}
		r := e.runs[id]
		e.mu.Unlock()
		return r.snapshot(), true, nil
	}
	if p, ok := e.pending[k]; ok {
		if e.fps[k] != fp {
			e.mu.Unlock()
			return execution.Execution{}, false, execution.Fail("IDEMPOTENCY_CONFLICT", "idempotency key reused with different payload")
		}
		e.mu.Unlock()
		select {
		case <-p:
			goto retry
		case <-ctx.Done():
			return execution.Execution{}, false, ctx.Err()
		}
	}
	// ADR-025 A1: the archive check shares this critical section with the busy check, after the replay and pending-key branches (a replay
	// returns an earlier execution and starts nothing). An archive that committed is seen here; one in flight holds the lifecycle reservation.
	if e.archivedLocked(req.Session) {
		e.mu.Unlock()
		return execution.Execution{}, false, &execution.Error{Code: "FORBIDDEN", Message: "session is archived", Reason: "session_archived"}
	}
	if e.busy[req.Session] != "" || e.lifecycle[req.Session] != "" {
		e.mu.Unlock()
		return execution.Execution{}, false, execution.Fail("SESSION_BUSY", "session has an active or uncertain execution or a lifecycle change in flight")
	}
	// Reserve the guard before any IO, so unrelated sessions are not blocked. The child
	// slot is taken only after the preflight: a session that is refused is told so
	// (NOT_FOUND, FORBIDDEN) even at capacity.
	r := e.newRun(uuid, req, adm)
	e.busy[req.Session] = r.id
	e.runs[r.id] = r
	e.pending[k] = make(chan struct{})
	e.fps[k] = fp
	e.wg.Add(1)
	e.mu.Unlock()

	slot := false
	reject := func(err error) (execution.Execution, bool, error) {
		e.mu.Lock()
		if e.busy[req.Session] == r.id {
			delete(e.busy, req.Session)
		}
		delete(e.runs, r.id)
		delete(e.fps, k)
		close(e.pending[k])
		delete(e.pending, k)
		if slot {
			e.children--
		}
		e.mu.Unlock()
		e.wg.Done()
		return execution.Execution{}, false, err
	}
	if err := e.preflight(r); err != nil {
		return reject(err)
	}
	e.mu.Lock()
	if e.children >= e.cfg.MaxChildren {
		e.mu.Unlock()
		return reject(busyErr("child capacity reached", true))
	}
	e.children++
	slot = true
	e.mu.Unlock()
	err := e.cfg.History.BeginTurn(uuid, r.id, claudecode.TurnStart{Prompt: req.Prompt, Principal: req.Principal, KeyHashPrefix: keyPrefix(req.Key)})
	switch {
	case errors.Is(err, claudecode.ErrSessionHistoryFull):
		return reject(execution.Fail("UPSTREAM_FAILURE", "session history is at its size bound; archive segments before a new execution"))
	case err != nil:
		return reject(execution.Fail("UPSTREAM_FAILURE", "history store unavailable"))
	}
	r.stepBegin()
	e.mu.Lock()
	e.keys[k] = r.id
	close(e.pending[k])
	delete(e.pending, k)
	e.mu.Unlock()
	go e.work(r, req.Prompt)
	return r.snapshot(), false, nil
}

func keyPrefix(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])[:16]
}

// preflight is the Claude admission preflight (§2): there is nothing native to
// read, so the checks are the allowlist, the writer lock, the root, the wrapper.
// A failure starts no child and the caller releases only its own reservation.
func (e *Executor) preflight(r *run) error {
	s, ok := e.sessions[r.session]
	if r.adm != nil {
		// root admission (slice S3): the session exists only as the resolution just found it; its writer lock is taken
		// now, at its first prompt (ADR-021 A1 section 3.4), like an OpenCode session admitted by root.
		s, ok = claudecode.Session{ID: r.session, Root: r.adm.Dir}, true
		if err := e.cfg.Locks.Ensure(r.session); err != nil {
			return execution.Fail("FORBIDDEN", "writer ownership of the session could not be taken")
		}
	}
	if !ok {
		return execution.Fail("NOT_FOUND", "session is not in the Claude allowlist")
	}
	if !e.cfg.Locks.Held(r.session) && r.adm == nil {
		return execution.Fail("FORBIDDEN", "writer ownership of the session is not held")
	}
	if err := e.cfg.RootCheck(s.Root); err != nil {
		return execution.Fail("FORBIDDEN", "session root failed the path checks")
	}
	containerCheck, err := e.commandCheckFor(s.Root)
	if err != nil {
		return execution.Fail("FORBIDDEN", preflightText(err))
	}
	if su := e.cfg.SingleUser; su != nil {
		// ADR-021 A1: the resume value is the admitted transcript of exactly this session, and the root must not
		// equal, contain or lie inside any path of the deny list (inside the working directory a deny rule is all
		// that is left).
		var tp string
		var err error
		if r.adm != nil {
			tp = r.adm.Transcript
		} else {
			tp, err = su.Transcript(s)
		}
		if err != nil {
			return execution.Fail("FORBIDDEN", "the session transcript could not be admitted")
		}
		// ADR-035 3.1 and Q9: the profile follows from the admitted directory and the creation record, never from the call.
		wroot, serr := e.selectProfile(s.Root, s.UUID(), tp)
		if serr != nil {
			return serr
		}
		// D101 items 2 and 3: a run the Spawner sends into a container resumes the transcript of THAT workspace's claude directory, as the container sees it; a host run never
		// resumes a transcript of the workspaces' tree.
		view, ctr, verr := e.containerViewOf(s.Root)
		if verr != nil {
			return e.unmappedRefusal(verr, containerCheck)
		}
		transcriptOK := claudecode.ValidTranscriptPath(tp, su.Home)
		switch {
		case ctr && wroot != "":
			return execution.Fail("FORBIDDEN", "a worker run in a workspace is not built")
		case ctr:
			ctp, ok := claudecode.ContainerTranscript(view.ClaudeHost, tp)
			transcriptOK = ok
			r.ctr, r.ctrTranscript = &view, ctp
		case wroot != "":
			w, _ := claudecode.WorkerName(wroot)
			transcriptOK = claudecode.ValidTranscriptPathIn(tp, su.Worker.Policy.ConfigDir(w))
		}
		if !ctr && !e.hostTranscriptOutsideWorkspaces(tp) {
			transcriptOK = false
		}
		if !transcriptOK || filepath.Base(tp) != s.UUID()+".jsonl" {
			return execution.Fail("FORBIDDEN", "the session transcript could not be admitted")
		}
		entries, err := claudecode.SingleUserDenyEntries(su.Home, su.Deny)
		if err != nil {
			return execution.Fail("FORBIDDEN", "the deny list is invalid")
		}
		for _, d := range entries {
			if claudecode.PathsOverlap(s.Root, d) {
				return execution.Fail("FORBIDDEN", "the session root overlaps a protected path")
			}
		}
		r.transcript = tp
		if wroot != "" {
			if err := e.workerPreflight(r, wroot, s.Root); err != nil {
				return err
			}
		}
	}
	if e.cfg.SingleUser == nil {
		if _, ctr, err := e.containerViewOf(s.Root); err != nil || ctr {
			return execution.Fail("FORBIDDEN", "a container run needs the single_user mode")
		}
	}
	// the container's own preflight is the LAST refusal: everything above needed no container (START-23-2)
	if containerCheck != nil {
		if err := containerCheck(); err != nil {
			return execution.Fail("FORBIDDEN", preflightText(err))
		}
	}
	r.root = s.Root
	if r.ctr != nil {
		r.m = e.containerMachine(r)
	}
	return nil
}

// unmappedRefusal is the refusal of a run whose container cannot be mapped (the Spawner has no view of its workspace). The generic sentence says neither why nor what to do, and the
// Spawner knows: its check says it with the closed word (a running workspace of another release, a body that is not the pinned one). That check starts nothing and waits for nothing
// (a stopped workspace passes it and has a Pending view, never a missing one), so it is asked here, only to give the reason.
func (e *Executor) unmappedRefusal(refused error, check func() error) error {
	if check != nil {
		if err := check(); err != nil {
			return execution.Fail("FORBIDDEN", preflightText(err))
		}
	}
	return refused
}

// containerMachine is the verdict machine of a run in a workspace's container, from the run's container view (its rights, so: after a Pending view was completed).
func (e *Executor) containerMachine(r *run) *claudecode.Machine {
	// D101 item 3: the CLI in the container reports its own cwd, so the identity check is against the container path
	// HOTFIX-RC23-INIT (task #2006): the baseline-only D81 policy, as in containerCreateMachine: the real CLI loads its builtin plugins, which are in the approved set in both modes.
	cfg := claudecode.Config{RequestedUUID: r.uuid, CanonicalRoot: r.ctr.Dir, AllowedVersions: e.cfg.AllowedVersions, Tools: e.cfg.Tools, Extensions: &claudecode.ExtensionPolicy{}}
	if r.ctr.Works() { // WS-WRITE: the init event must show the work tools and the work permission mode (D153: bypassPermissions)
		cfg.Tools, cfg.PermissionMode = claudecode.ContainerWorkTools(), claudecode.ContainerWorkMode
	}
	return claudecode.NewMachine(cfg)
}

// hostTranscriptOutsideWorkspaces is the host run's guard against a workspace transcript (WIRE-1e-2): a Spawner that maps containers says which paths are the workspaces'. A
// Spawner that sends runs into containers (a ContainerPreflighter) but has no mapper cannot tell, so the guard refuses rather than being skipped (task #1657, #1647 P3-3);
// a Spawner that does neither is the host's only and has no workspace tree.
func (e *Executor) hostTranscriptOutsideWorkspaces(tp string) bool {
	if cm, ok := e.cfg.Spawner.(ContainerMapper); ok {
		return !cm.Inside(tp)
	}
	_, routes := e.cfg.Spawner.(ContainerPreflighter)
	return !routes
}

// containerViewOf is the container view of a run in dir (D101 items 2 and 3): ctr false for a run the Spawner keeps on the host; an error (a refusal) for a run the Spawner
// sends into a container but cannot map exactly.
func (e *Executor) containerViewOf(dir string) (ContainerView, bool, error) {
	cp, ok := e.cfg.Spawner.(ContainerPreflighter)
	if !ok {
		return ContainerView{}, false, nil
	}
	if _, mine := cp.ContainerPreflight(dir); !mine {
		return ContainerView{}, false, nil
	}
	refused := execution.Fail("FORBIDDEN", "the run in the workspace could not be mapped into its container")
	cm, ok := e.cfg.Spawner.(ContainerMapper)
	if !ok {
		return ContainerView{}, true, refused
	}
	v, ok := cm.ContainerView(dir)
	if !ok || !claudecode.ContainerWorkDir(v.Dir) || !filepath.IsAbs(v.ClaudeHost) || filepath.Clean(v.ClaudeHost) != v.ClaudeHost || v.ClaudeHost == "/" ||
		(v.Rights != "" && v.Rights != RightsRead && v.Rights != RightsWork) {
		return ContainerView{}, true, refused
	}
	return v, true, nil
}

// workerDefaults applies the defaults and bounds of the worker limits (ADR-035 3.1): turns 1..1000 (default 300), RunMax
// 1m..24h (default 3h), free space default 4 GiB. A value outside its bound refuses the configuration.
func workerDefaults(w claudecode.WorkerRuntime) (claudecode.WorkerRuntime, error) {
	if w.MaxTurns == 0 {
		w.MaxTurns = claudecode.WorkerMaxTurnsDefault
	}
	if w.RunMax == 0 {
		w.RunMax = claudecode.WorkerRunMaxDefault
	}
	if w.MinFree == 0 {
		w.MinFree = claudecode.WorkerMinFreeDefault
	}
	if w.QuietWindow <= 0 {
		w.QuietWindow = claudecode.WorkerQuietWindowDefault
	}
	if w.HolderTick <= 0 {
		w.HolderTick = claudecode.WorkerHolderTickDefault
	}
	switch {
	case w.Host == nil:
		return w, errors.New("runner: the worker profile needs its host")
	case w.MaxTurns < 1 || w.MaxTurns > 1000:
		return w, errors.New("runner: limits.claude_worker_max_turns must be 1..1000")
	case w.RunMax < claudecode.WorkerRunMaxFloor || w.RunMax > claudecode.WorkerRunMaxCeiling:
		return w, errors.New("runner: limits.claude_worker_run_max must be 1m..24h")
	case w.MaxBudgetUSD != "" && !claudecode.ValidBudget(w.MaxBudgetUSD):
		return w, errors.New("runner: limits.claude_worker_max_budget_usd is not a valid amount")
	case w.Resolve == nil || w.Exists == nil:
		return w, errors.New("runner: the worker profile needs the per-worker session discovery")
	}
	if err := w.Policy.Check(); err != nil {
		return w, err
	}
	return w, nil
}

// resolveWorker admits uuid in the projects tree of each worker's CLAUDE_CONFIG_DIR. found is false when no worker tree holds
// it; a uuid admitted in two trees is refused (never a choice).
func (e *Executor) resolveWorker(ctx context.Context, uuid string) (claudecode.Admitted, bool, error) {
	su := e.cfg.SingleUser
	if su == nil || su.Worker == nil {
		return claudecode.Admitted{}, false, nil
	}
	var hit *claudecode.Admitted
	for _, root := range su.Worker.Policy.Roots {
		a, err := su.Worker.Resolve(ctx, root, uuid)
		switch {
		case err == nil:
			if hit != nil {
				return claudecode.Admitted{}, false, nil
			}
			a := a
			hit = &a
		case errors.Is(err, claudecode.ErrNotAdmitted):
		default:
			return claudecode.Admitted{}, false, err
		}
	}
	if hit == nil {
		return claudecode.Admitted{}, false, nil
	}
	return *hit, true, nil
}

// selectProfile is the profile selection of ADR-035 3.1 with Q9: the worker root of a worker run, or "" for the read-only
// profile. A directory under a worker root outside the closed character set is refused (worker_path_charset), never run
// read-only. Only a session whose transcript lies in the worker's own CLAUDE_CONFIG_DIR AND that the Bridge recorded at
// create gets the worker profile. A session under a worker root in ~/.claude keeps the read-only profile; one in a worker's
// config tree without a record is refused.
func (e *Executor) selectProfile(dir, uuid, transcript string) (string, error) {
	su := e.cfg.SingleUser
	if su == nil || su.Worker == nil {
		return "", nil
	}
	w := su.Worker
	root, err := w.Policy.Select(dir)
	if err != nil {
		return "", execution.Fail("INVALID_INPUT", "worker_path_charset: the directory is outside the closed character set of a worker path")
	}
	if root == "" {
		return "", nil
	}
	name, err := claudecode.WorkerName(root)
	if err != nil {
		return "", execution.Fail("FORBIDDEN", "the worker root is not configured")
	}
	if !claudecode.ValidTranscriptPathIn(transcript, w.Policy.ConfigDir(name)) {
		return "", nil
	}
	if !w.Record.Has(uuid) {
		return "", execution.Fail("NOT_FOUND", "the session is not one Cirak created under this worker root")
	}
	return root, nil
}

// workerExtensionPolicy is the D81 policy of one worker run: always set, so the init check compares names to the baseline and the approved set and
// never falls back to the older "no plugin, no server" rule. With the account opt-in off the approved set is empty (only the builtin baseline loads, no
// MCP server). With it on, the approved file is read: missing is the empty set (the first run is refused at init, listing what it observed, and the
// maintainer runs `cirak claude extensions approve`); an unreadable, wrongly owned, wrongly moded or malformed file refuses the start.
func workerExtensionPolicy(w *claudecode.WorkerRuntime, name string) (*claudecode.ExtensionPolicy, error) {
	p := &claudecode.ExtensionPolicy{Account: w.Policy.AccountExtensions, Deny: w.Policy.MCPDeny}
	if !p.Account {
		return p, nil
	}
	if w.Extensions == nil {
		return nil, execution.Fail("FORBIDDEN", "the approved-extension set is not available")
	}
	set, _, err := w.Extensions.Load(name, false)
	if err != nil {
		return nil, execution.Fail("FORBIDDEN", "the approved-extension set is unusable (run `cirak claude extensions show "+name+"`)")
	}
	p.Plugins, p.MCP = set.Plugins, set.MCP
	return p, nil
}

// recordObservedExtensions writes the names a refused init reported, for `cirak claude extensions approve` to show; best effort, names only.
func recordObservedExtensions(w *claudecode.WorkerRuntime, name string, v claudecode.Verdict) {
	if w == nil || w.Extensions == nil || v.Reason != "EXTENSIONS_UNAPPROVED" || (len(v.ObservedPlugins) == 0 && len(v.ObservedMCP) == 0) {
		return
	}
	_ = w.Extensions.Save(name, true, claudecode.ExtensionSet{Version: 1, Plugins: v.ObservedPlugins, MCP: v.ObservedMCP})
}

// workerListing is the names-only listing of the lifecycle root and of its credential directory, for the other-roots list.
func workerListing(w *claudecode.WorkerRuntime) ([]string, []string, error) {
	lc, err := w.Host.ListNames(w.Policy.Lifecycle)
	if err != nil {
		return nil, nil, err
	}
	gh, err := w.Host.ListNames(w.Policy.Lifecycle + "/" + claudecode.WorkerGHDir)
	if err != nil {
		return nil, nil, err
	}
	return lc, gh, nil
}

// workerPreflight is the worker start check of ADR-035 3.4 and 3.6: the policy (the OpenCode layout included), the run's lists,
// the per-worker temp directory, the pinned user settings, the sandbox commands and the free space. A failure starts no child.
// On success the run carries the worker lists, the worker limits and the worker post-init check.
func (e *Executor) workerPreflight(r *run, root, dir string) error {
	su := e.cfg.SingleUser
	w := su.Worker
	if err := w.Policy.Check(); err != nil {
		return execution.Fail("FORBIDDEN", "the worker profile is not usable: "+err.Error())
	}
	lc, gh, err := workerListing(w)
	if err != nil {
		return execution.Fail("FORBIDDEN", "the lifecycle root could not be listed")
	}
	run, err := w.Policy.Run(root, dir, lc, gh)
	if err != nil {
		return workerRenderRefusal(err)
	}
	if err := w.Host.EnsureTmp(run.TmpDir, su.UID); err != nil {
		return execution.Fail("FORBIDDEN", "the worker temp directory failed its checks")
	}
	user, err := claudecode.RenderWorkerUserSettings(run)
	if err == nil {
		err = w.Host.PinConfig(run.ConfigDir, su.UID, user)
	}
	if err != nil {
		return execution.Fail("FORBIDDEN", "the worker configuration directory failed its checks")
	}
	sfs := w.SandboxFS
	if sfs == nil {
		sfs = claudecode.OSFS{}
	}
	if err := claudecode.CheckSandboxTools(sfs, e.cfg.Env.Path); err != nil {
		return execution.Fail("FORBIDDEN", "the Bash sandbox is not available")
	}
	free, err := w.Host.FreeBytes(dir)
	if err != nil || free < w.MinFree {
		return execution.Fail("SESSION_LIMIT", "disk_low: free space below limits.claude_worker_min_free")
	}
	if err := e.singleWriter(r, dir); err != nil {
		return err
	}
	ext, err := workerExtensionPolicy(w, run.Name)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.workerRoot, r.worker, r.runMax = root, &run, w.RunMax
	r.m = claudecode.NewMachine(claudecode.Config{RequestedUUID: r.uuid, CanonicalRoot: dir, AllowedVersions: e.cfg.AllowedVersions,
		Tools: claudecode.WorkerTools(), PermissionMode: "dontAsk", Extensions: ext, FailOnExtensionRefusal: true})
	return nil
}

func (e *Executor) release(session, id string) {
	e.mu.Lock()
	if e.busy[session] == id {
		delete(e.busy, session)
		e.lastEnd[session] = e.cfg.Now()
	}
	e.mu.Unlock()
}

// childDone gives the child slot back once the process was reaped or never started.
func (e *Executor) childDone() {
	e.mu.Lock()
	e.children--
	e.mu.Unlock()
	e.wg.Done()
}

func (e *Executor) find(id string) (*run, error) {
	e.mu.Lock()
	r := e.runs[id]
	e.mu.Unlock()
	if r == nil {
		return nil, execution.Fail("NOT_FOUND", "unknown execution")
	}
	return r, nil
}

// Version is the claude_code_version of the last correlated init the Executor saw ("" before
// any run). It is informational (the capabilities block), never used for correctness: the
// allowlist check is the machine's.
// Model is the configured single model (harness.claude.model); the MCP layer uses it as
// the effective value when no per-run model and no allowlist are configured.
func (e *Executor) Model() string { return e.cfg.Model }

// RunLimits are the turns and whole minutes (rounded up) a run may use: those of a run that works (work true) or of a read-only question (RUN-LIMITS, #2773).
func (e *Executor) RunLimits(work bool) (turns, minutes int) {
	return e.RunLimitsOf("", work)
}

// RunLimitsOf is RunLimits for the session of one directory: a run that works there has the console's value of its project where the console has one (LIMITS-IN-CONSOLE); dir "" is RunLimits.
func (e *Executor) RunLimitsOf(dir string, work bool) (turns, minutes int) {
	turns, minutes, _ = e.RunLimitsFrom(dir, work)
	return turns, minutes
}

// RunLimitsFrom is RunLimitsOf that also says a limit is the console's value (and not the configured one).
func (e *Executor) RunLimitsFrom(dir string, work bool) (turns, minutes int, console bool) {
	turns, d := e.cfg.MaxTurns, e.cfg.RunMax
	if work {
		turns, d, console = e.workLimitsFrom(dir)
	}
	return turns, int((d + time.Minute - 1) / time.Minute), console
}

// SetModelRan gives the Executor the function that is told of the model a run really uses; nil takes it away.
func (e *Executor) SetModelRan(f func(root, model string)) {
	if f == nil {
		e.modelRan.Store(nil)
		return
	}
	e.modelRan.Store(&f)
}

// SetWorkLimitsOf gives the Executor the console's value of how long agents work (Config.WorkLimitsOf, set after the Executor is made); nil takes it away.
func (e *Executor) SetWorkLimitsOf(f func(dir string) (turns int, runMax time.Duration)) {
	if f == nil {
		e.workLimits2.Store(nil)
		return
	}
	e.workLimits2.Store(&f)
}

// workLimits are the steps and the time of a run that works in dir: the console's value where it has one, else the configured one.
func (e *Executor) workLimits(dir string) (turns int, d time.Duration) {
	turns, d, _ = e.workLimitsFrom(dir)
	return turns, d
}

// workLimitsFrom is workLimits that also says one of the two is the console's.
func (e *Executor) workLimitsFrom(dir string) (turns int, d time.Duration, console bool) {
	turns, d = e.cfg.WorkMaxTurns, e.cfg.WorkRunMax
	f := e.cfg.WorkLimitsOf
	if late := e.workLimits2.Load(); late != nil {
		f = *late
	}
	if f != nil && dir != "" {
		t, m := f(dir)
		if t > 0 && t <= maxWorkTurns {
			turns, console = t, true
		}
		if m > 0 && m <= maxWorkRun {
			d, console = m, true
		}
	}
	return turns, d, console
}

// The most the console's value may be (D233): the turns bound of an argv and a day. A value outside them is not taken: the configured one stays.
const (
	maxWorkTurns = 1000
	maxWorkRun   = 24 * time.Hour
)

func (e *Executor) effectiveModel(requested string) (string, error) {
	if requested != "" {
		if !claudecode.ValidModelName(requested) {
			return "", execution.Fail("MODEL_NOT_ALLOWED", "invalid Claude model name")
		}
		if len(e.cfg.AllowedModels) == 0 {
			// A legacy configuration has only harness.claude.model: the configured model is
			// its own one-entry allowlist, so the MCP layer may pass it explicitly (the
			// effective value it resolved) without inventing a list. MODEL-PER-AGENT (D225):
			// without a list Claude Code's own aliases may be named too, and `default` is what
			// runs when nothing is said (the configured model, or none: the CLI's own).
			// Any other explicit value is still refused.
			if requested == e.cfg.Model {
				return requested, nil
			}
			if claudecode.IsModelAlias(requested) {
				if requested == "default" {
					return e.cfg.Model, nil
				}
				return requested, nil
			}
			return "", execution.Fail("MODEL_NOT_ALLOWED", "model is not the configured single Claude model or one of Claude Code's aliases (default, opus, sonnet, haiku); harness.claude.models names others")
		}
		if !containsModel(e.cfg.AllowedModels, requested) {
			return "", execution.Fail("MODEL_NOT_ALLOWED", "model is not in harness.claude.models")
		}
		return requested, nil
	}
	if len(e.cfg.AllowedModels) > 0 {
		return e.cfg.AllowedModels[0], nil
	}
	return e.cfg.Model, nil
}

func containsModel(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func promptModelFingerprint(prompt, model string) [32]byte {
	h := sha256.New()
	for _, v := range []string{prompt, model} {
		// 8-byte big-endian length prefix, written without an extra import (the
		// runner's import allowlist is a security control, pure_test.go).
		n := uint64(len(v))
		var prefix [8]byte
		for i := 7; i >= 0; i-- {
			prefix[i] = byte(n)
			n >>= 8
		}
		_, _ = h.Write(prefix[:])
		_, _ = h.Write([]byte(v))
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

func (e *Executor) Version() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.version
}

func (e *Executor) setVersion(v string) {
	if len(v) > 32 {
		return
	}
	e.mu.Lock()
	e.version = v
	e.mu.Unlock()
}

// Sessions returns the allowlisted sessions this Executor serves, in allowlist order.
func (e *Executor) Sessions() []claudecode.Session {
	out := make([]claudecode.Session, len(e.cfg.Sessions))
	copy(out, e.cfg.Sessions)
	return out
}

// Owns reports whether the execution ID belongs to this Executor (routing in the MCP layer).
func (e *Executor) Owns(id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.runs[id] != nil
}

// Get returns a snapshot of an execution.
func (e *Executor) Get(id string) (execution.Execution, error) {
	r, err := e.find(id)
	if err != nil {
		return execution.Execution{}, err
	}
	return r.snapshot(), nil
}

// Verdict returns the state machine's verdict of an execution (decided or not).
func (e *Executor) Verdict(id string) (claudecode.Verdict, error) {
	r, err := e.find(id)
	if err != nil {
		return claudecode.Verdict{}, err
	}
	return r.verdictCopy(), nil
}

// Wait blocks until the child of an execution was reaped (or ctx ends) and
// returns the final snapshot.
func (e *Executor) Wait(ctx context.Context, id string) (execution.Execution, error) {
	r, err := e.find(id)
	if err != nil {
		return execution.Execution{}, err
	}
	select {
	case <-r.done:
		return r.snapshot(), nil
	case <-ctx.Done():
		return r.snapshot(), ctx.Err()
	}
}

// ActiveExecution is the id of the execution that holds the session's guard now, or "" (MSG-1, ADR-043: the execution a waiting message waits behind).
func (e *Executor) ActiveExecution(session string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.busy[session]
}

// SessionGuard reports whether the in-process guard of a session is held and the
// execution state behind it, like execution.Manager.SessionGuard.
func (e *Executor) SessionGuard(session string) (held bool, state string) {
	e.mu.Lock()
	id := e.busy[session]
	r := e.runs[id]
	e.mu.Unlock()
	if id == "" || r == nil {
		return false, ""
	}
	return true, r.snapshot().State
}

// Interrupt is interrupt_execution (ADR-021 §4, reason user): SIGINT to the child's group,
// then the bounded SIGINT-to-SIGTERM escalation, and the machine decides (row 5 only when the
// CLI acknowledges with an aborted_* result, row 6b when the escalation is exhausted). It
// returns the execution as it was at request time (it can still be running) and the caller
// polls. An execution that already has a verdict is returned unchanged and nothing is sent.
// Authorization is the caller's (wiring slice): it is not exposed through MCP here.
func (e *Executor) Interrupt(id string) (execution.Execution, error) {
	r, err := e.find(id)
	if err != nil {
		return execution.Execution{}, err
	}
	return r.userInterrupt(), nil
}

// Close stops admitting and interrupts every live child (SIGINT, reason shutdown, §3
// row 9s; then the §4 escalation). It waits up to CloseWait for them to be reaped, then
// ABANDONS the wait: a child that ignores SIGINT is not killed (ADR-021 §4), its run keeps
// its guard held, and its execution ID is returned so the caller can log the abandonment.
// A run whose Wait returned an unknown status (the pipeline ended, the child may not have)
// is returned too (#253 P3-3). The
// guard of an interrupted run stays held in any case: the verdict is unknown.
//
// Close is idempotent: only the first call interrupts and waits. A repeated call returns
// at once with the executions that are STILL not reaped at that moment (no second wait).
func (e *Executor) Close() []string {
	e.mu.Lock()
	first := !e.closed
	e.closed = true
	if first {
		close(e.closing)
	}
	runs := make([]*run, 0, len(e.runs))
	for _, r := range e.runs {
		runs = append(runs, r)
	}
	e.mu.Unlock()
	if first {
		for _, r := range runs {
			r.shutdown()
		}
		done := make(chan struct{})
		go func() { e.wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(e.cfg.CloseWait):
		}
	}
	var abandoned []string
	for _, r := range runs {
		if r.unreaped() {
			abandoned = append(abandoned, r.id)
		}
	}
	sort.Strings(abandoned)
	return abandoned
}

// admitByRoot is the per-call root admission of the single-user mode (slice S3): a claudecode: session that is not on the
// explicit list is resolved by the names-only resolution, every call, and nothing is remembered. It returns nil for a
// listed session, for the two-user mode and when the mode has no resolver (the S2 behaviour).
func (e *Executor) admitByRoot(ctx context.Context, session, uuid string) (*claudecode.Admitted, error) {
	su := e.cfg.SingleUser
	if su == nil || su.Resolve == nil {
		return nil, nil
	}
	if _, listed := e.sessions[session]; listed {
		return nil, nil
	}
	adm := claudecode.AdmittedFrom(ctx)
	if adm == nil || adm.ID != session || adm.UUID != uuid {
		a, err := su.Resolve(ctx, uuid)
		switch {
		case err == nil:
			adm = &a
		case errors.Is(err, claudecode.ErrNotAdmitted):
			// ADR-035 Q7 (a): a session the Bridge created under a worker root lives in that worker's CLAUDE_CONFIG_DIR.
			wa, found, werr := e.resolveWorker(ctx, uuid)
			switch {
			case werr != nil:
				return nil, execution.Fail("UPSTREAM_FAILURE", "the session discovery could not complete")
			case !found:
				return nil, execution.Fail("NOT_FOUND", "session is not in the Claude allowlist and is not admitted by root")
			}
			adm = &wa
		default:
			return nil, execution.Fail("UPSTREAM_FAILURE", "the session discovery could not complete")
		}
	} // else: resolved by this same call's admission (one budget per call); the pre-exec recheck still runs
	if su.RootCheck != nil {
		ok, err := su.RootCheck(ctx, session, adm.Dir)
		if err != nil {
			return nil, execution.Fail("UPSTREAM_FAILURE", "the workspace check could not complete")
		}
		if !ok {
			return nil, execution.Fail("FORBIDDEN", "workspace not authorized")
		}
	}
	return adm, nil
}

func (e *Executor) newRun(uuid string, req Request, adm *claudecode.Admitted) *run {
	now := e.cfg.Now().UTC()
	id := token()
	root := e.sessions[req.Session].Root
	if adm != nil {
		root = adm.Dir // the child runs in the ONE project directory the resolution found (ADR-021 A1 section 3.3 item 7)
	}
	r := &run{
		e: e, id: id, session: req.Session, uuid: uuid, root: root, adm: adm, model: req.Model, jobTurns: req.MaxTurns, jobMinutes: req.MaxMinutes, done: make(chan struct{}),
		view:     execution.Execution{ID: id, SessionID: req.Session, MessageID: "msg_" + id[:16], Model: req.Model, ModelFrom: req.ModelFrom, State: "submitting", Started: now, Updated: now},
		m:        claudecode.NewMachine(claudecode.Config{RequestedUUID: uuid, CanonicalRoot: root, AllowedVersions: e.cfg.AllowedVersions, Tools: e.cfg.Tools}),
		liveness: execution.NewClaudeLiveness(e.cfg.NoProgressS, e.cfg.ToolLongS),
	}
	r.view.SetOwner(req.Owner) // ADR-044 P1: the run is recorded with its owner
	return r
}

// InFlight is the number of executions that are not in a terminal state (submitting, running, unknown) and whose guard the operator
// has not released: the read-only count of
// the restart guard (R3-LIVE, #809). It copies the run pointers under the executor lock, then locks each run alone, as the
// OpenCode manager's count does.
func (e *Executor) InFlight() int {
	e.mu.Lock()
	runs := make([]*run, 0, len(e.runs))
	for _, r := range e.runs {
		runs = append(runs, r)
	}
	e.mu.Unlock()
	n := 0
	for _, r := range runs {
		r.mu.Lock()
		switch r.view.State {
		case "completed", "failed", "interrupted":
		default:
			// a run the OPERATOR released (ReleaseGuard re-checked that the child exited and its process group is empty) has nothing
			// alive left: it no longer blocks a restart (R836-FIX-1, #846 P2-1). Nothing here releases a guard.
			if r.view.GuardReleasedAt == nil {
				n++
			}
		}
		r.mu.Unlock()
	}
	return n
}

// InFlightRuns names up to execution.MaxInFlightListed of the runs InFlight counts, with the same lock order: it copies the run
// pointers under e.mu and then locks each run alone. A run whose verdict is unknown with nothing left alive (the child exited and
// its process group is empty) is no_answer; every other run counted in flight is working.
func (e *Executor) InFlightRuns() []execution.InFlightRun {
	e.mu.Lock()
	runs := make([]*run, 0, len(e.runs))
	for _, r := range e.runs {
		runs = append(runs, r)
	}
	e.mu.Unlock()
	out := make([]execution.InFlightRun, 0, len(runs))
	for _, r := range runs {
		r.mu.Lock()
		switch r.view.State {
		case "completed", "failed", "interrupted":
		default:
			if r.view.GuardReleasedAt == nil {
				word := execution.InFlightWorking
				if r.view.State == "unknown" && r.exited && r.gone {
					word = execution.InFlightNoAnswer
				}
				out = append(out, execution.InFlightRun{SessionID: r.session, ExecutionID: r.id, Started: r.view.Started.UTC().Format(time.RFC3339), State: word})
			}
		}
		r.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Started != out[j].Started {
			return out[i].Started < out[j].Started
		}
		return out[i].ExecutionID < out[j].ExecutionID
	})
	if len(out) > execution.MaxInFlightListed {
		out = out[:execution.MaxInFlightListed]
	}
	return out
}

// maxUnresolvedListed bounds the list UnresolvedExited returns (the admin answer stays small).
const maxUnresolvedListed = 10

// UnresolvedExited lists the runs whose verdict is unknown while the child is gone (exited, process group empty): they still count
// in InFlight and keep their session guard (D14 Q3: only the operator releases it), but nothing is running, so the operator can be
// told exactly what clears them (R4-INFLIGHT, #835). A run whose exit is unknown, or whose group still has members, is NOT listed:
// its child may be alive. At most maxUnresolvedListed entries, in no particular order.
func (e *Executor) UnresolvedExited() []execution.UnresolvedRun {
	e.mu.Lock()
	runs := make([]*run, 0, len(e.runs))
	for _, r := range e.runs {
		runs = append(runs, r)
	}
	e.mu.Unlock()
	var out []execution.UnresolvedRun
	for _, r := range runs {
		r.mu.Lock()
		if r.guardRecoverableLocked() && r.view.GuardReleasedAt == nil && r.exited && r.gone && len(out) < maxUnresolvedListed {
			out = append(out, execution.UnresolvedRun{SessionID: r.session, ExecutionID: r.id})
		}
		r.mu.Unlock()
	}
	return out
}

// workerRenderRefusal is the FORBIDDEN of a worker run whose settings could not be rendered. An entry under the lifecycle root with
// an unrenderable name is named (its quoted name, never a path) so the operator can fix it (#1055 P3); any other cause keeps the
// closed message.
func workerRenderRefusal(err error) error {
	var we *claudecode.WorkerEntryError
	if errors.As(err, &we) {
		return execution.Fail("FORBIDDEN", "the worker settings could not be rendered: "+we.Reason())
	}
	return execution.Fail("FORBIDDEN", "the worker settings could not be rendered")
}

// ---- ADR-035 slice S3: the single writer ---------------------------------------------------------------------------------

// ownPIDs are the pids of the Bridge's own children, which the process scan never counts as holders. Pid is part of Child, so a production child always names
// itself (review #1073 P1); a fake with no pid (0) contributes nothing and the scan then counts it, which can only refuse more.
func (e *Executor) ownPIDs() map[int]bool {
	e.mu.Lock()
	runs := make([]*run, 0, len(e.runs))
	for _, r := range e.runs {
		runs = append(runs, r)
	}
	e.mu.Unlock()
	own := map[int]bool{}
	for _, r := range runs {
		r.mu.Lock()
		if r.child != nil && r.child.Pid() > 0 {
			own[r.child.Pid()] = true
		}
		r.mu.Unlock()
	}
	return own
}

// HolderState is the single-writer answer the console asks, read-only, before it lets a human open a writer terminal (ADR-037 S2; ADR-035 section 4 S3;
// D74): "found" with the holders' sorted pids (at most claudecode.MaxHolderPIDs), "none" when every configured scan completed and found no holder, and
// "unknown" whenever a scan cannot say none (no scan configured, no process list, over its bound, an unreadable candidate, a cancelled request). Two scans
// may answer: the worker profile's directory scan of dir (ADR-035 S3) and the session-id scan of uuid (D74, the single_user mode); when both are
// configured both must say none, and any found pid is reported. It starts nothing, takes no guard, never kills, signals or writes, and reads no environ
// (the scans' ProcFS has no such method). The Bridge's own children never count. The transcript-quiet rule of a start is not part of it: that one
// protects Cirak's run, this one a human attach.
func (e *Executor) HolderState(ctx context.Context, uuid, dir string) (string, []int) {
	su := e.cfg.SingleUser
	if su == nil {
		return "unknown", nil
	}
	var worker *claudecode.HolderScan
	if su.Worker != nil {
		worker = su.Worker.Holders
	}
	if worker == nil && su.Holders == nil {
		return "unknown", nil
	}
	ctx, cancel := context.WithTimeout(ctx, claudecode.DefaultScanBound+time.Second)
	defer cancel()
	own := e.ownPIDs()
	seen := map[int]bool{}
	if worker != nil {
		if dir == "" {
			return "unknown", nil
		}
		pids, err := worker.HolderPIDs(ctx, dir, own)
		if err != nil {
			return "unknown", nil
		}
		for _, p := range pids {
			seen[p] = true
		}
	}
	if su.Holders != nil {
		pids, err := su.Holders.Holders(ctx, uuid, own)
		if err != nil {
			return "unknown", nil
		}
		for _, p := range pids {
			seen[p] = true
		}
	}
	if len(seen) == 0 {
		return "none", nil
	}
	out := make([]int, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Ints(out)
	if len(out) > claudecode.MaxHolderPIDs {
		out = out[:claudecode.MaxHolderPIDs]
	}
	return "found", out
}

// holderRefusal is the SESSION_BUSY of a start refused by the single-writer check. The reason is a closed word; the message carries the process
// count only, never a pid, a path or a command line.
func holderRefusal(reason, text string) *execution.Error {
	return &execution.Error{Code: "SESSION_BUSY", Reason: reason, Retryable: true, Message: reason + ": " + text}
}

// singleWriter is the check before every worker start (ADR-035 section 4): the process scan, then the quiet transcript. Either refusal is a
// retryable SESSION_BUSY; a scan that cannot finish refuses (fail closed); an unavailable one is FORBIDDEN (the worker profile is Linux-only).
func (e *Executor) singleWriter(r *run, dir string) error {
	w := e.cfg.SingleUser.Worker
	if w.Holders == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), claudecode.DefaultScanBound+time.Second)
	defer cancel()
	n, err := w.Holders.Holders(ctx, dir, e.ownPIDs())
	switch {
	case errors.Is(err, claudecode.ErrScanUnavailable):
		return execution.Fail("FORBIDDEN", "scan_unavailable: the single-writer process scan is not available here, so the worker profile does not run")
	case err != nil:
		return holderRefusal("scan_incomplete", "the process scan did not finish within its bound; retry")
	case n > 0:
		return holderRefusal("interactive_holder", fmt.Sprintf("an interactive claude (%d process(es)) holds this session or a directory around it; close it and retry", n))
	}
	fsys := w.TranscriptFS
	if fsys == nil {
		fsys = claudecode.OSFS{}
	}
	e.mu.Lock()
	last := e.lastEnd[r.session]
	e.mu.Unlock()
	if terr := claudecode.TranscriptQuiet(fsys, r.transcript, last, e.cfg.Now(), w.QuietWindow); terr != nil {
		if errors.Is(terr, claudecode.ErrTranscriptActive) {
			return holderRefusal("transcript_active", "the transcript was written in the last "+w.QuietWindow.String()+" by something other than this Bridge; retry later")
		}
		return holderRefusal("transcript_active", "the transcript cannot be inspected, so it cannot be shown quiet; retry")
	}
	return nil
}

// LoginEnds is the record of the logins that ended (nil when none is configured): the pages that say it read it.
func (e *Executor) LoginEnds() *claudecode.LoginEnds { return e.cfg.LoginEnds }
