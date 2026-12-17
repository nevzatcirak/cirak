package claudecode

// ADR-035 slice S2: the host side of the worker profile. The per-worker temp directory (3.4 item 6), the Cirak-pinned
// settings.json of the worker's CLAUDE_CONFIG_DIR (Q7 a), the creation record of Q9 and the names-only listing of the
// lifecycle root. Nothing here reads a credential: settings.json is Cirak's own file, and the record holds no content.

import (
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// CheckWorkerTmp is the check of /tmp/cw-<w> before each worker run (3.4 item 6): a real directory (not a symlink), owned by
// the Bridge's uid, mode exactly 0700. Anything else refuses the run: a predictable name in /tmp can be pre-created by
// another user.
func CheckWorkerTmp(fsys FS, p string, uid uint32) error {
	info, err := fsys.Lstat(p)
	switch {
	case err != nil:
		return fmt.Errorf("claudecode: worker temp directory: %w", err)
	case info.isSymlink():
		return faultAt(p, "worker temp directory is a symlink", "")
	case !info.isDir():
		return faultAt(p, "worker temp directory is not a directory", "")
	case info.UID != uid:
		return faultAt(p, "worker temp directory is owned by another user", "")
	case info.Mode.Perm() != 0o700 || info.Mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0:
		return faultAt(p, "worker temp directory mode is not 0700", "700")
	}
	return nil
}

// checkPrivateDir is a real directory owned by uid with mode exactly 0700.
func checkPrivateDir(fsys FS, p, what string, uid uint32) error {
	return CheckPrivateDir(fsys, p, what, uid)
}

// CheckPrivateDir is the private directory check of the worker host: a real directory owned by uid with mode exactly 0700.
func CheckPrivateDir(fsys FS, p, what string, uid uint32) error {
	info, err := fsys.Lstat(p)
	switch {
	case err != nil:
		return fmt.Errorf("claudecode: %s: %w", what, err)
	case info.isSymlink() || !info.isDir():
		return faultAt(p, what+" is not a real directory", "")
	case info.UID != uid:
		return faultAt(p, what+" is owned by another user", "")
	case info.Mode.Perm() != 0o700:
		return faultAt(p, what+" mode is not 0700", "700")
	}
	return nil
}

// WorkerHost is the side-effecting part of a worker start; OSWorkerHost is production, tests inject a fake.
type WorkerHost interface {
	// ListNames is a names-only listing of dir (no content is read). A missing directory is an empty list.
	ListNames(dir string) ([]string, error)
	// EnsureTmp creates /tmp/cw-<w> mode 0700 when absent, then applies CheckWorkerTmp.
	EnsureTmp(p string, uid uint32) error
	// PinConfig checks the worker's CLAUDE_CONFIG_DIR (a real 0700 directory of uid, created by the maintainer's setup) and makes
	// its settings.json exactly content (Q7 a).
	PinConfig(dir string, uid uint32, content string) error
	// FreeBytes is the space available to the Bridge's uid on the filesystem of dir (statfs).
	FreeBytes(dir string) (uint64, error)
	// Record writes the creation record of uuid (Q9) in r.Dir; a failure refuses the create.
	Record(r WorkerRecord, uuid string) error
}

// WorkerRecord is the creation record of Q9: one empty private file per session uuid the Bridge created through
// create_session under a worker root, in a Bridge-owned 0700 directory of the state directory. Only a recorded session gets
// the worker profile. The record survives a restart. A forged entry (a name that is not a uuid, a symlink, a foreign owner, a
// mode other than 0600, not a regular file) is ignored.
type WorkerRecord struct {
	Dir string
	UID uint32
	FS  FS // lstat seam; nil is OSFS
}

func (r WorkerRecord) fs() FS {
	if r.FS == nil {
		return OSFS{}
	}
	return r.FS
}

// Has reports whether uuid has a valid record. Every doubt is "no": the run then gets the read-only profile.
func (r WorkerRecord) Has(uuid string) bool {
	if !ValidUUID(uuid) || !validSettingsPath(r.Dir) || checkPrivateDir(r.fs(), r.Dir, "worker record directory", r.UID) != nil {
		return false
	}
	info, err := r.fs().Lstat(r.Dir + "/" + uuid)
	return err == nil && info.isRegular() && !info.isSymlink() && info.UID == r.UID && info.Mode.Perm() == 0o600 &&
		info.Mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) == 0
}

// SandboxTools are the commands the Bash sandbox needs on Linux (bubblewrap and socat). The worker start refuses when one is
// not an executable regular file in the child's fixed PATH (Q2: no run without the sandbox).
var SandboxTools = []string{"bwrap", "socat"}

// CheckSandboxTools reports the first sandbox command missing from the child PATH, through the lstat seam. A symlink is
// resolved by the caller's FS only if it chooses to; OSFS refuses one, which is the strict reading.
func CheckSandboxTools(fsys FS, childPath string) error {
	if childPath == "" {
		childPath = defaultChildPath
	}
	for _, tool := range SandboxTools {
		found := false
		for _, dir := range strings.Split(childPath, ":") {
			info, err := fsys.Lstat(dir + "/" + tool)
			if err == nil && info.isRegular() && info.Mode.Perm()&0o111 != 0 && info.Mode.Perm()&0o022 == 0 {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("claudecode: the Bash sandbox needs %s in the child PATH (an executable regular file, not group or other writable)", tool)
		}
	}
	return nil
}

// sandboxServiceUID is the service user's uid (the Bridge's own); a variable for the tests. (RED stub: only the variable exists.)
var sandboxServiceUID = uint32(os.Getuid())
