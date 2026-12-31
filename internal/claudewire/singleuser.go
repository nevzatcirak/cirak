package claudewire

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/steps"
)

// SingleUserConfig is everything OpenSingleUser needs (ADR-021 A1, slice S3): the caller's own claude binary, the caller's
// real HOME, the allowed roots and the resolved deny list. There is no session allowlist file and no wrapper: sessions are
// admitted by root, per call, by the names-only resolution.
type SingleUserConfig struct {
	Command    string   // the caller's claude binary (absolute path)
	Versions   string   // CIRAK_CLAUDE_VERSIONS (the pin, exact versions only)
	HistoryDir string   // CIRAK_CLAUDE_HISTORY_DIR
	LockDir    string   // CIRAK_WRITER_LOCK_DIR (shared with the OpenCode writer)
	Home       string   // the caller's real HOME
	Lang       string   // child LANG; default C.UTF-8
	Model      string   // may be empty (D44 Q3: then no --model is rendered)
	MaxTurns   int      //
	Deny       []string // the resolved protected paths (cmd/cirak claudeDenyList)
	Roots      []string // the canonical allowed roots (acl.roots)

	AllowedModels []string
	MaxBudgetUSD  string
	ServiceUID    uint32

	// CommandDirs are the holder families of the claude command (D93 item 3: the resolved binary's own directory or package directory and the
	// command path as written, never a general bin directory): the D74 session-id scan matches only a process that runs a binary at or below one of
	// them. Empty leaves that scan unavailable (the console then reads "unknown").
	CommandDirs []string
	// Proc is the process table of the D74 scan (test seam; nil reads the real /proc).
	Proc claudecode.ProcFS

	// Worker is the ADR-035 worker profile (harness.claude.worker_roots); nil keeps every session read-only.
	Worker *WorkerConfig

	// Test seams; zero values take the production defaults.
	FS      claudecode.FS
	Tree    claudecode.TreeFS
	Spawner runner.Spawner
	Runner  runner.Config
}

// WorkerConfig is the resolved worker profile configuration (ADR-035 3.1, 3.4, 3.6).
type WorkerConfig struct {
	Roots       []string // harness.claude.worker_roots, canonical
	Lifecycle   string   // the lifecycle root that holds every worker root as a direct child
	Egress      []string // harness.claude.worker_egress
	ConfigBase  string   // the parent of every worker's CLAUDE_CONFIG_DIR (Q7 a)
	RecordDir   string   // the creation record directory (Q9)
	OpenCode    []string // the recorded OpenCode layout
	CommandDirs []string // the directories of the claude command and its installed versions (persistence targets P)
	// HolderFamilies are the ADR-035 section 4 holder-scan families (D93 item 3: never a general bin directory); nil falls back to CommandDirs.
	HolderFamilies []string
	Toolchain      []string
	// D81: harness.claude.worker_account_extensions, harness.claude.worker_mcp_deny and the directory of the approved-extension files.
	AccountExtensions bool
	MCPDeny           []string
	ExtensionsDir     string

	MaxTurns     int
	RunMax       time.Duration
	MaxBudgetUSD string
	MinFree      uint64

	// Test seams; nil takes the production value. Proc is the process table of the single-writer scan (ADR-035 S3).
	Proc      claudecode.ProcFS
	Host      claudecode.WorkerHost
	SandboxFS claudecode.FS
	RecordFS  claudecode.FS
}

