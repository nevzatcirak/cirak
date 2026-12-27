//go:build linux

package wsrun

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// WS-DELETE-2 (ADR-038 A14 slice 2): `cirak-ws-run export <max-bytes>` in the export container. The work tree is mounted read-only at ExportWork and one empty directory, writable, at
// ExportScratch. Git runs HERE, in the workspace's own image and uid, never as a Bridge-host git over the files of an agent (ADR-038 6.3, ADR-023 F1), with a closed environment and a
// command line that turns off everything a repository can make git run: no hooks (core.hooksPath=/dev/null), no fsmonitor, no external diff and no textconv, no global or system
// configuration, safe.directory for the work tree only. It writes, under ExportScratch, each of which is at most max-bytes: work.bundle (every ref; absent when the repository has none),
// working-tree.diff (tracked changes against HEAD, binary; nothing inside a nested repository: --ignore-submodules=all), untracked.tar (the untracked files that are not ignored: regular files and links as links, never followed), and stashes (the
// number of stashes, a decimal and a newline). Exit 0: done; 1: failed; 3: a file would pass max-bytes; 125: a command line that is not this one (nothing touched).
var errExportOver = errors.New("wsrun: an export file passed its bound")

const exportGitTimeout = 10 * time.Minute

func export(argv []string, o Options) int {
	if len(argv) != 2 || argv[0] != ExportCommand {
		return refuse(o)
	}
	max, err := strconv.ParseInt(argv[1], 10, 64)
	if err != nil || max <= 0 || strconv.FormatInt(max, 10) != argv[1] {
		return refuse(o)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return exportFailed(o, "no git")
	}
	return exportUnder(ExportWork, ExportScratch, max, git, o)
}

func exportFailed(o Options, why string) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: export failed: "+why+"\n")
	}
	return 1
}

// exportUnder is the testable core of export (a test passes directories of its own).
func exportUnder(work, scratch string, max int64, git string, o Options) int {
	syscall.Umask(0) // the files are made 0660: the Bridge's named entry keeps its rw- under the mask
	if names, err := os.ReadDir(scratch); err != nil || len(names) != 0 {
		return exportFailed(o, "the scratch directory is not an empty directory")
	}
	repos, err := exportRepos(work)
	if err != nil {
		return exportFailed(o, "the work tree cannot be read")
	}
	total, names := 0, ""
	for _, r := range repos {
		g := &exportGit{git: git, work: r.dir, prefix: r.prefix}
		n, err := g.run(scratch, max)
		if err != nil {
			if errors.Is(err, errExportOver) {
				if o.Stderr != nil {
					_, _ = io.WriteString(o.Stderr, "cirak-ws-run: export passed its bound\n")
				}
				return ExitExportOverBound
			}
			return exportFailed(o, "a step failed")
		}
		total += n
		if r.prefix != "" {
			names += strings.TrimSuffix(r.prefix, ".") + "\n"
		}
	}
	for _, f := range []struct{ name, text string }{{ExportStashes, strconv.Itoa(total) + "\n"}, {ExportRepos, names}} {
		if f.name == ExportRepos && names == "" {
			continue // layout 1: no list
		}
		w, err := newScratchFile(scratch, f.name)
		if err == nil {
			_, err = io.WriteString(w, f.text)
			if cerr := w.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			return exportFailed(o, "a step failed")
		}
	}
	return 0
}

// exportRepo is one repository of the work tree: its directory and the prefix of its files in the scratch directory.
type exportRepo struct{ dir, prefix string }

// maxExportRepos bounds the repositories of /work/<agent> that one export reads.
const maxExportRepos = 32

