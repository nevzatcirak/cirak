package projects

import (
	"context"
	"errors"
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
	ReasonArchiveFailed      = "archive_failed" // not a plain clone, git failed, the archive could not be written or read back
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
}

// Remover removes projects. InUse names (with an error when they cannot be read) what the project still has (workspaces and agents); nil means nothing is known to be in use. Forget is called once the entry is gone (the project's other
// records); it may be nil.
type Remover struct {
	cfg    *Config
	reg    *Registry
	run    Runner
	InUse  func(ctx context.Context, name string) ([]string, error)
	Forget func(name string)
	// Archive writes the archive of the clone (D230); nil: a project with a clone cannot be removed.
	Archive Archiver
	mu      sync.Mutex
	busy    map[string]bool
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
		case m.Archive == nil:
			return RemoveResult{}, fail("FORBIDDEN", ReasonArchiveUnavailable, "there is nowhere to archive the clone: nothing was removed")
		}
		var aerr error
		if stamp, aerr = m.Archive(ctx, name, m.produceArchive(ctx, dest), m.verifyBundle); aerr != nil {
			if errors.Is(aerr, ErrArchiveOverBound) {
				return RemoveResult{}, fail("CONFLICT", ReasonArchiveTooBig, "the clone is too big to archive: nothing was removed")
			}
			return RemoveResult{}, fail("INTERNAL", ReasonArchiveFailed, "the clone could not be archived: nothing was removed")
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
	return RemoveResult{CloneKept: kept, Archive: stamp}, nil
}
