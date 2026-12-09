package claudewire

import (
	"context"
	"errors"
	"fmt"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/execution"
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

	// Test seams; zero values take the production defaults.
	FS      claudecode.FS
	Tree    claudecode.TreeFS
	Spawner runner.Spawner
	Runner  runner.Config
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
	rc.Wrapper, rc.FS = cfg.Command, fsys
	rc.Env = claudecode.EnvConfig{Home: cfg.Home, Lang: orDefault(cfg.Lang, "C.UTF-8")}
	rc.Model, rc.AllowedModels, rc.MaxTurns, rc.MaxBudgetUSD = cfg.Model, cfg.AllowedModels, cfg.MaxTurns, cfg.MaxBudgetUSD
	rc.AllowedVersions, rc.Tools = versions, tools
	h := &Harness{}
	rc.SingleUser = &claudecode.SingleUserRuntime{Home: cfg.Home, UID: cfg.ServiceUID, Deny: cfg.Deny, Resolve: disc.Resolve, Exists: disc.Exists, Tree: tree,
		RootCheck: h.CheckRoot}
	rc.Locks, rc.History = locks, store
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
	a, err := h.disc.Resolve(ctx, uuid)
	if err != nil {
		return claudecode.Session{}, err
	}
	return claudecode.Session{ID: a.ID, Root: a.Dir, Admitted: &a}, nil
}

// ListByRoot lists the sessions the names-only resolution admits (one budget for the whole call).
func (h *Harness) ListByRoot(ctx context.Context) ([]claudecode.Session, error) {
	if h == nil || h.disc == nil {
		return nil, nil
	}
	list, err := h.disc.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]claudecode.Session, 0, len(list))
	for _, a := range list {
		out = append(out, claudecode.Session{ID: a.ID, Root: a.Dir})
	}
	return out, nil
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