var exportAgentName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// exportRepos says what the work tree holds: /work itself when it is a repository (layout 1), else every directory of it that is one (layout 2, /work/<agent>, ADR-022 A2 2.1), in name order. A link,
// a name of another shape and a directory that is not a repository are left out (the untracked files of a layout-2 /work itself are not kept).
func exportRepos(work string) ([]exportRepo, error) {
	root, err := os.OpenRoot(work)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if _, err := root.Lstat(".git"); err == nil {
		return []exportRepo{{dir: work}}, nil
	}
	ents, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	var out []exportRepo
	for _, e := range ents {
		if !e.IsDir() || !exportAgentName.MatchString(e.Name()) {
			continue
		}
		if li, err := root.Lstat(e.Name()); err != nil || !li.IsDir() {
			continue
		}
		if _, err := root.Lstat(e.Name() + "/.git"); err != nil {
			continue
		}
		if len(out) == maxExportRepos {
			break
		}
		out = append(out, exportRepo{dir: filepath.Join(work, e.Name()), prefix: e.Name() + "."})
	}
	if len(out) == 0 {
		return []exportRepo{{dir: work}}, nil // nothing found: the old behaviour (git refuses, the export fails)
	}
	return out, nil
}

type exportGit struct {
	git, work string
	prefix    string   // "" for a work tree that is one repository (layout 1); "<agent>." for one of the repositories of /work/<agent> (layout 2, ADR-022 A2 2.1)
	filters   []string // -c arguments that replace every filter driver the repository configures
}

// env is the whole environment of a git of the export: nothing of the container's is passed on.
func (g *exportGit) env() []string {
	return []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/nonexistent", "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_PAGER=cat", "GIT_ATTR_NOSYSTEM=1"}
}

// args puts the closed configuration in front of a git command.
func (g *exportGit) args(rest ...string) []string {
	a := []string{"-C", g.work, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.pager=cat", "-c", "safe.directory=" + g.work,
		"-c", "diff.external=", "-c", "protocol.allow=never", "--no-pager"}
	return append(append(a, g.filters...), rest...)
}

func (g *exportGit) cmd(ctx context.Context, rest ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, g.git, g.args(rest...)...)
	c.Env = g.env()
	c.Dir = "/"
	return c
}

// out runs git and returns its (bounded) standard output.
func (g *exportGit) out(ctx context.Context, max int64, rest ...string) ([]byte, error) {
	var b bytes.Buffer
	c := g.cmd(ctx, rest...)
	c.Stdout = &limitedWriter{w: &b, left: max}
	if err := c.Run(); err != nil {
		if errors.Is(err, errExportOver) || c.Stdout.(*limitedWriter).over {
			return nil, errExportOver
		}
		return nil, err
	}
	return b.Bytes(), nil
}

// limitedWriter passes at most left bytes on and then fails: a stream is cut off while it runs, not after it was read whole.
type limitedWriter struct {
	w    io.Writer
	left int64
	over bool
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.left {
		l.over = true
		return 0, errExportOver
	}
	l.left -= int64(len(p))
	return l.w.Write(p)
}

func newScratchFile(scratch, name string) (*os.File, error) {
	return os.OpenFile(filepath.Join(scratch, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o660)
}

// run exports one repository and returns the number of its stashes.
func (g *exportGit) run(scratch string, max int64) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), exportGitTimeout)
	defer cancel()
	if err := g.closeFilters(ctx); err != nil {
		return 0, err
	}
	refs, err := g.out(ctx, 1<<20, "for-each-ref", "--count=1", "--format=%(refname)")
	if err != nil {
		return 0, err
	}
	if len(bytes.TrimSpace(refs)) > 0 {
		if err := g.toFile(ctx, scratch, g.prefix+ExportBundle, max, "bundle", "create", "-", "--all"); err != nil {
			return 0, err
		}
	}
	diffArgs := []string{"diff", "--binary", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all"} // never look inside a nested repository: its own configuration names commands (review #2065 P2-1)
	if _, err := g.out(ctx, 1<<10, "rev-parse", "--verify", "-q", "HEAD"); err == nil {
		diffArgs = append(diffArgs, "HEAD")
	} else {
		diffArgs = append(diffArgs, "--cached") // a repository with no commit: what is staged, against the empty tree
	}
	if err := g.toFile(ctx, scratch, g.prefix+ExportDiff, max, diffArgs...); err != nil {
		return 0, err
	}
	if err := g.untracked(ctx, scratch, max); err != nil {
		return 0, err
	}
	list, err := g.out(ctx, 1<<20, "stash", "list")
	if err != nil {
		return 0, err
	}
	n := 0
	if s := strings.TrimSpace(string(list)); s != "" {
		n = len(strings.Split(s, "\n"))
	}
	return n, nil
}

