package loginstate

import (
	"errors"
	"os"
	"syscall"
	"time"
)

// ErrBusy: another process held the state's lock for longer than lockWait.
var ErrBusy = errors.New("login_state_busy")

// lockWait is how long a writer waits for the other process: each holds the lock for one read-change-write, so a longer wait means something is wrong.
const lockWait = 3 * time.Second

// syncDir makes a rename durable (a variable so that a test can see it called).
var syncDir = realSyncDir

func realSyncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// flock takes the exclusive inter-process lock (flock on `<state file>.lock`, a private file in the state's directory) that makes every read-change-write of the file whole between the
// gate and a shell (FIX-2197): without it a write that began before a `reset` could land after it and put the old record back. It returns its release.
func (s *Store) flock() (func(), error) {
	f, err := os.OpenFile(s.Path+".lock", os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, ErrBusy
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() || fi.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		f.Close()
		return nil, ErrBusy
	}
	deadline := time.Now().Add(lockWait)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
			f.Close()
			return nil, ErrBusy
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, ErrBusy
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// lock is the process lock and the inter-process one; the release undoes both.
func (s *Store) lock() (func(), error) {
	s.mu.Lock()
	un, err := s.flock()
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	return func() { un(); s.mu.Unlock() }, nil
}
