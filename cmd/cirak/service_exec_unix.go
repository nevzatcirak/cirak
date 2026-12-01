//go:build unix

package main

import "syscall"

// serviceExec replaces the process with the Bridge for a foreground start.
func serviceExec(argv0 string, argv []string, env []string) error {
	return syscall.Exec(argv0, argv, env)
}
