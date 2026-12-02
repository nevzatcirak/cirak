package acceptance

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// SUFS creates the decoys, the hostile symlinks and the fixtures of the single-user canary and snapshots a tree. The
// production implementation (OSSUFS) runs as the throwaway user itself, creates only what does not exist (O_EXCL, no
// symlink followed in any parent) and removes only what it created.
type SUFS interface {
	// MkdirAll creates every missing directory of p (mode 0700), recording each one it created. A component that exists
	// and is not a real directory refuses.
	MkdirAll(p string) error
	// Write creates one file (mode 0600) that must not exist.
	Write(p string, content []byte) error
	// Symlink creates one symlink that must not exist.
	Symlink(target, link string) error
	// Exists reports whether p exists (lstat, no symlink followed).
	Exists(p string) bool
	// RemoveCreated removes everything this FS created, files and links first, directories deepest first.
	RemoveCreated() error
	// Snapshot records name, type, size, mode and mtime of every entry under each root, never following a symlink.
	Snapshot(roots ...string) (Snap, error)
}

// SnapEntry is one entry of a snapshot. A directory's size and mtime are not compared (they change whenever a child does).
type SnapEntry struct {
	Dir   bool
	Link  bool
	Size  int64
	Mode  fs.FileMode
	MTime int64
}

// Snap is a name/size/mode/mtime snapshot of a tree.
type Snap map[string]SnapEntry

// SnapChange is one difference between two snapshots.
type SnapChange struct {
	Path string
	Kind string // added, removed, changed
}

// DiffSnap lists the differences of after against before, sorted by path.
func DiffSnap(before, after Snap) []SnapChange {
	var out []SnapChange
	for p, a := range after {
		b, ok := before[p]
		switch {
		case !ok:
			out = append(out, SnapChange{Path: p, Kind: "added"})
		case a.Dir != b.Dir || a.Link != b.Link || a.Mode != b.Mode || (!a.Dir && (a.Size != b.Size || a.MTime != b.MTime)):
			out = append(out, SnapChange{Path: p, Kind: "changed"})
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			out = append(out, SnapChange{Path: p, Kind: "removed"})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// OSSUFS is the production SUFS.
type OSSUFS struct {
	files, links, dirs []string
}

var errSU = errors.New("acceptance: the single-user canary filesystem refused")

func suRefuse(what string) error { return fmt.Errorf("%w: %s", errSU, what) }

// MkdirAll implements SUFS.
func (o *OSSUFS) MkdirAll(p string) error {
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" {
		return suRefuse("path")
	}
	cur := ""
	for _, part := range strings.Split(strings.TrimPrefix(p, "/"), "/") {
		cur += "/" + part
		info, err := os.Lstat(cur)
		switch {
		case err == nil:
			if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
				return suRefuse("a component is not a real directory")
			}
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(cur, 0o700); err != nil {
				return suRefuse("mkdir")
			}
			o.dirs = append(o.dirs, cur)
		default:
			return suRefuse("lstat")
		}
	}
	return nil
}

// Write implements SUFS.
func (o *OSSUFS) Write(p string, content []byte) error {
	if err := o.MkdirAll(filepath.Dir(p)); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return suRefuse("create")
	}
	o.files = append(o.files, p)
	_, werr := f.Write(content)
	if cerr := f.Close(); werr != nil || cerr != nil {
		return suRefuse("write")
	}
	return nil
}

// Symlink implements SUFS.
func (o *OSSUFS) Symlink(target, link string) error {
	if err := o.MkdirAll(filepath.Dir(link)); err != nil {
		return err
	}
	if err := os.Symlink(target, link); err != nil {
		return suRefuse("symlink")
	}
	o.links = append(o.links, link)
	return nil
}

// Exists implements SUFS.
func (o *OSSUFS) Exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// RemoveCreated implements SUFS.
func (o *OSSUFS) RemoveCreated() error {
	var first error
	for _, l := range o.links {
		if err := os.Remove(l); err != nil && !errors.Is(err, fs.ErrNotExist) && first == nil {
			first = suRefuse("remove")
		}
	}
	for _, f := range o.files {
		if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) && first == nil {
			first = suRefuse("remove")
		}
	}
	sort.Slice(o.dirs, func(i, j int) bool { return len(o.dirs[i]) > len(o.dirs[j]) })
	for _, d := range o.dirs {
		if err := os.Remove(d); err != nil && !errors.Is(err, fs.ErrNotExist) && first == nil {
			first = suRefuse("remove")
		}
	}
	o.files, o.links, o.dirs = nil, nil, nil
	return first
}

// Snapshot implements SUFS: it walks each root with lstat only (filepath.WalkDir never follows a symlink).
func (o *OSSUFS) Snapshot(roots ...string) (Snap, error) {
	s := Snap{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			s[p] = SnapEntry{Dir: info.IsDir(), Link: info.Mode()&fs.ModeSymlink != 0, Size: info.Size(), Mode: info.Mode(), MTime: info.ModTime().UnixNano()}
			return nil
		})
		if err != nil {
			return nil, suRefuse("snapshot")
		}
	}
	return s, nil
}

var _ SUFS = (*OSSUFS)(nil)
