//go:build linux

package claudecode

import (
	"syscall"
	"time"
)

func statMTime(st *syscall.Stat_t) time.Time {
	return time.Unix(int64(st.Mtim.Sec), int64(st.Mtim.Nsec))
}
