//go:build linux

package wslife

import "syscall"

func syscallUmask(m int) int { return syscall.Umask(m) }
