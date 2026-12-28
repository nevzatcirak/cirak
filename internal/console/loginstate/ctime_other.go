//go:build !linux && !darwin

package loginstate

import "syscall"

func ctimeOf(*syscall.Stat_t) int64 { return 0 }
