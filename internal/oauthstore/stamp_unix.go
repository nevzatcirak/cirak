//go:build unix

package oauthstore

import (
	"os"
	"syscall"
)

const noFollow = syscall.O_NOFOLLOW

func stampOf(fi os.FileInfo) fileStamp {
	st := fileStamp{size: fi.Size(), mod: fi.ModTime()}
	if s, ok := fi.Sys().(*syscall.Stat_t); ok {
		st.ino = uint64(s.Ino)
	}
	return st
}
