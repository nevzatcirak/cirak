package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// Load reads and parses the config file at path under the file rules of ADR-027 section 1.4: an absolute
// canonical path, no symlink in any component, a regular file owned by uid (the process user; root when the
// process runs as root), mode exactly 0600, and a parent directory that is not group or world writable. The
// file is opened with O_NOFOLLOW and the descriptor is checked against the inspected entry, so a swap between
// the check and the read is refused. Errors name the path (not a secret) and never a value.
func Load(path string, uid uint32) (*File, error) {
	data, err := ReadChecked(path, uid)
	if err != nil {
		return nil, err
	}
	f, err := Parse(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

// ReadChecked applies the file rules and returns the bytes (at most 1 MiB).
func ReadChecked(path string, uid uint32) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, fmt.Errorf("config path %q must be absolute and canonical", path)
	}
	if err := noSymlinkComponent(path); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, unwrapPathError(err))
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("config file %s must be a regular file", path)
	}
	if info.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 || info.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("config file %s must have mode 0600", path)
	}
	owner, ok := ownerOf(info)
	if !ok || owner != uid {
		return nil, fmt.Errorf("config file %s must be owned by the process user", path)
	}
	parent, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return nil, fmt.Errorf("config directory of %s: %w", path, unwrapPathError(err))
	}
	if parent.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("the directory of config file %s must not be group or world writable", path)
	}
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	f := os.NewFile(uintptr(fd), "config")
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, fmt.Errorf("config file %s changed while it was opened", path)
	}
	if opened.Size() > MaxFileSize {
		return nil, errors.New("config file is larger than 1 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("config file %s is unreadable", path)
	}
	if len(data) > MaxFileSize {
		return nil, errors.New("config file is larger than 1 MiB")
	}
	return data, nil
}

// NoSymlinkComponent refuses a path with a symbolic link in any component, the last one included. It is the
// rule the file loader and `cirak init` share.
func NoSymlinkComponent(path string) error { return noSymlinkComponent(path) }

// noSymlinkComponent refuses a path with a symbolic link in any component, the last one included.
func noSymlinkComponent(path string) error {
	cur := string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(path, cur), cur) {
		if part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			return fmt.Errorf("config file %s: %w", path, unwrapPathError(err))
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("config file %s has a symbolic link in its path", path)
		}
	}
	return nil
}

func unwrapPathError(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// Lstater is os.Lstat, replaceable so a test can make the probe fail the way a unit's ProtectHome does.
type Lstater func(string) (os.FileInfo, error)

// Skip is a discovered candidate that was passed over, and why. Reason is a fixed phrase, never a value.
type Skip struct {
	Path   string
	Reason string
}

// Exists reports whether a path is present (a dangling or any other symlink counts, so the file rules
// refuse it instead of the discovery skipping it). An error other than "does not exist" is returned. It is the
// strict form (the wrapper of ExistsWith over os.Lstat), kept as API and as the reference of the tests; the
// start probes with ExistsWith (an explicit file) and Discover (a discovered one).
func Exists(path string) (bool, error) { return ExistsWith(path, os.Lstat) }

// Discover probes a DISCOVERED candidate (never an explicit --config or CIRAK_CONFIG, which use Exists and stay
// strict). Present means a file system entry is there and the file rules decide the rest. A candidate that
// cannot hold a file is absent, with a Skip so the start can say so:
//   - ENOTDIR: a component of the path is not a directory, so no file can be there;
//   - EACCES or EPERM, only when denied is true: a directory on the path cannot be traversed. Lstat needs no
//     right on the file itself, so this error is always about a parent, which is what a unit's ProtectHome
//     makes of a home directory.
//
// denied is true for the per-user candidate and false for the system file: a system file the process cannot
// reach may still exist and configure the start, so starting without it would be a silent change of
// configuration; that error stays fatal. Every other error (a symlink loop, an I/O error) stays fatal too, and
// so does a file that exists but breaks the file rules (Load).
func Discover(path string, denied bool, lstat Lstater) (present bool, skip *Skip, err error) {
	_, err = lstat(path)
	switch {
	case err == nil:
		return true, nil, nil
	case errors.Is(err, os.ErrNotExist):
		return false, nil, nil
	case errors.Is(err, syscall.ENOTDIR):
		return false, &Skip{Path: path, Reason: "a path component is not a directory"}, nil
	case denied && (errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EPERM)):
		return false, &Skip{Path: path, Reason: "permission denied on a directory of the path (for example a unit's ProtectHome)"}, nil
	}
	return false, nil, fmt.Errorf("config file %s: %w", path, unwrapPathError(err))
}

// ExistsWith is Exists with the probe given.
func ExistsWith(path string, lstat Lstater) (bool, error) {
	_, err := lstat(path)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("config file %s: %w", path, unwrapPathError(err))
}
