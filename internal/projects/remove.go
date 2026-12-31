package projects

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// PROJECT-REMOVE (D219 (8), D230): take a project off the list. A repository that was deleted at GitHub still stands in the list; this takes it off, from the console, by the owner. What goes: the
// entry (and with it its limits and steps), its publishing records, and the Bridge's own clone. What is decided first: a project that still has a workspace or an agent is refused, with their names;
// archiving them is the way of AGENT-ARCHIVE. What stays: the branch and the pull requests at GitHub, and the archives, among them the new one: before anything goes, the clone is archived (a verified
// bundle of every ref, the diff and the untracked files, archive.go), and the clone is then always removed. Without that archive (not set up, over its bound, not readable) nothing is removed.

const (
	ReasonProjectUnknown  = "project_unknown"
	ReasonWorkspacesExist = "workspaces_exist"
	ReasonProjectBusy     = "project_busy"
	// the archive that comes first: when one of these is said, nothing was removed
	ReasonArchiveUnavailable = "archive_unavailable" // no archive directory is set up, or no writer of archives
	ReasonArchiveTooBig      = "archive_too_big"
	ReasonNestedRepository   = "nested_repository" // a repository inside the clone (untracked, or a checked-out submodule): neither the bundle nor the archive holds it, so it is named and nothing is removed
	ReasonArchiveFailed      = "archive_failed"    // not a plain clone, git failed, the archive could not be written or read back
	// what is said of the clone once the entry is gone
	CloneKeptFailed = "clone_kept_failed" // it was archived and could not be removed
	maxRemoveNames  = 20
)

// RemoveResult is what a removal says. Names are the workspaces and agents that refused it. CloneKept is "" when the clone is gone or never was there, else CloneKeptFailed. Archive is the stamp of the
// archive that was made ("" when there was no clone to archive).
type RemoveResult struct {
	CloneKept string
	Archive   string
	Names     []string
	Nested    []string // the repositories inside the clone that stopped the removal (ReasonNestedRepository), at most maxRemoveNames
	// KeyRemoved: a key of the project's own went with it (PROJECT-KEY, D211).
	KeyRemoved bool
}

// Remover removes projects. InUse names (with an error when they cannot be read) what the project still has (workspaces and agents); nil means nothing is known to be in use. Forget is called once the entry is gone (the project's other
// records); it may be nil.
type Remover struct {
	cfg    *Config
	reg    *Registry
	run    Runner
	InUse  func(ctx context.Context, name string) ([]string, error)
	Forget func(name string)
	// ForgetKey removes the project's own publishing key and its record once the entry is gone and says whether there was one (PROJECT-KEY, D211); it may be nil.
	ForgetKey func(name string) bool
	// Archive writes the archive of the clone (D230); nil: a project with a clone cannot be removed.
	Archive Archiver
	mu      sync.Mutex
	busy    map[string]bool
}

// ForgetOwnKey is ForgetKey for the register route (a key an earlier project of the name left); false when none is wired.
func (m *Remover) ForgetOwnKey(name string) bool {
	return m != nil && m.ForgetKey != nil && m.ForgetKey(name)
}

// NewRemover builds a Remover.
func NewRemover(cfg *Config, reg *Registry, run Runner) *Remover {
	return &Remover{cfg: cfg, reg: reg, run: run, busy: map[string]bool{}}
}

// cloneGitArgv is a read of the clone's state through Cirak's own git directory (gitDir, see mirrorGitDir): no hook, no fsmonitor, no attributes file, no optional lock, the work tree named,
// nothing printed but what is asked. The clone's own configuration is not read.
func cloneGitArgv(gitDir, workTree string, args ...string) []string {
	return append([]string{"git", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.attributesFile=/dev/null", "-c", "core.untrackedCache=false", "-c", "gc.auto=0", "-c", "maintenance.auto=false",
		"--git-dir=" + gitDir, "--work-tree=" + workTree}, args...)
}

// emptyFolder says dir is a folder with no entry in it.
func emptyFolder(dir string) bool {
	f, err := os.Open(dir)
	if err != nil {
		return false
	}
	defer f.Close()
	names, err := f.Readdirnames(1)
	return err == io.EOF && len(names) == 0
}

