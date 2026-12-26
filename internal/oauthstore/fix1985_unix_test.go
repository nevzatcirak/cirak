//go:build unix

package oauthstore

import (
	"errors"
	"os"
	"syscall"
	"testing"
)

// The lock file must be a regular file of this user: a FIFO (or anything else) in its place is refused, not opened.
func TestAnIrregularLockFileIsRefused(t *testing.T) {
	s, path, _ := newStore(t)
	if err := syscall.Mkfifo(path+".lock", 0o600); err != nil {
		t.Skip("no fifo here:", err)
	}
	defer os.Remove(path + ".lock")
	if _, _, err := s.CreateClient([]string{tRedir}); !errors.Is(err, ErrNotPrivate) {
		t.Errorf("a fifo as the lock file: %v", err)
	}
}
