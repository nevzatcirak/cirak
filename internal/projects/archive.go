package projects

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// PROJECT-REMOVE (D230 (3)): "on origin" cannot be trusted (the live case is a repository that no longer exists at GitHub), so before the entry goes the Bridge archives the clone: a bundle of every
// ref (branches, tags, the top stash), the diff of the tracked files against HEAD (staged and not) and the untracked files that the project does not ignore. The bundle is verified by git while it
// is restored into a scratch repository by git itself (`git bundle unbundle` reads and checks every object; `git bundle verify` alone looks at the header only), and the archive is read back from the
// disk by whoever writes it. Without that archive nothing is removed.

// ArchiveEmit hands one file of the archive to the writer of the archive.
type ArchiveEmit func(name string, r io.Reader) error

// Archiver writes the archive of the project `name` and returns its stamp. produce emits the files and returns the count of stashes; once the files are on the disk the writer calls verify with the
// path of the bundle it wrote (if it wrote one) and removes its own archive when that fails; a writer that finds the archive over its bound returns ErrArchiveOverBound.
type Archiver func(ctx context.Context, name string, produce func(emit ArchiveEmit) (stashes int, err error), verify func(ctx context.Context, bundle string) error) (stamp string, err error)

// ErrArchiveOverBound is the archive that would exceed its bound.
var ErrArchiveOverBound = errors.New("projects: the archive is over its bound")

var errArchive = errors.New("projects: the archive could not be made")

const maxStashLines = 64 << 10

// maxListBytes is the most of the list of untracked names that git prints that is read; a longer list is an archive over its bound (a variable so that a test can lower it).
var maxListBytes = 4 << 20

// gitSession is a private git home for one run of questions about the clone.
type gitSession struct {
	m    *Remover
	dest string
	home string
	// gitDir is Cirak's own git directory for the questions: its configuration and attributes are Cirak's (empty), and it reads the clone's objects, refs, index and stash log. Nothing the
	// clone's .git/config or .git/info/attributes names (a clean, smudge or process filter, an fsmonitor, an include) is ever read, so no program of it can run (FIX-2800-2, #2829 P1-1).
	gitDir string
	env    []string
}

func (m *Remover) openSession(dest string) (*gitSession, error) {
	home, err := os.MkdirTemp(m.cfg.RegistryDir, gitHomePrefix)
	if err != nil {
		return nil, err
	}
	gitConfig := filepath.Join(home, "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o600); err != nil {
		_ = os.RemoveAll(home) // Cirak's own temporary directory, created just above
		return nil, err
	}
	s := &gitSession{m: m, dest: dest, home: home, env: append(CloneEnv(home, gitConfig), "GIT_OPTIONAL_LOCKS=0", "GIT_ATTR_SOURCE="+emptyTreeID)}
	if s.gitDir, err = mirrorGitDir(dest, home); err != nil {
		_ = os.RemoveAll(home)
		return nil, err
	}
	return s, nil
}

// emptyTreeID is git's empty tree: as the attribute source it gives no attribute to any path (git 2.42 and newer; the clone's configuration, which could name a filter, is not read at all).
const emptyTreeID = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// The bounds of the copy of the clone's git directory: the index and the shared indexes are the largest, the refs the most numerous.
const (
	mirrorFileMax    = 512 << 20
	mirrorEntriesMax = 200000
	mirrorDepthMax   = 32
)

