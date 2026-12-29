//go:build unix

package history

import (
	"os"
	"syscall"
)

// ownedByMe says the directory belongs to the user this process runs as.
func ownedByMe(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int64(st.Uid) == int64(os.Geteuid())
}

// noFollow makes an open fail on a symbolic link instead of going through it.
const noFollow = syscall.O_NOFOLLOW

// ownFile says an opened day file is a plain file of this user with no other name (a hard link to another file would be written through its other name).
func ownFile(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && fi.Mode().IsRegular() && int64(st.Uid) == int64(os.Geteuid()) && st.Nlink == 1
}
