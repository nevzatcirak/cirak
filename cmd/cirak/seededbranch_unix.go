//go:build unix

package main

import "syscall"

// noFollowNonBlock are the open flags of a file the container user owns: never a link at the last component, and never a wait for a FIFO's other end.
const noFollowNonBlock = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
