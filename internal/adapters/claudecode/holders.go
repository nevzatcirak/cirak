package claudecode

// ADR-035 slice S3 (D61 Q4): the single writer. Two processes on one transcript lose messages (E4), and ADR-010's guard binds only the Bridge's own
// runs, so before every worker start and every 30 s during a worker run the Bridge scans its own uid's processes for an interactive `claude` that
// could be writing the session, and checks that the transcript is quiet. This file is the pure part: the scan over a ProcFS, the directory relation
// and the quiet-transcript rule. The Bridge reads exe, cwd and, for the Node launcher only, cmdline. It NEVER reads environ (secrets, ADR-021 A1
// 2.2): ProcFS has no method for it, and the production reader is tested with a recorded-open sentinel.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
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
// that cannot be read counts ("possibly a holder"); one that vanished mid-scan does not. A scan that cannot finish returns ErrScanIncomplete and a
// missing process list ErrScanUnavailable, never a count.
func (s HolderScan) Holders(ctx context.Context, d string, own map[int]bool) (int, error) {
	if s.FS == nil {
		return 0, ErrScanUnavailable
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
		return 0, fmt.Errorf("%w: %v", ErrScanUnavailable, err)
	}
	if len(pids) > maxPIDs {
		return 0, ErrScanIncomplete
	}
	n := 0
	for _, pid := range pids {
		if ctx.Err() != nil {
			return 0, ErrScanIncomplete
		}
		if own[pid] {
			continue
		}
		uid, err := s.FS.Owner(pid)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			n++ // an owner that cannot be read is a possible holder
			continue
		case uid != s.UID:
			continue
		}
		exe, err := s.FS.Exe(pid)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			n++
			continue
		}
		match, unreadable := s.isClaude(pid, exe)
		if !match && !unreadable {
			continue
		}
		cwd, err := s.FS.Cwd(pid)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			n++
			continue
		}
		if CwdRelated(cwd, d) {
			n++
		}
	}
	return n, nil
}

// isClaude reports whether the process runs an installed Claude Code: its exe lies in a family directory, or it is node with a command-line element
// that does. unreadable is true for a node process whose command line cannot be read (it might be claude). The command line is read for node only.
func (s HolderScan) isClaude(pid int, exe string) (match, unreadable bool) {
	exe = strings.TrimSuffix(exe, " (deleted)") // the kernel's spelling of a binary replaced by an update
	if underAny(exe, s.Families) {
		return true, false
	}
	if path.Base(exe) != "node" {
		return false, false
	}
	args, err := s.FS.Cmdline(pid)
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

// ---- the production reader ------------------------------------------------------------------------------------------------

// ProcSeams are the file operations of OSProcFS, replaceable by a test that records every path it touches.
type ProcSeams struct {
	ReadDir  func(string) ([]os.DirEntry, error)
	Readlink func(string) (string, error)
	ReadFile func(string) ([]byte, error)
	Stat     func(string) (fs.FileInfo, error)
}

// maxCmdline bounds the command line read for a node process.
const maxCmdline = 64 << 10

// OSProcFS reads /proc (Root "" is /proc). It has no method that opens environ.
type OSProcFS struct {
	Root  string
	Seams *ProcSeams
}

func (p OSProcFS) seams() ProcSeams {
	s := ProcSeams{ReadDir: os.ReadDir, Readlink: os.Readlink, ReadFile: os.ReadFile, Stat: os.Stat}
	if p.Seams != nil {
		if p.Seams.ReadDir != nil {
			s.ReadDir = p.Seams.ReadDir
		}
		if p.Seams.Readlink != nil {
			s.Readlink = p.Seams.Readlink
		}
		if p.Seams.ReadFile != nil {
			s.ReadFile = p.Seams.ReadFile
		}
		if p.Seams.Stat != nil {
			s.Stat = p.Seams.Stat
		}
	}
	return s
}

func (p OSProcFS) root() (string, error) {
	if p.Root != "" {
		return p.Root, nil
	}
	if runtime.GOOS != "linux" {
		return "", ErrScanUnavailable
	}
	return "/proc", nil
}

func (p OSProcFS) entry(pid int, name string) (string, error) {
	root, err := p.root()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, strconv.Itoa(pid), name), nil
}

// PIDs lists the numeric entries of the process directory.
func (p OSProcFS) PIDs() ([]int, error) {
	root, err := p.root()
	if err != nil {
		return nil, err
	}
	ents, err := p.seams().ReadDir(root)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, e := range ents {
		if n, err := strconv.Atoi(e.Name()); err == nil && n > 0 && strconv.Itoa(n) == e.Name() {
			out = append(out, n)
		}
	}
	return out, nil
}

// Owner is the uid of the process directory.
func (p OSProcFS) Owner(pid int) (uint32, error) {
	dir, err := p.entry(pid, "")
	if err != nil {
		return 0, err
	}
	fi, err := p.seams().Stat(strings.TrimSuffix(dir, "/"))
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, ErrScanUnavailable
	}
	return st.Uid, nil
}

// Exe is the resolved binary of the process.
func (p OSProcFS) Exe(pid int) (string, error) {
	f, err := p.entry(pid, "exe")
	if err != nil {
		return "", err
	}
	return p.seams().Readlink(f)
}

// Cwd is the working directory of the process.
func (p OSProcFS) Cwd(pid int) (string, error) {
	f, err := p.entry(pid, "cwd")
	if err != nil {
		return "", err
	}
	return p.seams().Readlink(f)
}

// Cmdline is the command line of the process, bounded, split at NUL.
func (p OSProcFS) Cmdline(pid int) ([]string, error) {
	f, err := p.entry(pid, "cmdline")
	if err != nil {
		return nil, err
	}
	data, err := p.seams().ReadFile(f)
	if err != nil {
		return nil, err
	}
	if len(data) > maxCmdline {
		data = data[:maxCmdline]
	}
	var out []string
	for _, a := range strings.Split(strings.TrimRight(string(data), "\x00"), "\x00") {
		if a != "" {
			out = append(out, a)
		}
	}
	return out, nil
}
