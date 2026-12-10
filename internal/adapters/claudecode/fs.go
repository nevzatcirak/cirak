package claudecode

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"time"
)

// FileInfo is the subset of lstat the validators need.
type FileInfo struct {
	Mode  fs.FileMode // type and permission bits (setuid/sticky as fs.Mode flags)
	UID   uint32
	Nlink uint64
	// MTime is the modification time (ADR-035 S3's quiet-transcript check). The zero time means the seam gave none.
	MTime time.Time
}

// FS is the lstat seam; production uses OSFS, tests use a fake.
type FS interface {
	Lstat(path string) (FileInfo, error)
}

func (i FileInfo) isDir() bool     { return i.Mode&fs.ModeDir != 0 }
func (i FileInfo) isSymlink() bool { return i.Mode&fs.ModeSymlink != 0 }
func (i FileInfo) isRegular() bool { return i.Mode.IsRegular() }

// ancestors lists the cleaned ancestors of p from "/" down to its parent.
func ancestors(p string) []string {
	var out []string
	for d := path.Dir(p); ; d = path.Dir(d) {
		out = append([]string{d}, out...)
		if d == "/" {
			return out
		}
	}
}

// PathFault is a refusal of the startup validators (the command chain and the history directory) that names the offending path.
// Path is the file or directory at fault; Mode, when not empty, is the chmod mode argument that fixes it (go-w, 700). A refusal
// that chmod cannot fix (a foreign owner, a symlink) has no Mode. `doctor`, `config check` and `init` print it as the start would.
type PathFault struct {
	Path, Reason, Mode string
}

// Error implements error: the reason and the path.
func (f *PathFault) Error() string { return "claudecode: " + f.Reason + ": " + f.Path }

// Fix is the exact command that fixes the fault, "" when none exists.
func (f *PathFault) Fix() string {
	if f.Mode == "" {
		return ""
	}
	return "chmod " + f.Mode + " " + f.Path
}

func faultAt(p, reason, mode string) error { return &PathFault{Path: p, Reason: reason, Mode: mode} }

// ValidateWrapper applies ADR-021 §1: an absolute, clean path to a regular file
// that is not a symlink, owned by root, without group or other write, not set-id
// and not hard-linked, in directories (every ancestor) that are real directories
// owned by root without group or other write.
func ValidateWrapper(fsys FS, p string) error {
	if err := cleanAbs(p); err != nil || p == "/" || strings.ContainsAny(p, " \t\n\r") {
		return errors.New("claudecode: wrapper path must be absolute, clean and a single word")
	}
	info, err := fsys.Lstat(p)
	if err != nil {
		return fmt.Errorf("claudecode: wrapper: %w", err)
	}
	switch {
	case info.isSymlink():
		return errors.New("claudecode: wrapper is a symlink")
	case !info.isRegular():
		return errors.New("claudecode: wrapper is not a regular file")
	case info.UID != 0:
		return errors.New("claudecode: wrapper is not owned by root")
	case info.Mode.Perm()&0o022 != 0:
		return errors.New("claudecode: wrapper is group or other writable")
	case info.Mode&(fs.ModeSetuid|fs.ModeSetgid) != 0:
		return errors.New("claudecode: wrapper is set-id")
	case info.Nlink > 1:
		return errors.New("claudecode: wrapper has more than one link")
	}
	for _, d := range ancestors(p) {
		di, err := fsys.Lstat(d)
		if err != nil {
			return fmt.Errorf("claudecode: wrapper directory: %w", err)
		}
		switch {
		case di.isSymlink() || !di.isDir():
			return errors.New("claudecode: wrapper path has a non-directory or symlink component")
		case di.UID != 0:
			return errors.New("claudecode: wrapper directory is not owned by root")
		case di.Mode.Perm()&0o022 != 0:
			return errors.New("claudecode: wrapper directory is group or other writable")
		}
	}
	return nil
}

// ValidateHistoryDir applies ADR-021 §5: an absolute clean directory, not a
// symlink, owned by the service user, mode exactly 0700, whose ancestors are
// directories owned by root or the service user that others cannot write to
// (a sticky root-owned directory such as /tmp is accepted).
func ValidateHistoryDir(fsys FS, p string, serviceUID uint32) error {
	if err := cleanAbs(p); err != nil || p == "/" {
		return errors.New("claudecode: history dir must be absolute and clean")
	}
	info, err := fsys.Lstat(p)
	if err != nil {
		return fmt.Errorf("claudecode: history dir: %w", err)
	}
	switch {
	case info.isSymlink():
		return faultAt(p, "history dir is a symlink", "")
	case !info.isDir():
		return faultAt(p, "history dir is not a directory", "")
	case info.UID != serviceUID:
		return faultAt(p, "history dir is not owned by the service user", "")
	case info.Mode.Perm() != 0o700:
		return faultAt(p, "history dir mode must be exactly 0700", "700")
	}
	return historyAncestors(fsys, p, serviceUID, false)
}

// ValidateHistoryChain applies the ancestor rules of ValidateHistoryDir to a history directory that may not exist yet (the
// default one is created at the first start): every ancestor that exists is checked, the first missing one ends the walk. It is
// what the start would refuse, so `doctor` and `init` can say it before the service does.
func ValidateHistoryChain(fsys FS, p string, serviceUID uint32) error {
	if err := cleanAbs(p); err != nil || p == "/" {
		return errors.New("claudecode: history dir must be absolute and clean")
	}
	return historyAncestors(fsys, p, serviceUID, true)
}

func historyAncestors(fsys FS, p string, serviceUID uint32, stopAtMissing bool) error {
	for _, d := range ancestors(p) {
		di, err := fsys.Lstat(d)
		if err != nil {
			if stopAtMissing && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("claudecode: history dir ancestor %s: %w", d, err)
		}
		if di.isSymlink() || !di.isDir() {
			return faultAt(d, "history dir ancestor is a symlink or not a directory", "")
		}
		if di.UID != 0 && di.UID != serviceUID {
			return faultAt(d, "history dir ancestor has a foreign owner", "")
		}
		if di.Mode.Perm()&0o022 != 0 && !(di.Mode&fs.ModeSticky != 0 && di.UID == 0) {
			return faultAt(d, "history dir ancestor is writable by others", "go-w")
		}
	}
	return nil
}
