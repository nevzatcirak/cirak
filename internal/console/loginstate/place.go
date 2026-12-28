package loginstate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/security"
)

// ErrPlace: the state file is not where a private file may be (LOGIN-L2b, the item L2a left). The same rule as for the gate secret (ADR-032 S1, `security.CheckPrivateChain`): a person who
// can rename a directory above the state file, or write into its directory, can put a file of their own in its place.
var ErrPlace = errors.New("login_state_place")

// CheckPlace checks the directory chain of the state file from the root down (each component owned by root or the service user, not group- or other-writable, no link) and, when the file
// exists, that it is a regular file of the service user. A missing file is fine (draft). It reads no content. It is what the gate's start, `cirak config check` and `status` run; the
// per-request read does not repeat it (it would only repeat the answer of the start).
func (s *Store) CheckPlace(uid uint32) error {
	if s == nil || s.Path == "" {
		return ErrNoStateFile
	}
	if !filepath.IsAbs(s.Path) {
		return fmt.Errorf("%w: the path is not absolute", ErrPlace)
	}
	if filepath.Clean(s.Path) != s.Path {
		return fmt.Errorf("%w: the path is not clean", ErrPlace)
	}
	// the directory is passed as written, never resolved: a link anywhere in the chain (and the directory that holds it) must be looked at, as the gate secret's check does
	issues, exists, err := security.CheckPrivateChain(filepath.Dir(s.Path), int(uid), security.ChainOptions{})
	if err == nil && !exists {
		return fmt.Errorf("%w: its directory does not exist (create it, private, owned by the service user)", ErrPlace)
	}
	if err != nil {
		return fmt.Errorf("%w: its directory cannot be inspected", ErrPlace)
	}
	if len(issues) > 0 {
		switch issues[0].Kind {
		case security.ChainWritable:
			return fmt.Errorf("%w: a directory above it is group- or other-writable", ErrPlace)
		case security.ChainSymlink:
			return fmt.Errorf("%w: a directory above it is a link", ErrPlace)
		case security.ChainNotOwned:
			return fmt.Errorf("%w: a directory above it is owned by neither root nor the service user", ErrPlace)
		case security.ChainNotDir:
			return fmt.Errorf("%w: an ancestor is not a directory", ErrPlace)
		default:
			return fmt.Errorf("%w: a directory above it cannot be inspected", ErrPlace)
		}
	}
	fi, err := os.Lstat(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: it is not a regular file", ErrPlace)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Uid != uid {
		return fmt.Errorf("%w: it is not the service user's", ErrPlace)
	}
	return nil
}
