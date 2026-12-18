package claudewire

// D81: the file store of the approved-extension set of one worker. The maintainer writes the approved file from the host CLI
// (`cirak claude extensions approve <w>`); the worker start reads it; a refused run writes only the observed file, the list `approve` shows as a
// diff. Both files are 0600 in a 0700 directory owned by the service user, written atomically and never followed through a symlink.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// ExtensionStore is the directory of the per-worker files.
type ExtensionStore struct {
	Dir string // <state>/claude-worker-extensions
	UID int    // the owner every directory and file must have
}

func (st ExtensionStore) path(worker string, observed bool) (string, error) {
	if !claudecode.ValidWorkerName(worker) || !claudecode.ValidWorkerPath(st.Dir) {
		return "", claudecode.ErrExtensionStore
	}
	if observed {
		return filepath.Join(st.Dir, worker+".observed.json"), nil
	}
	return filepath.Join(st.Dir, worker+".json"), nil
}

// Load reads the approved set (observed=false) or the observed list. A missing file is (empty, false, nil). A file that is a symlink, not a
// regular file, not 0600, not owned by UID, larger than 64 KiB, not strict JSON of this shape, or a directory that is not 0700 owned by UID, is an error.
func (st ExtensionStore) Load(worker string, observed bool) (claudecode.ExtensionSet, bool, error) {
	p, err := st.path(worker, observed)
	if err != nil {
		return claudecode.ExtensionSet{}, false, err
	}
	if err := st.checkDir(false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return claudecode.ExtensionSet{}, false, nil
		}
		return claudecode.ExtensionSet{}, false, err
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return claudecode.ExtensionSet{}, false, nil
	}
	if err != nil {
		return claudecode.ExtensionSet{}, false, claudecode.ErrExtensionStore
	}
	defer f.Close()
	fi, err := statOpened(f)
	if err != nil {
		return claudecode.ExtensionSet{}, false, claudecode.ErrExtensionStore
	}
	st2, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 || int(st2.Uid) != st.UID || fi.Size() > claudecode.MaxExtStoreBytes {
		return claudecode.ExtensionSet{}, false, claudecode.ErrExtensionStore
	}
	data, err := io.ReadAll(io.LimitReader(f, claudecode.MaxExtStoreBytes+1))
	if err != nil || len(data) > claudecode.MaxExtStoreBytes {
		return claudecode.ExtensionSet{}, false, claudecode.ErrExtensionStore
	}
	var set claudecode.ExtensionSet
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&set) != nil {
		return claudecode.ExtensionSet{}, false, claudecode.ErrExtensionStore
	}
	if _, err := dec.Token(); err != io.EOF {
		return claudecode.ExtensionSet{}, false, claudecode.ErrExtensionStore
	}
	if err := set.Valid(); err != nil {
		return claudecode.ExtensionSet{}, false, err
	}
	return set.Normalized(), true, nil
}

func (st ExtensionStore) checkDir(create bool) error {
	if !claudecode.ValidWorkerPath(st.Dir) {
		return claudecode.ErrExtensionStore
	}
	fi, err := os.Lstat(st.Dir)
	if errors.Is(err, os.ErrNotExist) && create {
		if err := os.MkdirAll(filepath.Dir(st.Dir), 0o700); err != nil {
			return claudecode.ErrExtensionStore
		}
		if err := os.Mkdir(st.Dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
			return claudecode.ErrExtensionStore
		}
		fi, err = os.Lstat(st.Dir)
	}
	if errors.Is(err, os.ErrNotExist) {
		return os.ErrNotExist
	}
	if err != nil {
		return claudecode.ErrExtensionStore
	}
	sys, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || !fi.IsDir() || fi.Mode().Perm() != 0o700 || int(sys.Uid) != st.UID {
		return claudecode.ErrExtensionStore
	}
	return nil
}

// Save writes the set atomically: a 0600 temporary file in the same directory, fsynced, renamed over the target. The directory is created 0700.
func (st ExtensionStore) Save(worker string, observed bool, set claudecode.ExtensionSet) error {
	p, err := st.path(worker, observed)
	if err != nil {
		return err
	}
	set = set.Normalized()
	if err := set.Valid(); err != nil {
		return err
	}
	if err := st.checkDir(true); err != nil {
		return err
	}
	data, err := json.Marshal(set)
	if err != nil {
		return claudecode.ErrExtensionStore
	}
	tmp, err := os.CreateTemp(st.Dir, "."+worker+"-*.tmp")
	if err != nil {
		return claudecode.ErrExtensionStore
	}
	name := tmp.Name()
	fail := func(e error) error {
		tmp.Close()
		os.Remove(name)
		return e
	}
	if err := tmp.Chmod(0o600); err != nil {
		return fail(claudecode.ErrExtensionStore)
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		return fail(claudecode.ErrExtensionStore)
	}
	if err := tmp.Sync(); err != nil {
		return fail(claudecode.ErrExtensionStore)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return claudecode.ErrExtensionStore
	}
	if err := os.Rename(name, p); err != nil {
		os.Remove(name)
		return claudecode.ErrExtensionStore
	}
	return nil
}

// statOpened is the Stat of the opened store file (a seam for the test of its error path).
var statOpened = func(f *os.File) (os.FileInfo, error) { return f.Stat() }
