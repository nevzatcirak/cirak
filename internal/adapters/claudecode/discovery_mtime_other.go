//go:build unix && !linux && !darwin

package claudecode

import (
	"syscall"
	"time"
)

// statMTime: the modification time is a display value only; platforms without a known layout report none.
func statMTime(*syscall.Stat_t) time.Time { return time.Time{} }
