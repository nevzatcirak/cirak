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
	ctim int64       // the change time: a user cannot set it back, so an edit in place with the old modification time put back is seen
	uid  uint32      // the owner: a chown changes the ctime, which is in the stamp too, so this field alone is never what notices a change (review #2245, NITS-26); it is kept as a cheap second witness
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
		st.ino, st.ctim, st.uid = uint64(sys.Ino), ctimeOf(sys), sys.Uid
	}
	if !fi.Mode().IsRegular() { // a FIFO, a device or a link is no state: never opened, never cached
		s.cmu.Lock()
		s.cached = nil
		s.cmu.Unlock()
		return Record{}, ErrBadState
	}
	s.cmu.Lock()
	defer s.cmu.Unlock()
	if s.cached != nil && s.cached.st == st {
		return s.cached.rec, nil
	}
	if s.Place != nil { // the file changed: the chain above it may have too (FIX-2226)
		if perr := s.CheckPlace(*s.Place); perr != nil {
			s.cached = nil
			return Record{}, ErrBadState
		}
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
