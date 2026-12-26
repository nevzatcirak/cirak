//go:build unix

package oauthstore

import (
	"os"
	"syscall"
	"time"
)

// lockFile takes the exclusive inter-process lock (flock on a lock file in the store's private directory) and returns its release. It waits at most lockWait: the command line and the Bridge
// are the only writers and each holds the lock for one write, so a longer wait means something is wrong and the caller gets ErrBusy instead of hanging.
func lockFile(path string, wait time.Duration) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|noFollow, 0o600)
	if err != nil {
		return nil, ErrNotPrivate
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() || !ownedByMe(fi) {
		f.Close()
		return nil, ErrNotPrivate
	}
	deadline := time.Now().Add(wait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
			f.Close()
			return nil, err
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, ErrBusy
		}
		time.Sleep(5 * time.Millisecond)
	}
}
