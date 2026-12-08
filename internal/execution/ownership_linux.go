//go:build linux

package execution

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/nevzatcirak/cirak/internal/security"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// Ownership holds host-local advisory locks for the entire writer lifetime.
// All writers must use the same directory/inodes; native clients do not participate.
// Never unlink a lock file: replacing its inode defeats exclusion.
type Ownership struct{ files []*os.File }

// openLockDir opens the shared writer lock directory and checks it is private and owned by the service user.
func openLockDir(directory string) (int, error) {
	if !filepath.IsAbs(directory) {
		return -1, fmt.Errorf("absolute shared writer lock directory and sessions required")
	}
	// R950-FIX-3 (A #966 finding 1): the string that is checked is the string that is opened. An unclean path (a "..", ".", "//" or trailing "/") is
	// refused: cleaning it would check a lexical path while the kernel resolves a link before the "..".
	if filepath.Clean(directory) != directory {
		return -1, fmt.Errorf("writer lock directory must be an absolute, clean path")
	}
	// ADR-032 S1: every component from the root down, not only the leaf (a group member could rename an ancestor). The start refuses
	// with the components named and the doctor --fix command; it never changes a mode itself.
	switch issues, _, err := security.CheckPrivateChain(directory, os.Geteuid(), security.ChainOptions{}); {
	case err != nil: // fail closed (R950-FIX-1, A F5): an unchecked chain is never a pass
		return -1, fmt.Errorf("writer lock directory: %w", err)
	case len(issues) > 0:
		return -1, fmt.Errorf("writer lock directory: %w", &security.ChainError{Issues: issues})
	}
	fd, err := syscall.Open(directory, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, fmt.Errorf("open writer lock directory: %w", err)
	}
	var st syscall.Stat_t
	if err = syscall.Fstat(fd, &st); err != nil {
		syscall.Close(fd)
		return -1, err
	}
	if st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 {
		syscall.Close(fd)
		return -1, fmt.Errorf("writer lock directory must be private and owned by service user")
	}
	return fd, nil
}

// lockSession opens (creating, never unlinking) the lock file of one session under the directory descriptor and
// takes its exclusive non-blocking flock. The returned file keeps the lock until it is closed.
func lockSession(fd int, session string) (*os.File, error) {
	name := fmt.Sprintf("%x.lock", sha256.Sum256([]byte(session)))
	f, err := syscall.Openat(fd, name, syscall.O_RDWR|syscall.O_CREAT|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, fmt.Errorf("open writer session lock: %w", err)
	}
	file := os.NewFile(uintptr(f), name)
	var st syscall.Stat_t
	if err = syscall.Fstat(f, &st); err != nil {
		file.Close()
		return nil, err
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Uid != uint32(os.Geteuid()) || st.Mode&0077 != 0 || st.Nlink != 1 {
		file.Close()
		return nil, fmt.Errorf("writer lock must be a private owned regular file")
	}
	if err = syscall.Flock(f, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, fmt.Errorf("writer ownership unavailable: %w", err)
	}
	return file, nil
}

func AcquireOwnership(directory string, sessions []string) (*Ownership, error) {
	if len(sessions) == 0 {
		return nil, fmt.Errorf("absolute shared writer lock directory and sessions required")
	}
	fd, err := openLockDir(directory)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)
	owner := &Ownership{}
	seen := map[string]bool{}
	for _, session := range sessions {
		if seen[session] {
			continue
		}
		seen[session] = true
		file, err := lockSession(fd, session)
		if err != nil {
			owner.Close()
			return nil, err
		}
		owner.files = append(owner.files, file)
	}
	return owner, nil
}

// SessionLocks is the writer ownership of a Bridge that has NO explicit session list (ADR-029 A1, root
// admission): the sessions are not known at start, so each session's lock is taken the first time this writer
// mutates it and then held for the writer's lifetime. It uses the same directory, the same hashed file names and
// the same flock as AcquireOwnership, so a root-admission writer and an explicit-list writer exclude each other
// per session, in either order. The lock of a session is never released before Close.
type SessionLocks struct {
	mu   sync.Mutex
	dir  int
	held map[string]*os.File
	done bool
}

// OpenSessionLocks checks the shared lock directory (private, owned by the service user) and keeps it open.
func OpenSessionLocks(directory string) (*SessionLocks, error) {
	fd, err := openLockDir(directory)
	if err != nil {
		return nil, err
	}
	return &SessionLocks{dir: fd, held: map[string]*os.File{}}, nil
}

// Acquire takes the lock of one OpenCode session, or confirms this writer already owns it. A Claude Code
// session is refused (its adapter owns its locks) and so is an empty ID.
func (l *SessionLocks) Acquire(session string) error {
	if session == "" || strings.HasPrefix(session, "claudecode:") {
		return errors.New("writer lock: not an OpenCode session ID")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done {
		return errors.New("writer locks are closed")
	}
	if _, ok := l.held[session]; ok {
		return nil
	}
	file, err := lockSession(l.dir, session)
	if err != nil {
		return err
	}
	l.held[session] = file
	return nil
}

// AcquireClaude is Acquire for a Claude Code session (ADR-021 A1 slice S3: the single-writer lock of a root-admitted
// claudecode: session is taken at its first send_prompt). The ID must be the canonical claudecode:<lower-case uuid>; the
// lock uses the same directory, hashed file names and flock as AcquireOwnership, so an explicit-list writer excludes it.
func (l *SessionLocks) AcquireClaude(session string) error {
	rest, ok := strings.CutPrefix(session, "claudecode:")
	if !ok || len(rest) != 36 {
		return errors.New("writer lock: not a Claude Code session ID")
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return errors.New("writer lock: not a Claude Code session ID")
			}
		case !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f'):
			return errors.New("writer lock: not a Claude Code session ID")
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done {
		return errors.New("writer locks are closed")
	}
	if _, ok := l.held[session]; ok {
		return nil
	}
	file, err := lockSession(l.dir, session)
	if err != nil {
		return err
	}
	l.held[session] = file
	return nil
}

// Close releases every lock. It is safe to call more than once.
func (l *SessionLocks) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.done {
		return
	}
	l.done = true
	for _, f := range l.held {
		_ = f.Close()
	}
	l.held = nil
	syscall.Close(l.dir)
}

func (o *Ownership) Close() {
	for _, f := range o.files {
		_ = f.Close()
	}
	o.files = nil
}
