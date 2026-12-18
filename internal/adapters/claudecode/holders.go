package claudecode

// ADR-035 slice S3 (D61 Q4): the single writer. Two processes on one transcript lose messages (E4), and ADR-010's guard binds only the Bridge's own
// runs, so before every worker start and every 30 s during a worker run the Bridge scans its own uid's processes for an interactive `claude` that
// could be writing the session, and checks that the transcript is quiet. This file is the pure part: the scan over a ProcFS, the directory relation
// and the quiet-transcript rule; the real /proc reader (OSProcFS) lives in internal/claudewire, because this package makes no OS call. The Bridge reads exe, cwd and, for the Node launcher only, cmdline. It NEVER reads environ (secrets, ADR-021 A1
// 2.2): ProcFS has no method for it, and the production reader is tested with a recorded-open sentinel.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Scan and transcript outcomes. The runner maps them onto SESSION_BUSY (retryable) or, when the scan cannot exist, FORBIDDEN.
var (
	// ErrScanIncomplete: the scan hit its bound (the pid count or the time), so it cannot say there is no holder. It refuses (fail closed).
	ErrScanIncomplete = errors.New("claudecode: the process scan did not complete within its bound")
	// ErrScanUnavailable: there is no process list (not Linux, or /proc unreadable). The worker profile is Linux-only.
	ErrScanUnavailable = errors.New("claudecode: the process scan is unavailable on this platform")
	// ErrTranscriptActive: the admitted transcript was written after the end of the Bridge's last run and within the quiet window.
	ErrTranscriptActive = errors.New("claudecode: the transcript was written recently by something else")
)

const (
	// DefaultScanBound and DefaultScanMaxPIDs bound one scan (ADR-035 section 4: 2 s).
	DefaultScanBound   = 2 * time.Second
	DefaultScanMaxPIDs = 32768
)

// ProcFS is the read surface of the scan. There is deliberately no method for environ.
type ProcFS interface {
	PIDs() ([]int, error)
	Owner(pid int) (uint32, error)
	Exe(pid int) (string, error)
	Cwd(pid int) (string, error)
	Cmdline(pid int) ([]string, error)
	// Comm is the short process name (/proc/<pid>/comm, at most 15 bytes, world-readable even for a non-dumpable process). D82: it classifies a same-uid
	// process whose exe, cwd or command line cannot be read.
	Comm(pid int) (string, error)
}

// HolderScan is the single-writer process scan of one Bridge.
type HolderScan struct {
	FS ProcFS
	// UID is the Bridge's uid: only its own processes are candidates (the transcript is in its home).
	UID uint32
	// Families are the directories of every installed Claude Code binary (the directory family of harness.claude.command and of each installed
	// version), not only the pin: a tmux worker may run another version (ADR-035 section 4).
	Families []string
	MaxPIDs  int
	Bound    time.Duration
	Now      func() time.Time
}

// Holders counts the processes that could hold the session directory d: a candidate is a same-uid process whose exe is an installed claude (or node
// running one's entry point) and whose cwd is d, below d or an ancestor of d. own holds the Bridge's own children, which never count. A candidate
// that cannot be read is classified by its comm (D82): it counts only when comm is claude, node, a version-shaped name (digits and dots, as the installed
// binaries are named) or cannot be read either; "(sd-pam)", bash or systemd are not candidates. One that vanished mid-scan does not count. A scan that cannot finish returns ErrScanIncomplete and a
// missing process list ErrScanUnavailable, never a count.
func (s HolderScan) Holders(ctx context.Context, d string, own map[int]bool) (int, error) {
	pids, err := s.HolderPIDs(ctx, d, own)
	return len(pids), err
}

