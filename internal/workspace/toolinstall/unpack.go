package toolinstall

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// The bounds of one unpacked archive: the biggest toolchain of the manifest unpacks to about 0.4 GB; a hostile archive that expands without end is stopped here.
var (
	maxUnpackedBytes int64 = 3 << 30
	maxEntries             = 200000
)

var errArchive = errors.New("the archive cannot be unpacked safely")

// cleanName splits an archive name into its parts: no absolute path, no `..`, no control byte; empty and `.` parts are dropped.
func cleanName(name string) ([]string, bool) {
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\\") {
		return nil, false
	}
	for _, c := range []byte(name) {
		if c < 0x20 || c == 0x7f {
			return nil, false
		}
	}
	var parts []string
	for _, p := range strings.Split(name, "/") {
		switch p {
		case "", ".":
		case "..":
			return nil, false
		default:
			parts = append(parts, p)
		}
	}
	return parts, true
}

// unpackTarGz unpacks the gzip-compressed tar at src into the existing directory dest, dropping strip leading path components, through an os.Root: nothing can be written outside
// dest, whatever the archive says. It refuses an absolute or `..` name, a link that leaves dest, a device, a fifo, more than maxEntries entries and more than maxUnpackedBytes bytes.
// The owner bits do not survive: the setuid, setgid and sticky bits are dropped and group and others never get write permission.
func unpackTarGz(src, dest string, strip int) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("%w: %v", errArchive, err)
	}
	defer gz.Close()
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	tr := tar.NewReader(gz)
	var total int64
	entries := 0
	var links []pendingLink
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return makeLinks(root, links)
		}
		if err != nil {
			return fmt.Errorf("%w: %v", errArchive, err)
		}
		if h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if entries++; entries > maxEntries {
			return fmt.Errorf("%w: too many entries", errArchive)
		}
		parts, ok := cleanName(h.Name)
		if !ok {
			return fmt.Errorf("%w: a bad name", errArchive)
		}
		if len(parts) <= strip {
			continue // the top directory itself
		}
		rel := path.Join(parts[strip:]...)
		perm := fs.FileMode(h.Mode).Perm() &^ 0o022
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(rel, 0o755); err != nil {
				return err
			}
			if err := root.Chmod(rel, perm|0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if total += h.Size; total > maxUnpackedBytes {
				return fmt.Errorf("%w: over the size bound", errArchive)
			}
			if err := root.MkdirAll(path.Dir(rel), 0o755); err != nil {
				return err
			}
			out, err := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			if err == nil {
				err = out.Chmod(perm | 0o600)
			}
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			t := h.Linkname
			if t == "" || strings.HasPrefix(t, "/") || strings.ContainsAny(t, "\x00\\") {
				return fmt.Errorf("%w: a link that leaves the tree", errArchive)
			}
			if res := path.Join(path.Dir(rel), t); res == ".." || strings.HasPrefix(res, "../") {
				return fmt.Errorf("%w: a link that leaves the tree", errArchive)
			}
			links = append(links, pendingLink{rel, t}) // made last, and checked as a whole (below): a link may pass through another link
		case tar.TypeLink:
			tp, ok := cleanName(h.Linkname)
			if !ok || len(tp) <= strip {
				return fmt.Errorf("%w: a hard link that leaves the tree", errArchive)
			}
			if err := root.MkdirAll(path.Dir(rel), 0o755); err != nil {
				return err
			}
			if err := root.Link(path.Join(tp[strip:]...), rel); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: an entry that is not a file, a directory or a link", errArchive)
		}
	}
}

type pendingLink struct{ rel, target string }

// makeLinks creates the symbolic links of an archive after everything else, then checks every one of them against the finished tree: each target is resolved component by component, through
// the links that exist (a chain `a -> ..` then `e -> a/..` is followed), and none may reach above the root of the tree, point at an absolute path or loop. `..` itself is allowed: a real
// toolchain has `bin/npm -> ../lib/node_modules/npm/bin/npm-cli.js`. A link to something that is not there is allowed (it dangles, it leaves nothing).
func makeLinks(root *os.Root, links []pendingLink) error {
	for _, l := range links {
		if err := root.MkdirAll(path.Dir(l.rel), 0o755); err != nil {
			return err
		}
		if err := root.Symlink(l.target, l.rel); err != nil {
			return err
		}
	}
	for _, l := range links {
		if !staysInside(root, append(strings.Split(path.Dir(l.rel), "/"), strings.Split(l.target, "/")...)) {
			return fmt.Errorf("%w: a link that leaves the tree", errArchive)
		}
	}
	return nil
}

func staysInside(root *os.Root, queue []string) bool {
	var cur []string
	for hops := 0; len(queue) > 0; {
		c := queue[0]
		queue = queue[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			if len(cur) == 0 {
				return false
			}
			cur = cur[:len(cur)-1]
			continue
		}
		next := append(append([]string(nil), cur...), c)
		name := path.Join(next...)
		if fi, err := root.Lstat(name); err == nil && fi.Mode()&os.ModeSymlink != 0 {
			if hops++; hops > 40 {
				return false
			}
			t, err := root.Readlink(name)
			if err != nil || t == "" || strings.HasPrefix(t, "/") {
				return false
			}
			queue = append(strings.Split(t, "/"), queue...) // cur stays the directory the link is in
			continue
		}
		cur = next
	}
	return true
}
