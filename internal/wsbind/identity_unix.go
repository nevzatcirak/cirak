//go:build unix

package wsbind

import (
	"os"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// fsIdentity is Identity over the real file system. projects.CheckCloneRoot refuses a clone root that is a link, not the service user's, or group/other-writable; the project directory is
// then Lstat-ed through an os.Root of the clone root (a name cannot leave it), must be a real directory (not a link) owned by the service user, and the directory opened is compared with the
// one checked, so a name swapped for another directory in between is refused.
func fsIdentity(cloneRoot, name string) (uint64, uint64, error) {
	if err := projects.CheckCloneRoot(cloneRoot); err != nil {
		return 0, 0, refuse(ReasonCloneRoot)
	}
	root, err := os.OpenRoot(cloneRoot)
	if err != nil {
		return 0, 0, refuse(ReasonCloneRoot)
	}
	defer root.Close()
	fi, err := root.Lstat(name)
	if err != nil || fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return 0, 0, refuse(ReasonRootUnsafe)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != uint32(os.Geteuid()) {
		return 0, 0, refuse(ReasonRootUnsafe)
	}
	sub, err := root.OpenRoot(name)
	if err != nil {
		return 0, 0, refuse(ReasonRootUnsafe)
	}
	defer sub.Close()
	cur, err := sub.Stat(".")
	if err != nil || !os.SameFile(fi, cur) {
		return 0, 0, refuse(ReasonRootChanged)
	}
	return uint64(st.Dev), uint64(st.Ino), nil //nolint:unconvert // Dev is int32 on darwin and uint64 on linux
}