// HolderPIDs is Holders naming the processes: the sorted pids of every candidate it counts (an unreadable candidate included), so that a console can
// show which process holds the session (D74). The count of Holders is its length.
func (s HolderScan) HolderPIDs(ctx context.Context, d string, own map[int]bool) ([]int, error) {
	if s.FS == nil {
		return nil, ErrScanUnavailable
	}
	bound := s.Bound
	if bound <= 0 {
		bound = DefaultScanBound
	}
	maxPIDs := s.MaxPIDs
	if maxPIDs <= 0 {
		maxPIDs = DefaultScanMaxPIDs
	}
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	pids, err := s.FS.PIDs()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrScanUnavailable, err)
	}
	if len(pids) > maxPIDs {
		return nil, ErrScanIncomplete
	}
	var found []int
	for _, pid := range pids {
		if ctx.Err() != nil {
			return nil, ErrScanIncomplete
		}
		if own[pid] {
			continue
		}
		uid, err := s.FS.Owner(pid)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			found = append(found, pid) // an owner that cannot be read is a possible holder (D82: the owner rule is unchanged)
			continue
		case uid != s.UID:
			continue
		}
		exe, err := s.FS.Exe(pid)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			if s.unreadableCounts(pid) {
				found = append(found, pid)
			}
			continue
		}
		match, unreadable := s.isClaude(pid, exe)
		if !match && !unreadable {
			continue
		}
		if unreadable && !s.unreadableCounts(pid) {
			continue // a node whose command line cannot be read, by comm not a claude (or vanished)
		}
		cwd, err := s.FS.Cwd(pid)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			if s.unreadableCounts(pid) {
				found = append(found, pid)
			}
			continue
		}
		if CwdRelated(cwd, d) {
			found = append(found, pid)
		}
	}
	sort.Ints(found)
	return found, nil
}

// versionComm is the comm of an installed Claude Code binary named by its version (digits and dots).
var versionComm = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+$`)

// unreadableCounts is the D82 rule for a same-uid process that one of exe, cwd or the node command line could not be read: it counts when its comm is
// claude, node or version-shaped, or when comm cannot be read either; it does not count when comm names anything else, or when the process vanished
// (fs.ErrNotExist). The comm read is at most 15 bytes; environ is never read.
func (s HolderScan) unreadableCounts(pid int) bool {
	comm, err := s.FS.Comm(pid)
	if errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	comm = strings.TrimSpace(comm)
	return comm == "claude" || comm == "node" || versionComm.MatchString(comm)
}

// isClaude reports whether the process runs an installed Claude Code: its exe lies in a family directory, or it is node with a command-line element
// that does. unreadable is true for a node process whose command line cannot be read (it might be claude). The command line is read for node only.
func (s HolderScan) isClaude(pid int, exe string) (match, unreadable bool) {
	exe = trimDeleted(exe)
	if underAny(exe, s.Families) {
		return true, false
	}
	if path.Base(exe) != "node" {
		return false, false
	}
	args, err := s.FS.Cmdline(pid)
	if errors.Is(err, fs.ErrNotExist) {
		return false, false // vanished
	}
	if err != nil {
		return false, true
	}
	for _, a := range args {
		if path.IsAbs(a) && underAny(path.Clean(a), s.Families) {
			return true, false
		}
	}
	return false, false
}

// trimDeleted drops the kernel's spelling of a binary replaced by an update ("<path> (deleted)").
func trimDeleted(exe string) string { return strings.TrimSuffix(exe, " (deleted)") }

func underAny(p string, families []string) bool {
	for _, f := range families {
		if f != "" && strings.HasPrefix(p, strings.TrimSuffix(f, "/")+"/") {
			return true
		}
	}
	return false
}

// CwdRelated reports whether a process working directory can write a session of d: it is d, below d, or an ancestor of d (an interactive claude in
// the worker root or the lifecycle root can resume a session of d with --resume, and from outside Cirak cannot tell which it holds). A string
// prefix is never enough: /srv/w/wa/repo2 is not below /srv/w/wa/repo.
func CwdRelated(cwd, d string) bool {
	if !path.IsAbs(cwd) || !path.IsAbs(d) {
		return false
	}
	cwd, d = path.Clean(cwd), path.Clean(d)
	return cwd == d || strings.HasPrefix(cwd, strings.TrimSuffix(d, "/")+"/") || cwd == "/" || strings.HasPrefix(d, strings.TrimSuffix(cwd, "/")+"/")
}

// TranscriptQuiet is the quiet-transcript rule (ADR-035 section 4): the transcript's mtime later than the end of the Bridge's last run on the
// session AND within window of now means something else is writing (ErrTranscriptActive). lastEnd is the zero time when the Bridge has no last
// run (a restart): any write in the window then counts. A transcript that cannot be inspected, or has no mtime, cannot be proved quiet and refuses.
func TranscriptQuiet(fsys FS, transcript string, lastEnd, now time.Time, window time.Duration) error {
	info, err := fsys.Lstat(transcript)
	if err != nil {
		return fmt.Errorf("claudecode: the transcript cannot be inspected: %w", err)
	}
	m := info.MTime
	if m.IsZero() {
		return errors.New("claudecode: the transcript has no modification time")
	}
	if (lastEnd.IsZero() || m.After(lastEnd)) && now.Sub(m) < window {
		return ErrTranscriptActive
	}
	return nil
}