// workerRuntime builds the runner's worker configuration and one discovery per worker root over that worker's
// CLAUDE_CONFIG_DIR.
func workerRuntime(cfg SingleUserConfig, tree claudecode.TreeFS) (*claudecode.WorkerRuntime, map[string]*claudecode.Discovery, error) {
	wc := cfg.Worker
	pol := claudecode.WorkerPolicy{Home: cfg.Home, Deny: cfg.Deny, Roots: wc.Roots, Lifecycle: wc.Lifecycle, Egress: wc.Egress,
		ConfigBase: wc.ConfigBase, OpenCode: wc.OpenCode, CommandDirs: wc.CommandDirs, Toolchain: wc.Toolchain,
		AccountExtensions: wc.AccountExtensions, MCPDeny: wc.MCPDeny, ExtensionsDir: wc.ExtensionsDir}
	if err := pol.Check(); err != nil {
		return nil, nil, fmt.Errorf("claude: worker profile: %w", err)
	}
	discs := map[string]*claudecode.Discovery{}
	for _, r := range wc.Roots {
		w, _ := claudecode.WorkerName(r)
		discs[r] = &claudecode.Discovery{FS: tree, Home: cfg.Home, Roots: []string{r}, ConfigRoot: pol.ConfigDir(w)}
	}
	unknown := func() error { return &claudecode.Refusal{Reason: "not a worker root"} }
	host := wc.Host
	if host == nil {
		host = OSWorkerHost{}
	}
	var exts claudecode.ExtensionStoreAPI
	if wc.AccountExtensions && wc.ExtensionsDir != "" {
		exts = ExtensionStore{Dir: wc.ExtensionsDir, UID: int(cfg.ServiceUID)}
	}
	rt := &claudecode.WorkerRuntime{Extensions: exts, Policy: pol, Host: host, Record: claudecode.WorkerRecord{Dir: wc.RecordDir, UID: cfg.ServiceUID, FS: wc.RecordFS},
		Resolve: func(ctx context.Context, root, uuid string) (claudecode.Admitted, error) {
			if d := discs[root]; d != nil {
				return d.Resolve(ctx, uuid)
			}
			return claudecode.Admitted{}, unknown()
		},
		Exists: func(ctx context.Context, root, uuid string) (bool, error) {
			if d := discs[root]; d != nil {
				return d.Exists(ctx, uuid)
			}
			return false, unknown()
		},
		MaxTurns: wc.MaxTurns, RunMax: wc.RunMax, MaxBudgetUSD: wc.MaxBudgetUSD, MinFree: wc.MinFree, SandboxFS: wc.SandboxFS,
		// ADR-035 S3: the single-writer scan over the real /proc (Linux only), for the Bridge's own uid and every installed Claude Code binary.
		Holders: &claudecode.HolderScan{FS: procFS(wc), UID: cfg.ServiceUID, Families: holderFamilies(wc)}}
	return rt, discs, nil
}

// OpenSingleUser builds the adapter in the single-user mode. On any error nothing stays open.
func OpenSingleUser(cfg SingleUserConfig) (*Harness, error) {
	versions, err := claudecode.ParseVersions(cfg.Versions)
	if err != nil {
		return nil, fmt.Errorf("claude: %w", err)
	}
	tools := []string{"Read", "Glob", "Grep"}
	if _, err := claudecode.ScrubEnv(nil, claudecode.EnvConfig{Home: cfg.Home, Lang: orDefault(cfg.Lang, "C.UTF-8"), SingleUser: true}); err != nil {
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
	}
	if cfg.Model != "" && !claudecode.ValidModelName(cfg.Model) {
		return nil, errors.New("claude: harness.claude.model is not a valid model name")
	}
	if len(cfg.Roots) == 0 {
		return nil, errors.New("claude: the single-user root admission needs at least one allowed root")
	}
	if cfg.LockDir == "" {
		return nil, errors.New("claude: the writer lock directory is required")
	}
	fsys := cfg.FS
	if fsys == nil {
		fsys = claudecode.OSFS{}
	}
	tree := cfg.Tree
	if tree == nil {
		tree = claudecode.OSTree{}
	}
	store, err := claudecode.OpenStore(cfg.HistoryDir, claudecode.DefaultStoreConfig())
	if err != nil {
		return nil, fmt.Errorf("claude: history store: %w", err)
	}
	locks, err := runner.NewLazyLocks(cfg.LockDir)
	if err != nil {
		_ = store.Close()
		return nil, fmt.Errorf("claude: writer locks: %w", err)
	}
	disc := &claudecode.Discovery{FS: tree, Home: cfg.Home, Roots: cfg.Roots}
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
	h := &Harness{}
	rc.SingleUser = &claudecode.SingleUserRuntime{Home: cfg.Home, UID: cfg.ServiceUID, Deny: cfg.Deny, Resolve: h.resolveAll, Exists: h.existsAll, Tree: tree,
		RootCheck: h.CheckRoot}
	// D74: the session-id single-writer scan of the console's attach question, over the real /proc (Linux only), for the Bridge's own uid.
	proc := cfg.Proc
	if proc == nil {
		proc = OSProcFS{}
	}
	rc.SingleUser.Holders = &claudecode.SessionScan{FS: proc, UID: cfg.ServiceUID, Families: cfg.CommandDirs}
	if cfg.Worker != nil {
		wrt, discs, err := workerRuntime(cfg, tree)
		if err != nil {
			locks.Close()
			_ = store.Close()
			return nil, err
		}
		rc.SingleUser.Worker = wrt
		h.workers, h.record = discs, wrt.Record
	}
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
	h.ex, h.store, h.locks, h.disc = ex, store, locks, disc
	h.uid, h.tree, h.home, h.su = cfg.ServiceUID, tree, cfg.Home, rc.SingleUser
	return h, nil
}

