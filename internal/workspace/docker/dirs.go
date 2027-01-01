package docker

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

func refuseOwnership() error {
	return &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonOwnership}
}

// WorkDirs are the host directories a workspace's container is given (7.5); `opencode/` is W3's, `code/` is CS2's (code-server's settings and extensions: only a template with
// `apps.code_server` has it mounted), `cache/` is HOME-CACHE's (D124: what the workspace downloads; every container made from that release on mounts it).
var workDirs = []string{"work", "claude", "opencode", "code", CacheDirName}

// PinDirs is ADR-038 7.1's ownership pin through access lists (W7-ACL, D103). `<state_dir>` and `<state_dir>/<id>` belong to the Bridge and the daemon's user (daemon, the owner of the
// socket) may only search them: mode 0710 with exactly one named entry, `daemon:--x`. Each of work/, claude/, opencode/ and code/ belongs to the Bridge, mode 0770 with exactly
// `daemon:--x` and `container:rwx` (the container user's MAPPED uid, CONTAINER-UID #1763) and, as its default list, exactly `bridge:rwx` and `container:rwx`, so that what a container's sub-uid makes inside **names** the Bridge whoever it belongs to (what the Bridge can then do is the entry AND the mask, and the mask is the group bits of the mode the creator asked for: 0600 or 0700 gives it nothing, 0644 or 0755 only reading; see WorkDefaultACL). No
// group is named anywhere, group:: and other:: are empty, there is no setgid bit, and no list sits on a file that must have none. A directory that is missing is made (mkdir, then
// the lists); one that exists is only **verified**: it may hold a clone, so it is never repaired, and one that is not exactly as pinned (a link, a file, another owner, another mode,
// a list that is not the expected one) refuses the workspace. `<state_dir>` itself is made by the operator (the runbook's setfacl line) and only verified here.
func PinDirs(fs FS, stateDir string, id workspace.ID, daemon, bridgeUID, container uint32, filter ...uint32) error {
	_, err := pinDirsAt(fs, stateDir, id, daemon, bridgeUID, container, filter...)
	return err
}

// PinCheck is PinDirs as a question about a workspace that has lived (review #2018 P3-3): "" when every check passes, else the closed word of the first one that refuses (uids; state_dir, id_dir or dir_<name> followed by missing, make, type, mode, owner,
// access_acl or default_acl; settings_file; git_file; never a path). It may make a missing directory, as PinDirs does. The real-Docker case logs it so that a runner's refusal names its cause.
func PinCheck(fs FS, stateDir string, id workspace.ID, daemon, bridgeUID, container uint32, filter ...uint32) string {
	c, _ := pinDirsAt(fs, stateDir, id, daemon, bridgeUID, container, filter...)
	return c
}

func pinDirsAt(fs FS, stateDir string, id workspace.ID, daemon, bridgeUID, container uint32, filter ...uint32) (string, error) {
	return pinDirsVol(fs, stateDir, id, daemon, bridgeUID, container, false, filterUID(filter))
}