// toFile runs git with its standard output on a new file of the scratch directory, cut off at max.
func (g *exportGit) toFile(ctx context.Context, scratch, name string, max int64, rest ...string) error {
	f, err := newScratchFile(scratch, name)
	if err != nil {
		return err
	}
	c := g.cmd(ctx, rest...)
	lw := &limitedWriter{w: f, left: max}
	c.Stdout = lw
	err = c.Run()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if lw.over {
		return errExportOver
	}
	return err
}

// untracked writes the files git lists as untracked and not ignored into a tar. Every name is looked up through a root of the work tree (no link followed, nothing outside it), a regular
// file is copied, a link is written as a link, and anything else is left out.
func (g *exportGit) untracked(ctx context.Context, scratch string, max int64) error {
	names, err := g.out(ctx, max, "ls-files", "-z", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	f, err := newScratchFile(scratch, g.prefix+ExportUntracked)
	if err != nil {
		return err
	}
	lw := &limitedWriter{w: f, left: max}
	tw := tar.NewWriter(lw)
	root, err := os.OpenRoot(g.work)
	if err != nil {
		_ = f.Close()
		return err
	}
	defer root.Close()
	err = func() error {
		for _, n := range strings.Split(string(names), "\x00") {
			if n == "" {
				continue
			}
			li, err := root.Lstat(n)
			if err != nil {
				continue // gone since it was listed
			}
			h := &tar.Header{Name: n, Mode: int64(li.Mode().Perm()), ModTime: li.ModTime()}
			switch {
			case li.Mode().IsRegular():
				h.Typeflag, h.Size = tar.TypeReg, li.Size()
			case li.Mode()&os.ModeSymlink != 0:
				t, err := root.Readlink(n)
				if err != nil {
					continue
				}
				h.Typeflag, h.Linkname = tar.TypeSymlink, t
			default:
				continue
			}
			if err := tw.WriteHeader(h); err != nil {
				return err
			}
			if h.Typeflag != tar.TypeReg {
				continue
			}
			src, err := root.OpenFile(n, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
			if err != nil {
				return err
			}
			if fi, err := src.Stat(); err != nil || !fi.Mode().IsRegular() || fi.Size() != h.Size {
				_ = src.Close()
				return errors.New("an untracked file changed while it was read")
			}
			_, err = io.Copy(tw, io.LimitReader(src, h.Size))
			_ = src.Close()
			if err != nil {
				return err
			}
		}
		return tw.Close()
	}()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if lw.over {
		return errExportOver
	}
	return err
}

// closeFilters finds every filter driver (clean, smudge, process) the repository's own configuration names and replaces each by a command that cannot run anything of the repository's:
// `git diff` runs a driver's clean command over the working files to compare them, which is a program the agent chose. A clean or smudge becomes `cat`, a process driver becomes empty
// (it is not started); a driver that is `required` is not asked for, because a required one that fails ends git, and the export then fails closed.
func (g *exportGit) closeFilters(ctx context.Context) error {
	b, err := g.out(ctx, 1<<20, "config", "-z", "--name-only", "--get-regexp", `^filter\..*\.(clean|smudge|process|required)$`)
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) && ee.ExitCode() == 1 { // no such key: no filter is configured
			return nil
		}
		return err
	}
	for _, k := range strings.Split(string(b), "\x00") {
		i := strings.LastIndexByte(k, '.')
		if k == "" || i < 0 {
			continue
		}
		switch k[i+1:] {
		case "clean", "smudge":
			g.filters = append(g.filters, "-c", k+"=cat")
		case "process":
			g.filters = append(g.filters, "-c", k+"=")
		case "required":
			g.filters = append(g.filters, "-c", k+"=false")
		}
	}
	return nil
}
