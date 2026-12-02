//go:build !linux

package execution

import "fmt"

type Ownership struct{}

func AcquireOwnership(string, []string) (*Ownership, error) {
	return nil, fmt.Errorf("writer ownership requires Linux; use read-only mode on this platform")
}
func (*Ownership) Close() {}

// SessionLocks is the lazy per-session ownership of root admission (ADR-029 A1); it needs Linux.
type SessionLocks struct{}

func OpenSessionLocks(string) (*SessionLocks, error) {
	return nil, fmt.Errorf("writer ownership requires Linux; use read-only mode on this platform")
}
func (*SessionLocks) Acquire(string) error {
	return fmt.Errorf("writer ownership requires Linux; use read-only mode on this platform")
}
func (*SessionLocks) AcquireClaude(string) error {
	return fmt.Errorf("writer ownership requires Linux; use read-only mode on this platform")
}
func (*SessionLocks) Close() {}
