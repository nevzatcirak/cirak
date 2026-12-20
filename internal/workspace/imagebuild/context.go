package imagebuild

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// The build context (ADR-038 A1 3.2): a COPY of the repository at the workspace's commit, in a directory owned by the Bridge's build user, with no Cirak secret in it.
// Two rules decide what is copied: an ALLOWLIST of kinds (regular files and directories only: never a link, a pipe, a socket or a device) and a DENYLIST of names (the
// secret and credential names, compared after the name is normalised), plus a scan of every copied file's content for the shapes of a private key or a token. A path the
// Bridge protects (a token file, a gh_dir) is never copied, and neither is a hard link to one (or to a file inside a protected directory).

const maxOmitted = 1000

// ManifestFile is one copied file.
type ManifestFile struct {
	Path   string // slash separated, relative, clean
	Size   int64
	Exec   bool
	SHA256 string
}

// Manifest is what was copied: the files in path order, what was left out, and the digest of the context (names, modes and contents; never times or owners).
type Manifest struct {
	Files   []ManifestFile
	Omitted []string // paths left out (denylist, allowlist, protected), at most maxOmitted
	Digest  string
	Bytes   int64
}

var (
	deniedNames = map[string]bool{
		".env": true, ".netrc": true, "_netrc": true, ".npmrc": true, ".pypirc": true, ".git-credentials": true, ".htpasswd": true, "credentials": true, "credentials.json": true,
		".dockercfg": true, "id_rsa": true, "id_dsa": true, "id_ecdsa": true, "id_ed25519": true, "token": true, "secrets.json": true, "secret.txt": true,
		".envrc": true, ".vault-token": true, "kubeconfig": true, ".terraformrc": true, ".s3cfg": true, ".boto": true, ".claude.json": true,
	}
	deniedSuffixes = []string{".pem", ".key", ".p12", ".pfx", ".jks", ".kdbx", ".password", ".token"}
	deniedDirs     = map[string]bool{".git": true, ".ssh": true, ".aws": true, ".gnupg": true, ".docker": true, ".kube": true, "gh_dir": true, ".claude": true}
	// deniedDirPaths are directories named by two path elements, denied at any depth (compared normalised, slash separated).
	deniedDirPaths = []string{".config/gh", ".config/cirak", ".config/opencode", ".local/share/opencode"}
	secretShapes   = []*regexp.Regexp{
		regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`),
		regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{36,}`),
		regexp.MustCompile(`github_pat_[A-Za-z0-9_]{22,}`),
		regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]{20,}`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	}
)

// normName is the form a name is compared in: lower case, without the trailing dots and spaces some file systems ignore.
func normName(n string) string { return strings.TrimRight(strings.ToLower(n), ". ") }

func nameDenied(name string) bool {
	n := normName(name)
	if deniedNames[n] || strings.HasPrefix(n, ".env.") || deniedDirs[n] {
		return true
	}
	for _, s := range deniedSuffixes {
		if strings.HasSuffix(n, s) {
			return true
		}
	}
	return false
}

// dirPathDenied is true when the directory at rel (slash separated) is, or ends in, one of deniedDirPaths.
func dirPathDenied(rel string) bool {
	n := "/" + normName(rel)
	for _, p := range deniedDirPaths {
		if strings.HasSuffix(n, "/"+p) {
			return true
		}
	}
	return false
}

func safeName(n string) bool {
	if n == "" || len(n) > 255 || !utf8.ValidString(n) || n == "." || n == ".." {
		return false
	}
	for _, c := range n {
		if c < 0x20 || c == 0x7f || c == '\\' || c == '/' {
			return false
		}
	}
	return true
}

type fileID struct{ dev, ino uint64 }

func idOf(fi os.FileInfo) (fileID, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileID{}, false
	}
	return fileID{uint64(st.Dev), uint64(st.Ino)}, true
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// realOrSelf resolves links when the path exists, so a protected path and a source that reach each other through a link still compare equal.
func realOrSelf(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

type copier struct {
	src, dst  string
	lim       Limits
	protPaths []string
	protIDs   map[fileID]bool
	root      *os.Root // the source, opened once: every directory read and file open goes through it
	m         Manifest
	omitted   int
}

func (c *copier) omit(rel string) {
	c.omitted++
	if len(c.m.Omitted) < maxOmitted {
		c.m.Omitted = append(c.m.Omitted, rel)
	}
}

// CopyContext copies the allowed files of src into the new or empty 0700 directory dst and returns the manifest. protected are absolute paths the Bridge never lets into a
// context: a source that is or lies inside one is refused, a file at or under one is left out, and so is a hard link to one or to a file inside one (the protected directory is walked, bounded; past the bound the copy is refused). A refused copy removes what it wrote.
func CopyContext(src, dst string, protected []string, lim Limits) (m Manifest, err error) {
	if !filepath.IsAbs(src) || !filepath.IsAbs(dst) || filepath.Clean(src) != src || filepath.Clean(dst) != dst {
		return m, fmt.Errorf("%w: the source and the destination must be absolute clean paths", ErrContext)
	}
	si, err := os.Lstat(src)
	if err != nil || !si.IsDir() {
		return m, fmt.Errorf("%w: the source is not a directory", ErrContext)
	}
	rsrc := realOrSelf(src)
	c := &copier{src: src, dst: dst, lim: lim, protIDs: map[fileID]bool{}}
	for _, p := range protected {
		if !filepath.IsAbs(p) {
			return m, fmt.Errorf("%w: a protected path is not absolute", ErrContext)
		}
		p = filepath.Clean(p)
		rp := realOrSelf(p)
		if within(rsrc, rp) || within(src, p) {
			return m, fmt.Errorf("%w: the source is, or lies inside, a protected path", ErrContext)
		}
		c.protPaths = append(c.protPaths, p, rp)
		if fi, e := os.Lstat(rp); e == nil {
			switch {
			case fi.Mode().IsRegular():
				if id, ok := idOf(fi); ok {
					c.protIDs[id] = true
				}
			case fi.IsDir():
				if err := c.protectDir(rp); err != nil {
					return m, err
				}
			}
		}
	}
	rdst := realOrSelf(filepath.Dir(dst))
	if within(filepath.Join(rdst, filepath.Base(dst)), rsrc) {
		return m, fmt.Errorf("%w: the destination lies inside the source", ErrContext)
	}
	created := false
	switch di, e := os.Lstat(dst); {
	case e == nil:
		if !di.IsDir() || di.Mode()&os.ModeSymlink != 0 {
			return m, fmt.Errorf("%w: the destination is not a plain directory", ErrContext)
		}
		if es, _ := os.ReadDir(dst); len(es) != 0 {
			return m, fmt.Errorf("%w: the destination is not empty", ErrContext)
		}
		if di.Mode().Perm()&0o077 != 0 {
			return m, fmt.Errorf("%w: the destination is reachable by others", ErrContext)
		}
	case os.IsNotExist(e):
		if e := os.Mkdir(dst, 0o700); e != nil {
			return m, fmt.Errorf("%w: the destination cannot be made", ErrContext)
		}
		created = true
	default:
		return m, fmt.Errorf("%w: the destination cannot be read", ErrContext)
	}
	defer func() {
		if err != nil {
			if es, e := os.ReadDir(dst); e == nil {
				for _, x := range es {
					_ = os.RemoveAll(filepath.Join(dst, x.Name()))
				}
			}
			if created {
				_ = os.Remove(dst)
			}
			m = Manifest{}
		}
	}()
	root, err := os.OpenRoot(src)
	if err != nil {
		return m, fmt.Errorf("%w: the source cannot be opened", ErrContext)
	}
	defer root.Close()
	c.root = root
	if err = c.walk("", false, si); err != nil {
		return m, err
	}
	sort.Slice(c.m.Files, func(i, j int) bool { return c.m.Files[i].Path < c.m.Files[j].Path })
	sort.Strings(c.m.Omitted)
	c.m.Digest = contextDigest(c.m.Files)
	return c.m, nil
}

// maxProtectedWalk bounds the walk of one protected directory: a directory with more entries is refused, never half checked.
var maxProtectedWalk = 100000

// protectDir records the device and inode of every regular file under a protected directory, so a hard link to one of them is left out of the context. The walk does not
// follow a link; an unreadable entry or too many entries refuses the copy (the check would be incomplete).
func (c *copier) protectDir(dir string) error {
	n := 0
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n++; n > maxProtectedWalk {
			return errProtectedWalk
		}
		if d.Type().IsRegular() {
			fi, e := d.Info()
			if e != nil {
				return e
			}
			if id, ok := idOf(fi); ok {
				c.protIDs[id] = true
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: a protected directory could not be checked completely", ErrContext)
	}
	return nil
}

var errProtectedWalk = errors.New("too many entries")

// afterList is a test seam: called after a directory was listed and before its entries are visited (nil in production).
var afterList func(rel string)

// readDir lists the directory at rel (slash separated, "" is the root) THROUGH the root handle, so no component of the path is followed out of the source, and only if it is
// still the directory the walk saw (want): a directory swapped for a link after it was listed is refused.
func (c *copier) readDir(rel string, want os.FileInfo) ([]os.DirEntry, error) {
	name := "."
	if rel != "" {
		name = rel
	}
	f, err := c.root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.IsDir() || (want != nil && !os.SameFile(st, want)) {
		return nil, errors.New("the directory changed")
	}
	return f.ReadDir(-1)
}

func (c *copier) walk(rel string, denied bool, want os.FileInfo) error {
	es, err := c.readDir(rel, want)
	if err != nil {
		return fmt.Errorf("%w: a directory cannot be read", ErrContext)
	}
	if afterList != nil {
		afterList(rel)
	}
	for _, e := range es {
		name := e.Name()
		r := name
		if rel != "" {
			r = rel + "/" + name
		}
		fi, err := e.Info()
		if err != nil {
			return fmt.Errorf("%w: an entry cannot be read", ErrContext)
		}
		mode := fi.Mode()
		switch {
		case denied:
			if !mode.IsDir() {
				c.omit(r)
			} else if err := c.walk(r, true, fi); err != nil {
				return err
			}
		case !safeName(name):
			c.omit(r)
		case mode.IsDir():
			if nameDenied(name) || dirPathDenied(r) || c.protected(filepath.Join(c.src, filepath.FromSlash(r))) {
				if err := c.walk(r, true, fi); err != nil {
					return err
				}
				continue
			}
			if err := c.walk(r, false, fi); err != nil {
				return err
			}
		case !mode.IsRegular():
			c.omit(r) // a link, a pipe, a socket, a device
		case nameDenied(name) || c.protected(filepath.Join(c.src, filepath.FromSlash(r))) || c.isProtectedFile(fi):
			c.omit(r)
		default:
			if err := c.copyFile(r, fi); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *copier) protected(abs string) bool {
	for _, p := range c.protPaths {
		if abs == p || within(abs, p) {
			return true
		}
	}
	return false
}

func (c *copier) isProtectedFile(fi os.FileInfo) bool {
	id, ok := idOf(fi)
	return ok && c.protIDs[id]
}

func (c *copier) copyFile(rel string, fi os.FileInfo) error {
	if len(c.m.Files)+1 > c.lim.MaxFiles {
		return fmt.Errorf("%w: more than %d files", ErrLimits, c.lim.MaxFiles)
	}
	if fi.Size() > c.lim.MaxFileBytes {
		return fmt.Errorf("%w: %s is over %d bytes", ErrLimits, clip(rel), c.lim.MaxFileBytes)
	}
	if c.m.Bytes+fi.Size() > c.lim.MaxContextBytes {
		return fmt.Errorf("%w: the context is over %d bytes", ErrLimits, c.lim.MaxContextBytes)
	}
	f, err := c.root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fmt.Errorf("%w: a file cannot be opened", ErrContext)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(st, fi) {
		return fmt.Errorf("%w: a file changed while it was copied", ErrContext)
	}
	data, err := io.ReadAll(io.LimitReader(f, c.lim.MaxFileBytes+1))
	if err != nil || int64(len(data)) > c.lim.MaxFileBytes {
		return fmt.Errorf("%w: %s is over %d bytes", ErrLimits, clip(rel), c.lim.MaxFileBytes)
	}
	for _, re := range secretShapes {
		if re.Match(data) {
			return fmt.Errorf("%w: %s", ErrSecretInContext, clip(rel))
		}
	}
	exec := st.Mode().Perm()&0o111 != 0
	out := filepath.Join(c.dst, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return fmt.Errorf("%w: the copy cannot be written", ErrContext)
	}
	w, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("%w: the copy cannot be written", ErrContext)
	}
	if _, err := w.Write(data); err != nil {
		_ = w.Close()
		return fmt.Errorf("%w: the copy cannot be written", ErrContext)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("%w: the copy cannot be written", ErrContext)
	}
	sum := sha256.Sum256(data)
	c.m.Files = append(c.m.Files, ManifestFile{Path: rel, Size: int64(len(data)), Exec: exec, SHA256: hex.EncodeToString(sum[:])})
	c.m.Bytes += int64(len(data))
	return nil
}

// contextDigest covers names, modes (the executable bit) and contents, in path order: never a time, an owner or an omitted file.
func contextDigest(files []ManifestFile) string {
	s := sha256.New()
	put := func(b []byte) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(b)))
		s.Write(n[:])
		s.Write(b)
	}
	put([]byte("cirak-build-context-v1"))
	put([]byte(fmt.Sprint(len(files))))
	for _, f := range files {
		put([]byte(f.Path))
		if f.Exec {
			put([]byte("x"))
		} else {
			put([]byte("-"))
		}
		put([]byte(f.SHA256))
	}
	return hex.EncodeToString(s.Sum(nil))
}

// WriteTar writes the manifest's files from dir as a tar: sorted, regular entries only, owner 0:0 without names, time zero, mode 0644 or 0755. A file that is not in the
// manifest is never written, and a file whose content changed since the copy is refused.
func WriteTar(w io.Writer, dir string, m Manifest) error {
	tw := tar.NewWriter(w)
	for _, f := range m.Files {
		if f.Path == "" || strings.HasPrefix(f.Path, "/") || filepath.ToSlash(filepath.Clean(f.Path)) != f.Path || strings.HasPrefix(f.Path, "../") {
			return fmt.Errorf("%w: a manifest path is not clean", ErrContext)
		}
		fh, err := os.OpenFile(filepath.Join(dir, filepath.FromSlash(f.Path)), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return fmt.Errorf("%w: a copied file is missing", ErrContext)
		}
		data, err := io.ReadAll(io.LimitReader(fh, f.Size+1))
		_ = fh.Close()
		sum := sha256.Sum256(data)
		if err != nil || int64(len(data)) != f.Size || !bytes.Equal([]byte(hex.EncodeToString(sum[:])), []byte(f.SHA256)) {
			return fmt.Errorf("%w: a copied file changed", ErrContext)
		}
		mode := int64(0o644)
		if f.Exec {
			mode = 0o755
		}
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f.Path, Size: f.Size, Mode: mode, Uid: 0, Gid: 0, ModTime: time.Unix(0, 0), Format: tar.FormatPAX}); err != nil {
			return err
		}
		if _, err := tw.Write(data); err != nil {
			return err
		}
	}
	return tw.Close()
}
