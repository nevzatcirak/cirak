package claudecode

// ADR-035 slice S3 (D61 Q4): the single writer. Two processes on one transcript lose messages (E4), and ADR-010's guard binds only the Bridge's own
// runs, so before every worker start and every 30 s during a worker run the Bridge scans its own uid's processes for an interactive `claude` that
// could be writing the session, and checks that the transcript is quiet. This file is the pure part: the scan over a ProcFS, the directory relation
// and the quiet-transcript rule; the real /proc reader (OSProcFS) lives in internal/procfs, because this package makes no OS call. The Bridge reads exe, cwd and, for the Node launcher only, cmdline. It NEVER reads environ (secrets, ADR-021 A1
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
	// PPid is the parent pid (/proc/<pid>/stat, world-readable). D93 item 2: it tells a descendant of the run's own claude.
	PPid(pid int) (int, error)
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
	// NamesSession (D126, the workspace agent): a same-uid process whose command line resumes any session (--resume, -r or --session-id with a uuid, or the --resume=<uuid> form) and whose
	// cwd is related to d counts whatever its binary is, so that a copied or renamed Claude is found. It over-counts (another session's Claude in the same directory): that only withholds.
	NamesSession bool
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
	hits, err := s.HolderHits(ctx, d, own, OwnRun{})
	if err != nil {
		return nil, err
	}
	pids := make([]int, 0, len(hits))
	for _, h := range hits {
		pids = append(pids, h.PID)
	}
	return pids, nil
}

// The reasons a process counts (D93 item 1): its exe is in a family directory, it is node running a family file, or one of its owner, exe, cwd or
// node command line could not be read and the D82 rule counts it.
const (
	HolderReasonFamilyExe    = "family_exe"
	HolderReasonNodeClaude   = "node_claude"
	HolderReasonUnreadable   = "unreadable"
	HolderReasonNamesSession = "names_session"
)

// HolderHit is one counted process: its pid, its comm (the 15-byte /proc/<pid>/comm cleaned to printable ASCII, empty when it cannot be read) and the
// reason it counted. It carries no path, no command line and nothing of environ.
type HolderHit struct {
	PID    int
	Comm   string
	Reason string
}

// OwnRun is the run a mid-run scan protects (D93 item 2): the pid of its own child and its session uuid. The zero value (the start check, the console)
// exempts nothing.
type OwnRun struct {
	PID  int
	UUID string
}

// MaxDescentDepth bounds the parent walk of the descendant check: a process more than this many parents below the run's child is not taken for its
// descendant (it counts).
const MaxDescentDepth = 64

// HolderHits is HolderPIDs with the comm and the reason of each counted process, sorted by pid (D93 item 1: a concurrent_writer decision says which
// process tripped it). D93 item 2: with run set, a process that would count but descends from run.PID is no concurrent writer unless its command line
// names run.UUID (namesSession, D74); a descendant whose ancestry or command line cannot be read still counts.
func (s HolderScan) HolderHits(ctx context.Context, d string, own map[int]bool, run OwnRun) ([]HolderHit, error) {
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
	var found []HolderHit
	hit := func(pid int, reason string) {
		if s.ownDescendant(pid, run) {
			return
		}
		found = append(found, HolderHit{PID: pid, Comm: s.commOf(pid), Reason: reason})
	}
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
			hit(pid, HolderReasonUnreadable) // an owner that cannot be read is a possible holder (D82: the owner rule is unchanged)
			continue
		case uid != s.UID:
			continue
		}
		exe, err := s.FS.Exe(pid)
		reason, unreadable := "", false
		forced := false // a command line that cannot be read counts whatever the comm says (FIX-1925 P2-1)
		exeDenied := false
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil && s.NamesSession:
			// FIX-1925-2 (review #1961 P2-1): a same-uid copy the kernel makes non-dumpable (mode 0111) has exe and cwd denied but a readable command line and comm. The comm is its own to
			// set, so the command line is read here too: one that names a session is a hit, one that cannot be read counts, one that names none leaves the D82 comm rule as it was.
			args, cerr := s.FS.Cmdline(pid)
			switch {
			case errors.Is(cerr, fs.ErrNotExist):
				continue
			case cerr != nil:
				hit(pid, HolderReasonUnreadable)
				continue
			case namesAnySession(args):
				reason, forced, exeDenied = HolderReasonNamesSession, true, true // its cwd is denied as well: an unreadable cwd counts (forced)
			default:
				if s.unreadableCounts(pid) {
					hit(pid, HolderReasonUnreadable)
				}
				continue
			}
		case err != nil:
			if s.unreadableCounts(pid) {
				hit(pid, HolderReasonUnreadable)
			}
			continue
		}
		if !exeDenied {
			reason, unreadable = s.claudeReason(pid, exe)
		}
		if reason == "" && !unreadable && s.NamesSession {
			// The agent scan reads the command line of every same-uid candidate. A line it cannot read (too long, denied, a read error) might resume any session and the comm is
			// the process's own to set, so it is not a reason to skip: it counts as unreadable (a process that vanished does not). The check reads the process's own argv, which it
			// can rewrite after it started (a limit, stated in ADR-038 A8 6a).
			args, err := s.FS.Cmdline(pid)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				continue
			case err != nil:
				reason, forced = HolderReasonUnreadable, true
			case namesAnySession(args):
				reason = HolderReasonNamesSession
			}
		}
		if reason == "" && !unreadable {
			continue
		}
		if unreadable && !forced {
			if !s.unreadableCounts(pid) {
				continue // a node whose command line cannot be read, by comm not a claude (or vanished)
			}
			reason = HolderReasonUnreadable
		}
		cwd, err := s.FS.Cwd(pid)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			if forced || s.unreadableCounts(pid) {
				hit(pid, HolderReasonUnreadable)
			}
			continue
		}
		if CwdRelated(cwd, d) {
			hit(pid, reason)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].PID < found[j].PID })
	return found, nil
}

