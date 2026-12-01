//go:build darwin

package main

import "golang.org/x/sys/unix"

// isTerminal reports whether the descriptor is a terminal (a real ioctl, so /dev/null is not one).
func isTerminal(fd int) bool {
	_, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	return err == nil
}
