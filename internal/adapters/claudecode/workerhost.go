package claudecode

// ADR-035 slice S2: the host side of the worker profile. The per-worker temp directory (3.4 item 6), the Cirak-pinned
// settings.json of the worker's CLAUDE_CONFIG_DIR (Q7 a), the creation record of Q9 and the names-only listing of the
// lifecycle root. Nothing here reads a credential: settings.json is Cirak's own file, and the record holds no content.

import (
	"fmt"
	"io/fs"
	"os"
	"path"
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

// CheckSandboxTools checks that every sandbox command is an acceptable executable in the child PATH, through the lstat seam. A plain executable regular file that is not group or
// other writable is accepted as it always was. A symbolic link (Ubuntu ships /usr/bin/socat as a link to socat1) is accepted only through sandboxChain's rules: the chain is
// followed, bounded, and every link and the final target must be owned by root or the service user, the final target an executable regular file, not group or other writable,
// and every directory the walk passes through root-owned and not group or other writable. A refusal names the exact element. One function: the start (the executor) and the
// diagnostics (`cirak doctor`, `config check`) call this one.
func CheckSandboxTools(fsys FS, childPath string) error {
	if childPath == "" {
		childPath = defaultChildPath
	}
	for _, tool := range SandboxTools {
		found := false
		var refusal error
		for _, dir := range strings.Split(childPath, ":") {
			cand := dir + "/" + tool
			info, err := fsys.Lstat(cand)
			if err != nil {
				continue
			}
			if info.isRegular() && info.Mode.Perm()&0o111 != 0 && info.Mode.Perm()&0o022 == 0 {
				found = true
				break
			}
			if info.isSymlink() {
				if err := sandboxChain(fsys, cand); err != nil {
					if refusal == nil {
						refusal = err
					}
					continue
				}
				found = true
				break
			}
		}
		if !found {
			if refusal != nil {
				return fmt.Errorf("claudecode: the Bash sandbox needs %s in the child PATH and its symbolic link is refused: %w", tool, refusal)
			}
			return fmt.Errorf("claudecode: the Bash sandbox needs %s in the child PATH (an executable regular file, not group or other writable)", tool)
		}
	}
	return nil
}

// Readlinker is the optional second half of the FS seam: the target of a symbolic link. An FS without it cannot follow a link, so a link is refused (the strict reading).
type Readlinker interface {
	Readlink(path string) (string, error)
}

// maxSandboxHops bounds the symbolic links one sandbox tool may pass through (a link in the PATH directory, a link to the real binary, a directory link such as /bin).
const maxSandboxHops = 8

// sandboxTrustedOwner reports whether uid may own a link or the final target: root or the service user (this process).
func sandboxTrustedOwner(uid uint32) bool { return uid == 0 || uid == sandboxServiceUID }

// sandboxServiceUID is the service user's uid: the Bridge's own, which runs the check at start and in doctor. A variable for the tests.
var sandboxServiceUID = uint32(os.Geteuid())

// sandboxChain follows the symbolic link at cand component by component (so a link in a directory position, as /bin on a merged-usr system, is followed too) and returns a
// *PathFault naming the first element that breaks a rule, nil when the whole walk is acceptable. Rules: at most maxSandboxHops links; every link owned by root or the
// service user (a link's own mode bits are not meaningful); every directory the walk enters owned by root and not group or other writable; the final element an
// executable regular file owned by root or the service user and not group or other writable; a missing target is a refusal naming the link.
func sandboxChain(fsys FS, cand string) error {
	rl, ok := fsys.(Readlinker)
	if !ok {
		return faultAt(cand, "is a symbolic link and this filesystem seam cannot follow one", "")
	}
	queue := strings.Split(strings.TrimPrefix(cand, "/"), "/")
	cur := "/"
	if err := sandboxDirOK(fsys, "/"); err != nil {
		return err
	}
	hops := 0
	lastLink := cand
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			cur = path.Dir(cur)
			continue
		}
		next := path.Join(cur, name)
		info, err := fsys.Lstat(next)
		if err != nil {
			return faultAt(lastLink, "is a symbolic link whose target does not exist ("+next+")", "")
		}
		switch {
		case info.isSymlink():
			hops++
			if hops > maxSandboxHops {
				return faultAt(next, fmt.Sprintf("is past the limit of %d symbolic links (a loop?)", maxSandboxHops), "")
			}
			if !sandboxTrustedOwner(info.UID) {
				return faultAt(next, fmt.Sprintf("is a symbolic link owned by uid %d, not root or the service user", info.UID), "")
			}
			target, err := rl.Readlink(next)
			if err != nil || target == "" {
				return faultAt(next, "is a symbolic link that cannot be read", "")
			}
			lastLink = next
			if strings.HasPrefix(target, "/") {
				cur = "/"
			}
			queue = append(strings.Split(strings.TrimPrefix(target, "/"), "/"), queue...)
		case info.isDir():
			if len(queue) == 0 {
				return faultAt(next, "is a directory, not an executable file", "")
			}
			if err := sandboxDirOK(fsys, next); err != nil {
				return err
			}
			cur = next
		default:
			if len(queue) != 0 {
				return faultAt(next, "is not a directory", "")
			}
			switch {
			case !info.isRegular():
				return faultAt(next, "is not a regular file", "")
			case !sandboxTrustedOwner(info.UID):
				return faultAt(next, fmt.Sprintf("is owned by uid %d, not root or the service user", info.UID), "")
			case info.Mode.Perm()&0o111 == 0:
				return faultAt(next, "is not executable", "")
			case info.Mode.Perm()&0o022 != 0:
				return faultAt(next, "is group or other writable", "go-w")
			}
			return nil
		}
	}
	return faultAt(lastLink, "is a symbolic link that does not lead to a file", "")
}

// sandboxDirOK checks one directory of the walk: a real directory, owned by root, not group or other writable.
func sandboxDirOK(fsys FS, dir string) error {
	info, err := fsys.Lstat(dir)
	switch {
	case err != nil:
		return faultAt(dir, "cannot be inspected", "")
	case !info.isDir():
		return faultAt(dir, "is not a directory", "")
	case info.UID != 0:
		return faultAt(dir, fmt.Sprintf("is owned by uid %d, not root", info.UID), "")
	case info.Mode.Perm()&0o022 != 0:
		return faultAt(dir, "is group or other writable", "go-w")
	}
	return nil
}
