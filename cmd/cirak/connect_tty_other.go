//go:build !linux && !darwin

package main

// isTerminal is false where there is no terminal ioctl: the token is then never shown.
func isTerminal(int) bool { return false }