// lookForWorkspaces refuses while the project has a workspace or an agent, and when that cannot be read (nothing is removed on a guess).
func (m *Remover) lookForWorkspaces(ctx context.Context, name string) (RemoveResult, *Error) {
	if m.InUse == nil {
		return RemoveResult{}, nil
	}
	names, uerr := m.InUse(ctx, name)
	if uerr != nil {
		return RemoveResult{}, fail("INTERNAL", "workspaces_unread", "the workspaces of the project could not be read")
	}
	if len(names) > 0 {
		if len(names) > maxRemoveNames {
			names = names[:maxRemoveNames]
		}
		return RemoveResult{Names: names}, fail("CONFLICT", ReasonWorkspacesExist, "the project still has workspaces or agents: archive or remove them first")
	}
	return RemoveResult{}, nil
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
	// From the first look the project is marked as being removed (persisted, so a restart in the middle keeps it): no workspace, agent, fetch or clone of it starts meanwhile. Any refusal
	// below gives the state back; a mark a restart left is resumed.
	prev, removed := e.State, false
	if prev != StateRemoving {
		if err := m.reg.SetState(name, prev, StateRemoving); err != nil {
			return RemoveResult{}, fail("INTERNAL", "store", "the Bridge could not write its state")
		}
		defer func() {
			if !removed {
				_ = m.reg.SetState(name, StateRemoving, prev)
			}
		}()
	}
	if res, ferr := m.lookForWorkspaces(ctx, name); ferr != nil {
		return res, ferr
	}
	if !m.reg.Writable() { // a reader changes nothing, so it archives nothing either
		return RemoveResult{}, fail("INTERNAL", "store", "the Bridge could not write its state")
	}
	// the clone is archived before the entry goes: without the archive, nothing is removed
	dest := filepath.Join(m.cfg.CloneRoot, name)
	present, stamp := false, ""
	if fi, err := os.Lstat(dest); err == nil {
		present = true
		switch {
		case !fi.IsDir(): // a link or a file is not a clone: never followed, never removed
			return RemoveResult{}, fail("CONFLICT", ReasonArchiveFailed, "the project's folder is not a clone: nothing was removed")
		case emptyFolder(dest): // a folder with nothing in it (what a clone that never started leaves) holds nothing to keep: it goes without an archive (#2829 P2-2)
			goto last
		case m.Archive == nil:
			return RemoveResult{}, fail("FORBIDDEN", ReasonArchiveUnavailable, "there is nowhere to archive the clone: nothing was removed")
		}
		if nested := m.nestedRepositories(ctx, dest); len(nested) > 0 {
			return RemoveResult{Nested: nested}, fail("CONFLICT", ReasonNestedRepository, "the clone holds a repository inside it, which an archive does not keep: nothing was removed")
		}
		var aerr error
		if stamp, aerr = m.Archive(ctx, name, m.produceArchive(ctx, dest), m.verifyBundle); aerr != nil {
			if errors.Is(aerr, ErrArchiveOverBound) {
				return RemoveResult{}, fail("CONFLICT", ReasonArchiveTooBig, "the clone is too big to archive: nothing was removed")
			}
			return RemoveResult{}, fail("INTERNAL", ReasonArchiveFailed, "the clone could not be archived: nothing was removed")
		}
	}
last:
	// the last look: a workspace made while the archive ran (or since the first look) is there now
	if res, ferr := m.lookForWorkspaces(ctx, name); ferr != nil {
		return res, ferr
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
	removed = true
	if m.Forget != nil {
		m.Forget(name)
	}
	keyRemoved := m.ForgetKey != nil && m.ForgetKey(name)
	kept := ""
	if present {
		root, err := os.OpenRoot(m.cfg.CloneRoot)
		if err == nil {
			err = root.RemoveAll(name) // the root never leaves clone_root and never follows a link out of it
			root.Close()
		}
		if err != nil {
			kept = CloneKeptFailed
		}
	}
	return RemoveResult{CloneKept: kept, Archive: stamp, KeyRemoved: keyRemoved}, nil
}