// RootCheckFunc is the Policy's workspace identity check (security.Policy.AllowsContext).
type RootCheckFunc func(ctx context.Context, session, dir string) (bool, error)

// CheckRoot is the identity check the runner applies to a root-admitted start: the installed Policy check, or a DENIAL while
// none is installed (default-deny: nothing starts before main has wired the Policy in).
func (h *Harness) CheckRoot(ctx context.Context, session, dir string) (bool, error) {
	if h == nil {
		return false, nil
	}
	// D101 item 1: a registered workspace's directory is the workspace check's (its record's root plus the relative path); the registry that cannot be read refuses
	if ok, mine, err := h.checkWorkspaceRoot(ctx, session, dir); mine || err != nil {
		return ok && err == nil, err
	}
	if f, _ := h.rootCheck.Load().(RootCheckFunc); f != nil {
		return f(ctx, session, dir)
	}
	return false, nil
}

// SetRootCheck installs the Policy's identity check the runner applies to every root-admitted start.
func (h *Harness) SetRootCheck(f RootCheckFunc) {
	if h != nil {
		h.rootCheck.Store(f) // a typed nil func is a valid value: CheckRoot treats it as "not installed" (default deny)
	}
}

// RootAdmission reports whether this adapter admits sessions by root (the single-user mode).
func (h *Harness) RootAdmission() bool { return h != nil && h.disc != nil }

// AdmitByRoot resolves one claudecode: session by the names-only resolution, on this call only. The returned session's Root
// is the ONE resolved project directory (the child's cwd). It refuses with a claudecode.Refusal (errors.Is
// ErrNotAdmitted) or fails closed with claudecode.ErrBudget.
func (h *Harness) AdmitByRoot(ctx context.Context, id string) (claudecode.Session, error) {
	if h == nil || h.disc == nil {
		return claudecode.Session{}, claudecode.ErrNotAdmitted
	}
	uuid, err := claudecode.ParseSessionID(id)
	if err != nil {
		return claudecode.Session{}, claudecode.ErrNotAdmitted
	}
	a, err := h.resolveAll(ctx, uuid)
	if errors.Is(err, claudecode.ErrNotAdmitted) && len(h.workers) > 0 {
		a, err = h.admitWorker(ctx, uuid)
	}
	if err != nil {
		return claudecode.Session{}, err
	}
	return claudecode.Session{ID: a.ID, Root: a.Dir, Admitted: &a}, nil
}

