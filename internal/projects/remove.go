package projects

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// PROJECT-REMOVE (D219 (8)): take a project off the list. A repository that was deleted at GitHub still stands in the list; this takes it off, from the console, by the owner. What goes: the entry (and
// with it its limits and steps). What is decided first: a project that still has a workspace or an agent is refused, with their names; archiving them is the way of AGENT-ARCHIVE. What stays: the branch
// and the pull requests at GitHub, the archives. The Bridge's own clone goes only when nothing in it is missing from GitHub (no changed or new file, no commit that no remote-tracking ref holds, no stash,
// no tag of its own); otherwise it is said, in a closed word, and it stays. The entry is gone either way.

const (
	ReasonProjectUnknown  = "project_unknown"
	ReasonWorkspacesExist = "workspaces_exist"
	ReasonProjectBusy     = "project_busy"
	// what is said of the clone
	CloneKeptUnsaved = "clone_kept_unsaved" // something in it is not at GitHub
	CloneKeptUnread  = "clone_kept_unread"  // it could not be read (not a plain clone, git could not be started, git failed)
	CloneKeptFailed  = "clone_kept_failed"  // it was clean and could not be removed
	maxRemoveNames   = 20
)

// RemoveResult is what a removal says. Names are the workspaces and agents that refused it. CloneKept is "" when the clone is gone or never was there, else one of the Clone* words.
type RemoveResult struct {
	CloneKept string
	Names     []string
}

// Remover removes projects. InUse names (with an error when they cannot be read) what the project still has (workspaces and agents); nil means nothing is known to be in use. Forget is called once the entry is gone (the project's other
// records); it may be nil.
type Remover struct {
	cfg    *Config
	reg    *Registry
	run    Runner
	InUse  func(ctx context.Context, name string) ([]string, error)
	Forget func(name string)
	mu     sync.Mutex
	busy   map[string]bool
}

// NewRemover builds a Remover.
func NewRemover(cfg *Config, reg *Registry, run Runner) *Remover {
	return &Remover{cfg: cfg, reg: reg, run: run, busy: map[string]bool{}}
}

// cloneGitArgv is a read of the clone's state, element by element: no hook, no fsmonitor, no optional lock, the git directory and the work tree named, nothing printed but what is asked.
func cloneGitArgv(dest string, args ...string) []string {
	return append([]string{"git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false",
		"--git-dir=" + filepath.Join(dest, ".git"), "--work-tree=" + dest}, args...)
}

// cloneState says whether the clone holds anything that is not at GitHub: "" when it holds nothing, else CloneKeptUnsaved or CloneKeptUnread.
func (m *Remover) cloneState(ctx context.Context, dest string) string {
	root, err := os.OpenRoot(dest)
	if err != nil {
		return CloneKeptUnread
	}
	defer root.Close()
	if gi, err := root.Lstat(".git"); err != nil || !gi.IsDir() || gi.Mode()&os.ModeSymlink != 0 {
		return CloneKeptUnread
	}
	home, err := os.MkdirTemp(m.cfg.RegistryDir, gitHomePrefix)
	if err != nil {
		return CloneKeptUnread
	}
	defer os.RemoveAll(home) // Cirak's own temporary directory, created just above
	gitConfig := filepath.Join(home, "gitconfig")
	if os.WriteFile(gitConfig, nil, 0o600) != nil {
		return CloneKeptUnread
	}
	env := append(CloneEnv(home, gitConfig), "GIT_OPTIONAL_LOCKS=0")
	ask := func(args ...string) (bool, bool) { // (something was printed, the answer is good)
		bound := m.cfg.CloneTimeout
		if bound <= 0 || bound > MaxRefreshTime {
			bound = MaxRefreshTime
		}
		cctx, cancel := context.WithTimeout(ctx, bound)
		defer cancel()
		res, err := m.run.Run(cctx, RunSpec{Argv: cloneGitArgv(dest, args...), Env: env, Dir: home, Capture: 1})
		if err != nil || res.ExitCode != 0 {
			return false, false
		}
		return len(res.Out) > 0, true
	}
	// a changed or new file (ignored files are not counted: git is told what the project ignores)
	out, ok := ask("status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none")
	if !ok {
		return CloneKeptUnread
	}
	if out {
		return CloneKeptUnsaved
	}
	// a commit, a tag or a stash that no remote-tracking ref holds
	out, ok = ask("rev-list", "--all", "--not", "--remotes=origin", "-n", "1")
	if !ok {
		return CloneKeptUnread
	}
	if out {
		return CloneKeptUnsaved
	}
	return ""
}

// Remove takes the project off the list. It never starts a clone and never removes a workspace.
func (m *Remover) Remove(ctx context.Context, name string) (RemoveResult, *Error) {
	if ValidName(name) != nil {
		return RemoveResult{}, fail("INVALID_INPUT", ReasonProjectUnknown, "no such project")
	}
	m.mu.Lock()
	if m.busy[name] {
		m.mu.Unlock()
		return RemoveResult{}, fail("CONFLICT", ReasonProjectBusy, "the project is being removed")
	}
	m.busy[name] = true
	m.mu.Unlock()
	defer func() { m.mu.Lock(); delete(m.busy, name); m.mu.Unlock() }()

	e, ok := m.reg.Get(name)
	if !ok {
		return RemoveResult{}, fail("NOT_FOUND", ReasonProjectUnknown, "no such project")
	}
	if e.State == StateCloning {
		return RemoveResult{}, fail("CONFLICT", ReasonProjectBusy, "the project is being cloned")
	}
	if m.InUse != nil {
		names, uerr := m.InUse(ctx, name)
		if uerr != nil { // what the project holds could not be read: nothing is removed on a guess
			return RemoveResult{}, fail("INTERNAL", "workspaces_unread", "the workspaces of the project could not be read")
		}
		if len(names) > 0 {
			if len(names) > maxRemoveNames {
				names = names[:maxRemoveNames]
			}
			return RemoveResult{Names: names}, fail("CONFLICT", ReasonWorkspacesExist, "the project still has workspaces or agents: archive or remove them first")
		}
	}
	// the clone is read before the entry goes: a clone that cannot be read stays
	dest := filepath.Join(m.cfg.CloneRoot, name)
	kept, present := "", false
	if fi, err := os.Lstat(dest); err == nil {
		present = true
		if !fi.IsDir() {
			kept = CloneKeptUnread // a link or a file is not a clone: never followed, never removed
		} else {
			kept = m.cloneState(ctx, dest)
		}
	}
	if err := m.reg.Remove(name); err != nil {
		switch {
		case errors.Is(err, ErrProjectUnknown):
			return RemoveResult{}, fail("NOT_FOUND", ReasonProjectUnknown, "no such project")
		case errors.Is(err, ErrProjectCloning):
			return RemoveResult{}, fail("CONFLICT", ReasonProjectBusy, "the project is being cloned")
		}
		return RemoveResult{}, fail("INTERNAL", "store", "the Bridge could not write its state")
	}
	if m.Forget != nil {
		m.Forget(name)
	}
	if present && kept == "" {
		root, err := os.OpenRoot(m.cfg.CloneRoot)
		if err == nil {
			err = root.RemoveAll(name) // the root never leaves clone_root and never follows a link out of it
			root.Close()
		}
		if err != nil {
			kept = CloneKeptFailed
		}
	}
	return RemoveResult{CloneKept: kept}, nil
}
