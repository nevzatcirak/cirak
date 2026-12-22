package docker

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// OSWriteFile writes data into path without following a link: a file that does not exist is made (mode perm, never an existing name), a regular file that exists keeps its
// inode and is truncated and rewritten (so a bind mount of it stays the same file). Anything else at the path is refused.
func OSWriteFile(path string, data []byte, perm os.FileMode) error {
	flags := os.O_WRONLY | syscall.O_NOFOLLOW
	fi, err := os.Lstat(path)
	switch {
	case err == nil:
		if !fi.Mode().IsRegular() {
			return errors.New("not a regular file")
		}
		flags |= os.O_TRUNC
	case errors.Is(err, os.ErrNotExist):
		flags |= os.O_CREATE | os.O_EXCL
	default:
		return err
	}
	f, err := os.OpenFile(path, flags, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// OSCreateFile makes a file that does not exist: O_EXCL, never through a link, never over an existing name (a file, a link or a second name of another file is refused, not
// truncated). It is the write of the Claude login seed, which the CLI may later rewrite itself (C P3-3).
func OSCreateFile(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// maxPinnedSettings bounds what OSReadFile returns: the pinned settings.json is small.
const maxPinnedSettings = 1 << 20

// OSReadFile reads a regular file of the workspace's own directory (the pinned settings.json), never through a link and never more than maxPinnedSettings.
func OSReadFile(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxPinnedSettings {
		return nil, errors.New("not a readable regular file")
	}
	return io.ReadAll(io.LimitReader(f, maxPinnedSettings))
}
