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