// mirrorGitDir makes Cirak's own git directory under home for the clone at dest: its own empty configuration and attributes, the clone's objects by an alternates line, and a copy of HEAD, the
// index (and its shared indexes), packed-refs, shallow, refs/ and the log of the stash, each read through an os.Root and only as a regular file or directory (a link is not followed or copied).
func mirrorGitDir(dest, home string) (string, error) {
	gd := filepath.Join(home, "gitdir")
	for _, d := range []string{"", "info", "objects", filepath.Join("objects", "info"), "refs", "logs"} {
		if err := os.MkdirAll(filepath.Join(gd, d), 0o700); err != nil {
			return "", err
		}
	}
	for name, body := range map[string]string{
		"config":                            "[core]\n\trepositoryformatversion = 0\n\tbare = false\n",
		filepath.Join("info", "attributes"): "",
		filepath.Join("objects", "info", "alternates"): filepath.Join(dest, ".git", "objects") + "\n",
	} {
		if err := os.WriteFile(filepath.Join(gd, name), []byte(body), 0o600); err != nil {
			return "", err
		}
	}
	root, err := os.OpenRoot(filepath.Join(dest, ".git"))
	if err != nil {
		return "", err
	}
	defer root.Close()
	entries := 0
	for _, f := range []string{"HEAD", "index", "packed-refs", "shallow", filepath.Join("logs", "refs", "stash")} {
		if err := mirrorEntry(root, f, gd, &entries, 0); err != nil {
			return "", err
		}
	}
	if err := mirrorEntry(root, "refs", gd, &entries, 0); err != nil {
		return "", err
	}
	if ds, err := fs.ReadDir(root.FS(), "."); err == nil {
		for _, d := range ds {
			if strings.HasPrefix(d.Name(), "sharedindex.") {
				if err := mirrorEntry(root, d.Name(), gd, &entries, 0); err != nil {
					return "", err
				}
			}
		}
	}
	return gd, nil
}

