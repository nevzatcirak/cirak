//go:build linux

package docker

import "syscall"

func setUmask(m int) int { return syscall.Umask(m) }
