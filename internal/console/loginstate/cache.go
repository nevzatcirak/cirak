package loginstate

import (
	"errors"
	"os"
	"syscall"
	"time"
)

// stamp is what tells that the file is the one that was read: its inode (every write is a rename of a new file, so a write always changes it), size and modification time.
type stamp struct {
	ino  uint64
	size int64
	mod  time.Time
	mode os.FileMode // a chmod changes neither the inode nor the time, and a file others can read is refused by Read
}

// ReadCached is Read for the hot path of the gate (LOGIN-L2b, the read on every request): one `Lstat` per call, and the file is read again only when its stamp changed. It never answers
// from a record that the file no longer holds: a `reset` of another process (a rename of a new file) changes the inode and is seen by the next call. A file that is missing is the draft
// record, as in Read. An error is never cached: the next call reads again, and an error is `ErrBadState`, which no caller reads as on.
func (s *Store) ReadCached() (Record, error) {
	if s == nil || s.Path == "" {
		return Record{}, ErrNoStateFile
	}
	fi, err := os.Lstat(s.Path)
	if errors.Is(err, os.ErrNotExist) {
		s.cmu.Lock()
		s.cached = nil
		s.cmu.Unlock()
		return Record{Version: 1, State: Draft}, nil
	}
	if err != nil {
		return Record{}, ErrBadState
	}
	st := stamp{size: fi.Size(), mod: fi.ModTime(), mode: fi.Mode()}
	if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
		st.ino = uint64(sys.Ino)
	}
	s.cmu.Lock()
	defer s.cmu.Unlock()
	if s.cached != nil && s.cached.st == st && fi.Mode().IsRegular() {
		return s.cached.rec, nil
	}
	r, err := s.Read()
	if err != nil {
		s.cached = nil
		return Record{}, err
	}
	s.cached = &cachedRecord{st: st, rec: r}
	return r, nil
}

type cachedRecord struct {
	st  stamp
	rec Record
}