// pinDirsVol is pinDirsAt that, in volume mode, also makes and pins the two files the container is given in place of the ones in claude/ (FIX-2530).
func pinDirsVol(fs FS, stateDir string, id workspace.ID, daemon, bridgeUID, container uint32, volume bool, filter uint32) (string, error) {
	if container == 0 || container == daemon || container == bridgeUID {
		return "uids", refuseOwnership()
	}
	if daemon == 0 || daemon == bridgeUID {
		return "uids", refuseOwnership()
	}
	st, err := fs.Lstat(stateDir)
	if err != nil {
		return "state_dir_missing", refuseOwnership()
	}
	if w := pinWhy(st, bridgeUID, 0o710, TraverseACL(daemon, filter), nil); w != "" {
		return "state_dir_" + w, refuseOwnership()
	}
	root := filepath.Join(stateDir, string(id))
	if _, err := fs.Lstat(root); err != nil {
		if fs.Mkdir(root, 0o700) != nil || fs.SetACL(root, false, TraverseACL(daemon, filter)) != nil {
			return "id_dir", refuseOwnership()
		}
	}
	i, err := fs.Lstat(root)
	if err != nil {
		return "id_dir_missing", refuseOwnership()
	}
	if w := pinWhy(i, bridgeUID, 0o710, TraverseACL(daemon, filter), nil); w != "" {
		return "id_dir_" + w, refuseOwnership()
	}
	for _, d := range workDirs {
		p := filepath.Join(root, d)
		wa := WorkACL(daemon, container)
		if d == "claude" { // the one folder the filter walks into (TRIAL-FIX-9)
			wa = WorkACL(daemon, container, filter)
		}
		if _, err := fs.Lstat(p); err != nil {
			if fs.Mkdir(p, 0o700) != nil || fs.SetACL(p, false, wa) != nil || fs.SetACL(p, true, WorkDefaultACL(bridgeUID, container)) != nil {
				return "dir_" + d + "_make", refuseOwnership()
			}
		}
		i, err := fs.Lstat(p)
		if err != nil {
			return "dir_" + d + "_missing", refuseOwnership()
		}
		if w := pinWhy(i, bridgeUID, 0o770, wa, WorkDefaultACL(bridgeUID, container)); w != "" {
			return "dir_" + d + "_" + w, refuseOwnership()
		}
	}
	return pinFilesAtVol(fs, root, bridgeUID, container, volume)
}

// pinFiles makes and verifies the two files of claude/ that the container gets read-only: settings.json (W4) and the git configuration (D133). It is the file half of PinDirs; a re-made container
// (WS-UPGRADE slice 2) needs exactly this half, because the directories of a workspace that has lived hold what the person made and are verified at create, not again. (The first run of the real-Docker case
// of WS-UPGRADE-REAL, #2034, was refused with workspace_ownership before the new container was made, with a second full PinDirs as the only candidate on that path; the directory that failed was not read.)
func pinFiles(fs FS, root string, bridgeUID, container uint32) error {
	_, err := pinFilesAt(fs, root, bridgeUID, container)
	return err
}

// pinFilesAt is pinFiles that also says which of its checks refused (a closed word, never a path): settings_file or git_file, "" when none did.
func pinFilesAt(fs FS, root string, bridgeUID, container uint32) (string, error) {
	return pinFilesAtVol(fs, root, bridgeUID, container, false)
}

// pinFilesAtVol is pinFilesAt that, in volume mode, makes and pins the workspace directory's own pinned-settings.json and pinned-gitconfig as well: the same shape as the files of claude/
// (the Bridge's, 0640, the container user's read entry), in the one directory only the Bridge can write.
func pinFilesAtVol(fs FS, root string, bridgeUID, container uint32, volume bool) (string, error) {
	if volume {
		for _, f := range []struct{ name, word string }{{pinnedSettingsName, "settings_file"}, {pinnedGitName, "git_file"}} {
			q := filepath.Join(root, f.name)
			if _, err := fs.Lstat(q); err != nil {
				if fs.CreateFile(q, 0o600) != nil || fs.SetACL(q, false, FileACL(container, false)) != nil {
					return f.word, refuseOwnership()
				}
			}
			if !pinnedFile(fs, q, bridgeUID, 0o640, FileACL(container, false)) {
				return f.word, refuseOwnership()
			}
		}
	}
	// W4: the pinned settings.json that the container gets read-only (7.3): the Bridge's, readable by the daemon through its entry, 0640, a regular file
	p := filepath.Join(root, "claude", "settings.json")
	if _, err := fs.Lstat(p); err != nil {
		if fs.CreateFile(p, 0o600) != nil || fs.SetACL(p, false, FileACL(container, false)) != nil {
			return "settings_file", refuseOwnership()
		}
	}
	if !pinnedFile(fs, p, bridgeUID, 0o640, FileACL(container, false)) {
		return "settings_file", refuseOwnership()
	}
	// D133 (HOTFIX-GIT): the global git configuration Cirak provides, the same shape as settings.json: the Bridge's, read-only in the container, 0640 with the container user's read entry
	g := filepath.Join(root, "claude", gitConfigFile)
	if _, err := fs.Lstat(g); err != nil {
		if fs.CreateFile(g, 0o600) != nil || fs.SetACL(g, false, FileACL(container, false)) != nil {
			return "git_file", refuseOwnership()
		}
	}
	if !pinnedFile(fs, g, bridgeUID, 0o640, FileACL(container, false)) {
		return "git_file", refuseOwnership()
	}
	return "", nil
}