// admitWorker admits a session the Bridge created under a worker root (ADR-035 Q7 a, Q9): its transcript lies in exactly
// one worker's CLAUDE_CONFIG_DIR, and the creation record holds its uuid. Anything else is not admitted.
func (h *Harness) admitWorker(ctx context.Context, uuid string) (claudecode.Admitted, error) {
	var hit *claudecode.Admitted
	for _, d := range h.workers {
		a, err := d.Resolve(ctx, uuid)
		switch {
		case err == nil:
			if hit != nil {
				return claudecode.Admitted{}, &claudecode.Refusal{Reason: "the session id is present under more than one worker"}
			}
			a := a
			hit = &a
		case errors.Is(err, claudecode.ErrNotAdmitted):
		default:
			return claudecode.Admitted{}, err
		}
	}
	if hit == nil || !h.record.Has(uuid) {
		return claudecode.Admitted{}, &claudecode.Refusal{Reason: "no transcript carries this session id"}
	}
	return *hit, nil
}

// ListByRoot lists the sessions the names-only resolution admits (one budget for the whole call).
func (h *Harness) ListByRoot(ctx context.Context) ([]claudecode.Session, error) {
	out, _, err := h.ListByRootChecked(ctx)
	return out, err
}

// ListByRootChecked is ListByRoot that also says, from the same round, which workspaces it left out and why ("budget", "unreadable", "malformed", "duplicate"; the key is the
// workspace's ID). ListByRoot keeps a failing workspace from stopping the rest, so its answer is no proof that a workspace has no sessions; a caller that acts on "none" (the removal of a
// workspace) asks this and refuses when its own workspace is in the map (WS-DELETE, review #1983 P2-2).
func (h *Harness) ListByRootChecked(ctx context.Context) ([]claudecode.Session, map[string]string, error) {
	if h == nil || h.disc == nil {
		return nil, nil, nil
	}
	list, err := h.disc.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	var problems map[string]string
	if h.workspaceSource() != nil {
		if list, problems, err = h.listWorkspacesRound(ctx, list); err != nil {
			return nil, nil, err
		}
	}
	out := make([]claudecode.Session, 0, len(list))
	for _, a := range list {
		a := a
		out = append(out, claudecode.Session{ID: a.ID, Root: a.Dir, Admitted: &a}) // the chain and the transcript's mtime of the lstat the listing already made (task #1237)
	}
	for _, d := range h.workers {
		wl, err := d.List(ctx)
		if err != nil {
			return nil, nil, err
		}
		for _, a := range wl {
			if h.record.Has(a.UUID) { // Q9: only the sessions the Bridge created under a worker root
				a := a
				out = append(out, claudecode.Session{ID: a.ID, Root: a.Dir, Admitted: &a})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, problems, nil
}

// CreateSession is create_session for claudecode (ADR-035 S1): only in the single-user mode with root admission, where the
// runner draws the uuid, runs the fixed bootstrap child in dir and admits the new session by root. dir is the canonical
// directory the lifecycle grant authorized.
func (h *Harness) CreateSession(ctx context.Context, p claudecode.CreateParams) (claudecode.CreateResult, error) {
	if h == nil || h.disc == nil {
		return claudecode.CreateResult{}, execution.Fail("FORBIDDEN", "claude_two_user: create_session for claudecode needs the single_user mode")
	}
	return h.ex.CreateSession(ctx, p)
}

// CanCreate reports whether create_session for claudecode is configured: the single-user mode with root admission.
func (h *Harness) CanCreate() bool { return h.RootAdmission() }

// procFS is the process table of the single-writer scan: the test seam, else the real /proc reader (which never opens environ).
func procFS(wc *WorkerConfig) claudecode.ProcFS {
	if wc.Proc != nil {
		return wc.Proc
	}
	return OSProcFS{}
}

// holderFamilies are the holder-scan families of a worker configuration: HolderFamilies, or CommandDirs (a superset, never fewer matches) when unset.
func holderFamilies(wc *WorkerConfig) []string {
	if len(wc.HolderFamilies) > 0 {
		return wc.HolderFamilies
	}
	return wc.CommandDirs
}
