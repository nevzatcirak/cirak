//go:build !linux && !darwin

package claudewire

import "errors"

// freeBytes is not available: the worker start fails closed.
func freeBytes(string) (uint64, error) {
	return 0, errors.New("claudecode: free space is not measurable on this platform")
}