// mirrorEntry copies rel (a regular file, or a directory with what is below it) from the clone's git directory to the same place under gd. A missing entry is nothing; a link, a device or
// anything else is refused.
func mirrorEntry(root *os.Root, rel, gd string, entries *int, depth int) error {
	fi, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if *entries++; *entries > mirrorEntriesMax || depth > mirrorDepthMax {
		return errArchive
	}
	dst := filepath.Join(gd, rel)
	switch {
	case fi.IsDir():
		if err := os.MkdirAll(dst, 0o700); err != nil {
			return err
		}
		ds, err := fs.ReadDir(root.FS(), rel)
		if err != nil {
			return err
		}
		for _, d := range ds {
			if err := mirrorEntry(root, filepath.Join(rel, d.Name()), gd, entries, depth+1); err != nil {
				return err
			}
		}
		return nil
	case fi.Mode().IsRegular():
		if fi.Size() > mirrorFileMax {
			return errArchive
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		in, err := root.Open(rel)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		_, cerr := io.Copy(out, io.LimitReader(in, mirrorFileMax))
		if err := out.Close(); cerr == nil {
			cerr = err
		}
		return cerr
	}
	return errArchive
}

func (s *gitSession) close() { _ = os.RemoveAll(s.home) }

func (s *gitSession) bound(ctx context.Context) (context.Context, context.CancelFunc) {
	b := s.m.cfg.CloneTimeout
	if b <= 0 || b > MaxRefreshTime {
		b = MaxRefreshTime
	}
	return context.WithTimeout(ctx, b)
}

// ask runs git and returns what it printed (the first capture bytes) and whether it exited 0.
func (s *gitSession) ask(ctx context.Context, capture int, args ...string) ([]byte, bool) {
	cctx, cancel := s.bound(ctx)
	defer cancel()
	res, err := s.m.run.Run(cctx, RunSpec{Argv: cloneGitArgv(s.gitDir, s.dest, args...), Env: s.env, Dir: s.home, Capture: capture})
	if err != nil || res.ExitCode != 0 {
		return nil, false
	}
	return res.Out, true
}

// stream runs git with its stdout (and stdin) wired to the given ends, and says whether it exited 0.
func (s *gitSession) stream(ctx context.Context, out io.Writer, in io.Reader, args ...string) bool {
	cctx, cancel := s.bound(ctx)
	defer cancel()
	res, err := s.m.run.Run(cctx, RunSpec{Argv: cloneGitArgv(s.gitDir, s.dest, args...), Env: s.env, Dir: s.home, Stdout: out, Stdin: in})
	return err == nil && res.ExitCode == 0
}

// produceArchive is the producer the writer of the archive calls.
func (m *Remover) produceArchive(ctx context.Context, dest string) func(emit ArchiveEmit) (int, error) {
	return func(emit ArchiveEmit) (int, error) {
		root, err := os.OpenRoot(dest)
		if err != nil {
			return 0, errArchive
		}
		defer root.Close()
		if gi, err := root.Lstat(".git"); err != nil || !gi.IsDir() { // a plain clone: a link or a file in its place is not one
			return 0, errArchive
		}
		s, err := m.openSession(dest)
		if err != nil {
			return 0, errArchive
		}
		defer s.close()
		refs, ok := s.ask(ctx, 1, "for-each-ref", "--count=1", "--format=%(refname)")
		if !ok {
			return 0, errArchive
		}
		if len(refs) > 0 {
			if err := s.bundle(ctx, emit); err != nil {
				return 0, err
			}
		}
		if err := s.diff(ctx, emit); err != nil {
			return 0, err
		}
		if err := s.untracked(ctx, root, emit); err != nil {
			return 0, err
		}
		list, ok := s.ask(ctx, maxStashLines, "stash", "list")
		if !ok {
			return 0, errArchive
		}
		return bytes.Count(list, []byte{'\n'}), nil
	}
}

// bundle emits `git bundle create - --all`: a non-zero exit of git fails the archive.
func (s *gitSession) bundle(ctx context.Context, emit ArchiveEmit) error {
	pr, pw := io.Pipe()
	done := make(chan bool, 1)
	go func() {
		ok := s.stream(ctx, pw, nil, "bundle", "create", "-", "--all")
		if ok {
			_ = pw.Close()
		} else {
			_ = pw.CloseWithError(errArchive)
		}
		done <- ok
	}()
	err := emit("repo.bundle", pr)
	_ = pr.CloseWithError(errArchive) // a writer that stopped reading, or failed: git's next write fails and it ends (a bundle read to its end was written whole before this)
	if ok := <-done; err == nil && !ok {
		err = errArchive
	}
	return err
}

// verifyBundle restores a written bundle into a scratch bare repository inside the private git home: git reads and checks every object, so a bundle that does not restore fails the archive.
func (m *Remover) verifyBundle(ctx context.Context, bundle string) error {
	home, err := os.MkdirTemp(m.cfg.RegistryDir, gitHomePrefix)
	if err != nil {
		return errArchive
	}
	defer os.RemoveAll(home) // Cirak's own temporary directory, created just above
	gitConfig := filepath.Join(home, "gitconfig")
	if err := os.WriteFile(gitConfig, nil, 0o600); err != nil {
		return errArchive
	}
	scratch := filepath.Join(home, "restore.git")
	env := append(CloneEnv(home, gitConfig), "GIT_OPTIONAL_LOCKS=0")
	b := m.cfg.CloneTimeout
	if b <= 0 || b > MaxRefreshTime {
		b = MaxRefreshTime
	}
	for _, argv := range [][]string{
		{"git", "-c", "core.hooksPath=/dev/null", "init", "--bare", "-q", scratch},
		{"git", "-c", "core.hooksPath=/dev/null", "--git-dir=" + scratch, "bundle", "unbundle", bundle},
	} {
		cctx, cancel := context.WithTimeout(ctx, b)
		res, err := m.run.Run(cctx, RunSpec{Argv: argv, Env: env, Dir: home, Stdout: io.Discard})
		cancel()
		if err != nil || res.ExitCode != 0 {
			return errArchive
		}
	}
	return nil
}

// diff emits the tracked files' difference from HEAD (from the empty tree when there is no commit yet), in binary form, with no program of the clone's configuration run over it.
func (s *gitSession) diff(ctx context.Context, emit ArchiveEmit) error {
	args := []string{"diff", "--binary", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all"}
	if _, ok := s.ask(ctx, 1, "rev-parse", "--verify", "--quiet", "HEAD"); ok {
		args = append(args, "HEAD")
	} else {
		args = append(args, "--cached")
	}
	pr, pw := io.Pipe()
	done := make(chan bool, 1)
	go func() {
		ok := s.stream(ctx, pw, nil, args...)
		if ok {
			_ = pw.Close()
		} else {
			_ = pw.CloseWithError(errArchive)
		}
		done <- ok
	}()
	err := emit("worktree.diff", pr)
	_ = pr.CloseWithError(errArchive)
	if ok := <-done; err == nil && !ok {
		err = errArchive
	}
	return err
}

// untracked emits a tar of the files git lists as new (ignored files are not listed: git is told what the project ignores). A file is read through the root of the clone, never through a link: a
// link is stored as a link. Anything that is not a file, a directory or a link is left out.
func (s *gitSession) untracked(ctx context.Context, root *os.Root, emit ArchiveEmit) error {
	list, ok := s.ask(ctx, maxListBytes, "ls-files", "--others", "--exclude-standard", "-z")
	if !ok {
		return errArchive
	}
	if len(list) >= maxListBytes {
		return ErrArchiveOverBound
	}
	var names []string
	for _, n := range strings.Split(string(list), "\x00") {
		if n == "" {
			continue
		}
		if !fs.ValidPath(n) || n == "." || strings.HasPrefix(n, ".git/") || n == ".git" {
			return errArchive
		}
		names = append(names, n)
	}
	if len(names) == 0 {
		return nil
	}
	pr, pw := io.Pipe()
	go func() { _ = pw.CloseWithError(writeTar(pw, root, names)) }()
	err := emit("untracked.tar", pr)
	_ = pr.CloseWithError(errArchive) // the tar writer stops at its next write
	return err
}

func writeTar(w io.Writer, root *os.Root, names []string) error {
	tw := tar.NewWriter(w)
	for _, n := range names {
		fi, err := root.Lstat(n)
		if err != nil {
			return errArchive
		}
		h := &tar.Header{Name: n, Mode: int64(fi.Mode().Perm()), ModTime: fi.ModTime().UTC().Truncate(time.Second), Format: tar.FormatPAX}
		switch {
		case fi.Mode().IsRegular():
			h.Typeflag, h.Size = tar.TypeReg, fi.Size()
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
			f, err := root.Open(n)
			if err != nil {
				return errArchive
			}
			c, cerr := io.CopyN(tw, f, h.Size)
			_ = f.Close()
			if cerr != nil || c != h.Size {
				return errArchive // the file changed while it was read
			}
		case fi.Mode()&fs.ModeSymlink != 0:
			target, err := root.Readlink(n)
			if err != nil {
				return errArchive
			}
			h.Typeflag, h.Linkname = tar.TypeSymlink, target
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
		default: // a directory is made by its files; a device, a socket or a pipe is not kept
		}
	}
	return tw.Close()
}

// nestedRepositories names the repositories inside the clone that no part of the archive holds: an untracked directory with a repository in it (git lists it as "vendor/lib/" and nothing more) and a
// checked-out submodule (its work tree is not in the diff, and its commits are not in the bundle). Ignored ones are not listed by git and are not named, as ignored files are not kept. Read-only; a
// clone that cannot be asked names none here (the archive itself then fails as it always did).
func (m *Remover) nestedRepositories(ctx context.Context, dest string) []string {
	root, err := os.OpenRoot(dest)
	if err != nil {
		return nil
	}
	defer root.Close()
	s, err := m.openSession(dest)
	if err != nil {
		return nil
	}
	defer s.close()
	var out []string
	add := func(p string) {
		if len(out) < maxRemoveNames && p != "" && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if list, ok := s.ask(ctx, maxListBytes, "ls-files", "--others", "--exclude-standard", "-z"); ok && len(list) < maxListBytes {
		for _, n := range strings.Split(string(list), "\x00") {
			if strings.HasSuffix(n, "/") {
				add(strings.TrimSuffix(n, "/"))
			}
		}
	}
	if list, ok := s.ask(ctx, maxListBytes, "ls-files", "--stage", "-z"); ok && len(list) < maxListBytes {
		for _, e := range strings.Split(string(list), "\x00") {
			meta, path, found := strings.Cut(e, "\t")
			if !found || !strings.HasPrefix(meta, "160000 ") || !fs.ValidPath(path) {
				continue
			}
			if _, err := root.Lstat(path + "/.git"); err == nil { // a gitlink whose folder is a checked-out repository
				add(path)
			}
		}
	}
	sort.Strings(out)
	return out
}
