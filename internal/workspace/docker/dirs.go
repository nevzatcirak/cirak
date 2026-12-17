package docker

import (
	"os"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

func refuseOwnership() error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonOwnership}
}

// WorkDirs are the host directories a workspace's container is given (7.5); `opencode/` is W3's.
var workDirs = []string{"work", "claude", "opencode"}

// PinDirs is ADR-038 7.1's ownership pin: `<state_dir>/<id>` is private to the Bridge (0700: the password file lives there), and each of work/, claude/ and opencode/ is a
// directory of the dedicated group (default `cirak-wsx`), mode 2770, **never the Bridge's primary group** and never reachable by others. A directory that is missing is made
// (mkdir, then chown to the group and chmod 2770); one that exists is only **verified**: it may hold a clone, so it is never repaired, and one that is not as pinned (a link,
// a file, another owner, another group, a mode with an other bit or without the setgid bit) refuses the workspace. The state directory itself must be private (0700).
func PinDirs(fs FS, stateDir string, id workspace.ID, group string, bridgeUID, bridgePrimaryGID uint32) error {
	gid, err := fs.LookupGroup(group)
	if err != nil || gid == bridgePrimaryGID || gid == 0 {
		return refuseOwnership()
	}
	st, err := fs.Lstat(stateDir)
	if err != nil || st.Mode&os.ModeSymlink != 0 || !st.Mode.IsDir() || st.Mode.Perm()&0o077 != 0 {
		return refuseOwnership()
	}
	root := filepath.Join(stateDir, string(id))
	if i, err := fs.Lstat(root); err != nil {
		if err := fs.Mkdir(root, 0o700); err != nil {
			return refuseOwnership()
		}
	} else if i.Mode&os.ModeSymlink != 0 || !i.Mode.IsDir() || i.Mode.Perm() != 0o700 || i.UID != bridgeUID {
		return refuseOwnership()
	}
	for _, d := range workDirs {
		p := filepath.Join(root, d)
		i, err := fs.Lstat(p)
		if err != nil {
			if fs.Mkdir(p, 0o700) != nil || fs.Chown(p, -1, int(gid)) != nil || fs.Chmod(p, os.ModeSetgid|0o770) != nil {
				return refuseOwnership()
			}
			i, err = fs.Lstat(p)
			if err != nil {
				return refuseOwnership()
			}
		}
		if i.Mode&os.ModeSymlink != 0 || !i.Mode.IsDir() || i.Mode.Perm() != 0o770 || i.Mode&os.ModeSetgid == 0 || i.GID != gid || i.UID != bridgeUID {
			return refuseOwnership()
		}
	}
	// W4: the pinned settings.json that the container gets read-only (7.3): the Bridge's, the dedicated group's, 0640, a regular file
	p := filepath.Join(root, "claude", "settings.json")
	i, err := fs.Lstat(p)
	if err != nil {
		if fs.CreateFile(p, 0o600) != nil || fs.Chown(p, -1, int(gid)) != nil || fs.Chmod(p, 0o640) != nil {
			return refuseOwnership()
		}
		if i, err = fs.Lstat(p); err != nil {
			return refuseOwnership()
		}
	}
	if !i.Mode.IsRegular() || i.Mode.Perm() != 0o640 || i.GID != gid || i.UID != bridgeUID {
		return refuseOwnership()
	}
	return nil
}