// CheckStateDir verifies the state directory the operator made: absent is not an error (the first create's PinDirs then refuses it), present means exactly the pinned shape.
func CheckStateDir(fs FS, stateDir string, daemon, bridgeUID uint32, filter ...uint32) error {
	i, err := fs.Lstat(stateDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return refuseOwnership()
	}
	if !pinned(i, bridgeUID, 0o710, TraverseACL(daemon, filter...), nil) {
		return refuseOwnership()
	}
	return nil
}

// pinned is the exact shape of a directory of the plane: a real directory of the Bridge, no setuid, setgid or sticky bit, the permission bits given, and exactly the access list and
// the default list given (nil: none).
func pinned(i FileInfo, owner uint32, perm os.FileMode, access, def ACL) bool {
	return pinWhy(i, owner, perm, access, def) == ""
}

// pinWhy is pinned that says what is wrong: a closed word, "" when nothing is (type: not a real directory or a special bit is set, mode, owner, access_acl, default_acl).
func pinWhy(i FileInfo, owner uint32, perm os.FileMode, access, def ACL) string {
	switch {
	case i.Mode&os.ModeSymlink != 0 || !i.Mode.IsDir() || i.Mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0:
		return "type"
	case i.Mode.Perm() != perm:
		return "mode"
	case i.UID != owner:
		return "owner"
	case !aclIs(i, false, access):
		return "access_acl"
	case !aclIs(i, true, def):
		return "default_acl"
	}
	return ""
}

// pinnedFile is the exact shape of a file of the plane: a regular file of the Bridge, the permission bits given, exactly the list given, never a link.
func pinnedFile(fs FS, p string, owner uint32, perm os.FileMode, access ACL) bool {
	i, err := fs.Lstat(p)
	return err == nil && i.Mode.IsRegular() && i.Mode&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) == 0 && i.Mode.Perm() == perm && i.UID == owner && aclIs(i, false, access) && aclIs(i, true, nil)
}

// StateDirWhy says in a sentence what is wrong with an existing state directory, or "" when it is what CheckStateDir wants: the Bridge's, mode 0710, and exactly the access list TraverseACL(daemon),
// no default list. It names the entry that differs and the setfacl line that mends it, where it is the access list (TRIAL-FIX-4: "exactly one access-list entry" named none of them).
func StateDirWhy(fs FS, stateDir string, daemon, bridgeUID uint32, filter ...uint32) string {
	i, err := fs.Lstat(stateDir)
	if err != nil {
		return ""
	}
	want := TraverseACL(daemon, filter...)
	mend := fmt.Sprintf("u:%d:x", daemon)
	if f := filterUID(filter); f != 0 {
		mend += fmt.Sprintf(",u:%d:x", f) // the filter's own search entry (TRIAL-FIX-9)
	}
	switch pinWhy(i, bridgeUID, 0o710, want, nil) {
	case "":
		return ""
	case "type":
		return "it is a link, not a directory, or has a setuid, setgid or sticky bit"
	case "mode":
		return fmt.Sprintf("its mode is %04o, wanted 0710", uint32(i.Mode.Perm()))
	case "owner":
		return fmt.Sprintf("it is owned by uid %d, wanted the Bridge's (%d)", i.UID, bridgeUID)
	case "access_acl":
		if i.ACLUnknown {
			return "its access list could not be read"
		}
		return fmt.Sprintf("its access list differs: %s (mend it with: setfacl -m %s,g::--- %s)", i.Access.Diff(want), mend, stateDir)
	}
	return "it has a default access list, which it must not have (mend it with: setfacl -k " + stateDir + ")"
}
