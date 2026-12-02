//go:build darwin

package claudecode

import (
	"syscall"
	"time"
)

func statMTime(st *syscall.Stat_t) time.Time {
	return time.Unix(int64(st.Mtimespec.Sec), int64(st.Mtimespec.Nsec))
}
