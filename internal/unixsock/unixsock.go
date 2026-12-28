// Package unixsock: RED stub (FIX-SECOND-SERVE).
package unixsock

import "errors"

// ErrInUse is a socket a process answers on.
var ErrInUse = errors.New("socket in use")

// CheckStale: RED stub, every socket file is taken as stale.
func CheckStale(path, what string) error { return nil }
