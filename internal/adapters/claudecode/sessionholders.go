package claudecode

// D74 (2026-12-17): the single-writer scan of the single_user mode without the worker profile. ADR-035 S3's directory scan (HolderScan) protects a
// worker root, where every claude below it may hold the session; in plain single_user the operator runs claude in many directories, so the directory
// relation would read every claude in a home or a parent directory as a holder. This scan names a holder by the session id instead: a process of the
// Bridge's own uid that runs an installed Claude Code (or node running one) and carries the session's uuid as one whole command-line element
// (`claude --resume <uuid>`, `--resume=<uuid>`, `--session-id <uuid>`, `--session-id=<uuid>`). It reads /proc only through ProcFS (owner, exe,
// cmdline; never environ), never kills, signals or writes anything, and answers "unknown" whenever it cannot say there is none.
//
// Its limit, stated in ADR-035 "As built": a claude that opened the session from inside (the /resume picker, or `claude --continue`) does not carry the
// uuid in its command line, and this scan cannot see it.

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"time"
)

// MaxHolderPIDs bounds the pids a found answer carries (the console shows them; the count is exact up to this bound).
const MaxHolderPIDs = 8

// SessionScan is the session-id single-writer scan of one Bridge (D74).
type SessionScan struct {
	FS ProcFS
	// UID is the Bridge's uid: only its own processes are candidates (other users' processes are never read past their owner).
	UID uint32
	// Families are the directories of the installed Claude Code binaries (harness.claude.command as written and as resolved). With none, nothing could
	// ever match, so the scan is unavailable rather than "none".
	Families []string
	MaxPIDs  int
	Bound    time.Duration
}

// Holders returns the sorted pids (at most MaxHolderPIDs) of the processes that hold session uuid. own holds the Bridge's own children, which never
// count. A candidate whose owner, exe or command line cannot be read (other than one that vanished mid-scan) makes the whole answer ErrScanIncomplete:
// it might be a holder, and the scan never answers "none" for what it could not read. A missing process list is ErrScanUnavailable.
func (s SessionScan) Holders(ctx context.Context, uuid string, own map[int]bool) ([]int, error) {
	if s.FS == nil || !hasFamily(s.Families) {
		return nil, ErrScanUnavailable
	}
	if !ValidUUID(uuid) {
		return nil, errors.New("claudecode: the session scan needs a session uuid")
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
		hold, err := s.holds(pid, uuid)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue // gone mid-scan: not a holder
		case err != nil:
			return nil, ErrScanIncomplete
		case hold:
			found = append(found, pid)
		}
	}
	sort.Ints(found)
	if len(found) > MaxHolderPIDs {
		found = found[:MaxHolderPIDs]
	}
	return found, nil
}

// holds reads one process: owner first (another uid is never read further), then exe, then the command line of a claude (or node) process only.
func (s SessionScan) holds(pid int, uuid string) (bool, error) {
	uid, err := s.FS.Owner(pid)
	if err != nil {
		return false, err
	}
	if uid != s.UID {
		return false, nil
	}
	exe, err := s.FS.Exe(pid)
	if err != nil {
		return false, err
	}
	exe = trimDeleted(exe)
	family := underAny(exe, s.Families)
	if !family && path.Base(exe) != "node" {
		return false, nil
	}
	args, err := s.FS.Cmdline(pid)
	if err != nil {
		return false, err
	}
	if len(args) == 0 {
		return false, nil // a kernel thread or a zombie: no command line, not a claude
	}
	if !family && !nodeRunsClaude(args, s.Families) {
		return false, nil
	}
	return namesSession(args[1:], uuid), nil
}

// namesSession reports whether one command-line element names the session exactly. A prefix, a suffix, a case variant or the uuid inside a longer
// element (a path, another flag) is not the session.
func namesSession(args []string, uuid string) bool {
	for _, a := range args {
		if a == uuid || a == "--resume="+uuid || a == "--session-id="+uuid {
			return true
		}
	}
	return false
}

func nodeRunsClaude(args []string, families []string) bool {
	for _, a := range args {
		if path.IsAbs(a) && underAny(path.Clean(a), families) {
			return true
		}
	}
	return false
}

func hasFamily(families []string) bool {
	for _, f := range families {
		if path.IsAbs(f) && path.Clean(f) != "/" {
			return true
		}
	}
	return false
}