// ownDescendant reports whether pid descends from the run's own child and its command line does not name the run's session (D93 item 2). Whatever
// cannot be read answers false: the process counts.
func (s HolderScan) ownDescendant(pid int, run OwnRun) bool {
	if run.PID <= 0 || !ValidUUID(run.UUID) {
		return false
	}
	cur := pid
	for i := 0; ; i++ {
		if i == MaxDescentDepth {
			return false
		}
		pp, err := s.FS.PPid(cur)
		if err != nil || pp <= 0 {
			return false
		}
		if pp == run.PID {
			break
		}
		cur = pp
	}
	args, err := s.FS.Cmdline(pid)
	if err != nil {
		return false
	}
	return !namesSession(args, run.UUID)
}

// commOf is the cleaned comm of pid for a hit: at most 15 bytes, every byte that is not printable ASCII replaced by '?', surrounding space dropped;
// empty when it cannot be read. It never decides whether the process counts.
func (s HolderScan) commOf(pid int) string {
	c, err := s.FS.Comm(pid)
	if err != nil {
		return ""
	}
	c = strings.TrimSpace(c)
	if len(c) > 15 {
		c = c[:15]
	}
	b := []byte(c)
	for i := range b {
		if b[i] < 0x20 || b[i] > 0x7e {
			b[i] = '?'
		}
	}
	return string(b)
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

// claudeReason reports why the process runs an installed Claude Code: its exe lies in a family directory (family_exe), or it is node with a
// command-line element that does (node_claude); "" when it does not. unreadable is true for a node process whose command line cannot be read (it
// might be claude). The command line is read for node only.
func (s HolderScan) claudeReason(pid int, exe string) (reason string, unreadable bool) {
	exe = trimDeleted(exe)
	if underAny(exe, s.Families) {
		return HolderReasonFamilyExe, false
	}
	if path.Base(exe) != "node" {
		return "", false
	}
	args, err := s.FS.Cmdline(pid)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false // vanished
	}
	if err != nil {
		return "", true
	}
	for _, a := range args {
		if path.IsAbs(a) && underAny(path.Clean(a), s.Families) {
			return HolderReasonNodeClaude, false
		}
	}
	return "", false
}

// trimDeleted drops the kernel's spelling of a binary replaced by an update ("<path> (deleted)").
func trimDeleted(exe string) string { return strings.TrimSuffix(exe, " (deleted)") }

func underAny(p string, families []string) bool {
	for _, f := range families {
		if f != "" && (p == f || strings.HasPrefix(p, strings.TrimSuffix(f, "/")+"/")) { // D93 item 3: a family may be one file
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
