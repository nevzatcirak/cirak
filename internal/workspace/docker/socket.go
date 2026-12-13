package docker

import (
	"os"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

func refuseSocket() error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonDaemonSocket}
}

// CheckSocket is ADR-038 7.1: the Bridge is given the rootless daemon's socket and never the rootful one. It is refused when it is the rootful socket by name
// (`/var/run/docker.sock`, `/run/docker.sock`), is missing, is a link or not a socket, is owned by root (a rootful daemon) or by the Bridge's own uid (an escape would
// then land as the Bridge, which is what the separate daemon user is for), is reachable by any other user (a mode bit for others), or sits in a directory that is a link or is
// writable by others. The refusal never carries the path.
func CheckSocket(fs FS, path string, bridgeUID uint32) error {
	if path == "/var/run/docker.sock" || path == "/run/docker.sock" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return refuseSocket()
	}
	i, err := fs.Lstat(path)
	if err != nil || i.Mode&os.ModeSymlink != 0 || i.Mode&os.ModeSocket == 0 {
		return refuseSocket()
	}
	if i.UID == 0 || i.UID == bridgeUID || i.Mode.Perm()&0o007 != 0 {
		return refuseSocket()
	}
	p, err := fs.Lstat(filepath.Dir(path))
	if err != nil || p.Mode&os.ModeSymlink != 0 || !p.Mode.IsDir() || p.Mode.Perm()&0o002 != 0 {
		return refuseSocket()
	}
	return nil
}
