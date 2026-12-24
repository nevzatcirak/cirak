// Package docker is ADR-038 slice W2: the Docker provider over the Engine API (create, start, stop, list, status), the rootless socket check, the ownership pin of the
// workspace directories and the disk quota or watermark. It speaks stdlib HTTP over the daemon's Unix socket (no Docker SDK), it is tested against a fake daemon only,
// and it never deletes anything: removal is W6, with a receipt, and an orphan is reported and left alone.
package docker

import "os"

// FileInfo is what the checks need of a path: its type and permission bits (os.ModeSocket, os.ModeSymlink, os.ModeDir, os.ModeSetgid) and its owner. Lstat never follows a link.
type FileInfo struct {
	Mode     os.FileMode
	UID, GID uint32
	Nlink    uint32 // the number of hard links (0 when the file system does not say)
	// Access and Default are the POSIX access lists of the path (W7-ACL, D103): nil is none. ACLUnknown is set when the list could not be read for a reason other than "there is none"
	// (a read error, an attribute that is not a list): a check that needs a list then refuses.
	Access, Default ACL
	ACLUnknown      bool
}

// FS is every file system fact and change of this package, behind an interface so the checks run against a fake (the production one is osfs_linux.go).
type FS interface {
	Lstat(path string) (FileInfo, error)
	Mkdir(path string, perm os.FileMode) error
	CreateFile(path string, perm os.FileMode) error // a new empty regular file: never an existing one, never through a link
	// SetACL writes the access list (def false) or the default list (def true) of a directory or file the Bridge owns, never through a link; the file system's mode bits follow its mask.
	SetACL(path string, def bool, a ACL) error
	Chmod(path string, mode os.FileMode) error
	RemoveAll(path string) error // W6: removes a tree without following links; the provider calls it only for `<state_dir>/<id>` after its own checks
	FreeBytes(path string) (uint64, error)
	Backing(path string) (fstype string, options []string, err error) // the file system holding path and its mount options
	// ACLSupported is nil when the file system holding path keeps POSIX access lists, and an error when it does not or cannot say (W7-ACL: the state directory needs them).
	ACLSupported(path string) error
}
