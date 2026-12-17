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
// then land as the Bridge, which is what the separate daemon user is for), is reachable by any other user (a mode bit for others), or when **any ancestor directory** is a link,
// is writable by its group or by others (a sticky bit does not help: a directory like /tmp), or is owned by anybody but root or the socket's owner (review #1162 F2: whoever can
// write an ancestor can swap the socket for a link to the rootful one after the check). The refusal never carries the path.
func CheckSocket(fs FS, path string, bridgeUID uint32) error {
	_, err := checkSocketOwner(fs, path, bridgeUID)
	return err
}

// checkSocketOwner is CheckSocket and also returns the socket's owner, whom every connection to it must have as its peer.
func checkSocketOwner(fs FS, path string, bridgeUID uint32) (uint32, error) {
	if path == "/var/run/docker.sock" || path == "/run/docker.sock" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return 0, refuseSocket()
	}
	i, err := fs.Lstat(path)
	if err != nil || i.Mode&os.ModeSymlink != 0 || i.Mode&os.ModeSocket == 0 {
		return 0, refuseSocket()
	}
	if i.UID == 0 || i.UID == bridgeUID || i.Mode.Perm()&0o007 != 0 {
		return 0, refuseSocket()
	}
	for d := filepath.Dir(path); ; d = filepath.Dir(d) {
		p, err := fs.Lstat(d)
		if err != nil || p.Mode&os.ModeSymlink != 0 || !p.Mode.IsDir() || p.Mode.Perm()&0o022 != 0 || (p.UID != 0 && p.UID != i.UID) {
			return 0, refuseSocket()
		}
		if d == "/" {
			break
		}
	}
	return i.UID, nil
}
