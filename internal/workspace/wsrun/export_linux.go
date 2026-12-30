//go:build linux

package wsrun

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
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
// number of stashes, a decimal and a newline). Exit 0: done; 1: failed; 3: a file would pass max-bytes (or a repository names more programs than can be closed); 4: the git does not read the configuration overrides; 125: a command line that is not this one (nothing touched).
var errExportOver = errors.New("wsrun: an export file passed its bound")

// errTooManyPrograms is errExportOver for a repository whose configuration names more programs than the export can close (maxExportOverrides): the same over-bound answer, with its own words.
var errTooManyPrograms = fmt.Errorf("wsrun: too many programs named: %w", errExportOver)

// errGitIgnoresOverrides: the git does not read GIT_CONFIG_COUNT (older than 2.31), so a closing given through it would be ignored in silence (review #2090 P3-1).
var errGitIgnoresOverrides = errors.New("wsrun: the git does not read the configuration overrides")

const exportGitTimeout = 10 * time.Minute

func export(argv []string, o Options) int {
	if (len(argv) != 2 && len(argv) != 3) || argv[0] != ExportCommand || (len(argv) == 3 && !bundleAgent.MatchString(argv[2])) {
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
	if len(argv) == 3 {
		return exportAgentUnder(ExportWork, ExportScratch, argv[2], max, git, o)
	}
	return exportUnder(ExportWork, ExportScratch, max, git, o)
}

// exportAgentUnder is AGENT-ARCHIVE's export of ONE agent (ADR-022 A2 6, task #2264: `export <max-bytes> <agent>`): the files of exportUnder for the repository /work/<agent> alone, its
// name the only line of the list, so that the export of an agent about to be removed holds all of its work and nothing of a neighbour's (whose tree may change under a run meanwhile). A
// layout-1 work tree (its one agent main is /work itself) is ExitBundleLayoutOne and a missing repository ExitBundleNoRepo: nothing is written.
func exportAgentUnder(work, scratch, agent string, max int64, git string, o Options) int {
	syscall.Umask(0)
	if names, err := os.ReadDir(scratch); err != nil || len(names) != 0 {
		return exportFailed(o, "the scratch directory is not an empty directory")
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		return exportFailed(o, "the work tree cannot be read")
	}
	defer root.Close()
	if _, err := root.Lstat(".git"); err == nil {
		return bundleExit(o, ExitBundleLayoutOne, "the work tree is one repository (layout 1)")
	}
	if li, err := root.Lstat(agent); err != nil || !li.IsDir() {
		return bundleExit(o, ExitBundleNoRepo, "no repository for the agent")
	}
	if gi, err := root.Lstat(agent + "/.git"); err != nil || !gi.IsDir() {
		return bundleExit(o, ExitBundleNoRepo, "no repository for the agent")
	}
	switch nested, err := nestedRepo(root, agent, maxNestedWalk); {
	case errors.Is(err, errExportOver):
		return bundleExit(o, ExitExportOverBound, "too many entries in the agent's tree to look for a nested repository")
	case err != nil:
		return exportFailed(o, "the work tree cannot be read")
	case nested:
		return bundleExit(o, ExitAgentNested, "the agent's tree holds a repository of its own (its work would not be kept)")
	}
	return exportRepoList(scratch, []exportRepo{{dir: filepath.Join(work, agent), prefix: agent + ".", refs: true}}, max, git, o)
}

// maxNestedWalk bounds the entries nestedRepo looks at; one more refuses the export (never a tree left half looked at).
const maxNestedWalk = 2_000_000

// nestedRepo says whether the tree of top (a directory of root) holds an entry named .git anywhere below its own top level: a nested repository or a linked worktree, whose commits and
// files the agent's export (which never looks inside one, --ignore-submodules=all) would not keep. Its own .git directory is not walked. No link is followed.
func nestedRepo(root *os.Root, top string, bound int) (bool, error) {
	n := 0
	found := false
	err := fs.WalkDir(root.FS(), top, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n++; n > bound {
			return errExportOver
		}
		if p == top+"/.git" {
			return fs.SkipDir
		}
		if d.Name() == ".git" && p != top {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	return found, err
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
	if errors.Is(err, errExportOver) {
		if o.Stderr != nil {
			_, _ = io.WriteString(o.Stderr, "cirak-ws-run: export passed its bound (too many repositories)\n")
		}
		return ExitExportOverBound
	}
	if err != nil {
		return exportFailed(o, "the work tree cannot be read")
	}
	return exportRepoList(scratch, repos, max, git, o)
}

// exportRepoList writes the files of each repository of repos and the two lists: the core of exportUnder and of exportAgentUnder.
func exportRepoList(scratch string, repos []exportRepo, max int64, git string, o Options) int {
	budget := max // FIX-2082 (P3-2 of #2065): max bounds the scratch directory as a whole, not each file of each repository
	total, names := 0, ""
	for _, r := range repos {
		g := &exportGit{git: git, work: r.dir, prefix: r.prefix, budget: &budget}
		n, err := g.run(scratch, max)
		if err == nil && r.refs {
			err = g.refsFile(scratch, max)
		}
		if err != nil {
			if errors.Is(err, errGitIgnoresOverrides) {
				if o.Stderr != nil {
					_, _ = io.WriteString(o.Stderr, "cirak-ws-run: export refused: the git does not read the configuration overrides (older than 2.31)\n")
				}
				return ExitExportGitIgnoresOverrides
			}
			if errors.Is(err, errExportOver) {
				if o.Stderr != nil {
					if errors.Is(err, errTooManyPrograms) {
						_, _ = io.WriteString(o.Stderr, "cirak-ws-run: export passed its bound (too many programs named by the repository's configuration)\n")
					} else {
						_, _ = io.WriteString(o.Stderr, "cirak-ws-run: export passed its bound\n")
					}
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
type exportRepo struct {
	dir, prefix string
	refs        bool // FIX-2270: also write <prefix>refs (the export of one agent)
}

// maxExportRepos bounds the repositories of /work/<agent> that one export reads; one more REFUSES the export (ExitExportOverBound), none is left out in silence (FIX-2082).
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
			return nil, errExportOver // FIX-2082 (review #2075 P2-2): a repository that would be left out is work a removal would delete: the export is refused, never cut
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
	budget    *int64      // what is left of the bytes the whole export may write (nil: each file alone is bounded by max)
	prefix    string      // "" for a work tree that is one repository (layout 1); "<agent>." for one of the repositories of /work/<agent> (layout 2, ADR-022 A2 2.1)
	canaryVal string      // the value the canary is asked with: random for each question, so nothing in the repository can answer it (review #2133 P2-1)
	probe     bool        // the canary is asked: one more counted variable that git must read back (review #2090 P3-1)
	over      [][2]string // the keys the repository configures that name a program, each with the value that closes it (given to git as GIT_CONFIG_KEY_n / GIT_CONFIG_VALUE_n, which take a key as it is)
}

// env is the whole environment of a git of the export: nothing of the container's is passed on.
func (g *exportGit) env() []string {
	e := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/nonexistent", "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_PAGER=cat", "GIT_ATTR_NOSYSTEM=1"}
	over := g.over
	if g.probe { // the canary: one more variable that git must read back
		over = append(append([][2]string(nil), over...), [2]string{canaryKey, g.canaryVal})
	}
	if len(over) > 0 { // FIX-2082: a key goes in as it is (a driver named `a=b`, or with a newline, is no command-line -c argument)
		e = append(e, "GIT_CONFIG_COUNT="+strconv.Itoa(len(over)))
		for i, kv := range over {
			n := strconv.Itoa(i)
			e = append(e, "GIT_CONFIG_KEY_"+n+"="+kv[0], "GIT_CONFIG_VALUE_"+n+"="+kv[1])
		}
	}
	return e
}

// args puts the closed configuration in front of a git command.
func (g *exportGit) args(rest ...string) []string {
	a := []string{"-C", g.work, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.pager=cat", "-c", "safe.directory=" + g.work,
		"-c", "diff.external=", "-c", "protocol.allow=never", "--no-pager"}
	return append(a, rest...)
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
	// FIX-EXPORT-INDEX (R2629-D P3-1): `diff-index -p`, not `diff`: git's `diff` refreshes the index and writes it back when a file's stat data is stale (GIT_OPTIONAL_LOCKS=0 does not stop it, git 2.43),
	// and for that moment holds index.lock against the agent's own `git add`. The plumbing reads the index and never writes it; -M is what `diff` does by default, so the patch is the same.
	diffArgs := []string{"diff-index", "-p", "-M"}
	tail := []string{"--binary", "--no-ext-diff", "--no-textconv", "--ignore-submodules=all"} // never look inside a nested repository: its own configuration names commands (review #2065 P2-1)
	if _, err := g.out(ctx, 1<<10, "rev-parse", "--verify", "-q", "HEAD"); err == nil {
		diffArgs = append(append(diffArgs, tail...), "HEAD")
	} else {
		diffArgs = append([]string{"diff", "--cached"}, tail...) // a repository with no commit: what is staged, against the empty tree (`diff --cached` reads the index and does not refresh it: measured, R2629-D)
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

// allow is the most the next file may take: max, and no more than the whole export has left.
func (g *exportGit) allow(max int64) int64 {
	if g.budget != nil && *g.budget < max {
		return *g.budget
	}
	return max
}

// spend takes n bytes written off what the whole export may still write.
func (g *exportGit) spend(n int64) {
	if g.budget != nil {
		*g.budget -= n
	}
}

// toFile runs git with its standard output on a new file of the scratch directory, cut off at max.
func (g *exportGit) toFile(ctx context.Context, scratch, name string, max int64, rest ...string) error {
	f, err := newScratchFile(scratch, name)
	if err != nil {
		return err
	}
	c := g.cmd(ctx, rest...)
	lw := &limitedWriter{w: f, left: g.allow(max)}
	start := lw.left
	c.Stdout = lw
	defer func() { g.spend(start - lw.left) }()
	err = c.Run()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if lw.over {
		return errExportOver
	}
	return err
}

// refsFile writes <prefix>refs: HEAD's commit and every ref of the repository with the object it names (FIX-2270: what the recheck before an agent's removal compares,
// with the diff and the untracked files, to find work written after the export).
func (g *exportGit) refsFile(scratch string, max int64) error {
	ctx, cancel := context.WithTimeout(context.Background(), exportGitTimeout)
	defer cancel()
	return g.toFile(ctx, scratch, g.prefix+ExportRefs, max, "show-ref", "--head") // HEAD first (a commit made on a detached HEAD is in no branch), then every ref; a repository with no ref fails, closed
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
	lw := &limitedWriter{w: f, left: g.allow(max)}
	start := lw.left
	defer func() { g.spend(start - lw.left) }()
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
	b, err := g.out(ctx, 1<<20, "config", "-z", "--list", "--name-only")
	if err != nil {
		return err
	}
	for _, k := range strings.Split(string(b), "\x00") {
		if v, ok := closeKey(k); ok {
			if len(g.over) >= maxExportOverrides {
				return errTooManyPrograms
			}
			g.over = append(g.over, [2]string{k, v})
		}
	}
	return g.canary(ctx)
}

const canaryKey = "cirak.export-canary"

// canary asks the git to read back a variable given through GIT_CONFIG_COUNT: a git older than 2.31 ignores them, and then no program the repository names would be closed. It is asked only when
// there is something to close.
func (g *exportGit) canary(ctx context.Context) error {
	if len(g.over) == 0 {
		return nil
	}
	g.canaryVal = newCanaryValue()
	if g.canaryVal == "" {
		return errGitIgnoresOverrides
	}
	g.probe = true
	defer func() { g.probe, g.canaryVal = false, "" }()
	b, err := g.out(ctx, 1<<10, "config", "--get", canaryKey)
	if err != nil || strings.TrimSpace(string(b)) != g.canaryVal {
		return errGitIgnoresOverrides
	}
	return nil
}

// maxExportOverrides bounds the keys closed by one repository (an environment is not unbounded); a repository over it fails the export, closed.
const maxExportOverrides = 2048

// programVars is the CLOSED list of the variable names under which git reads a program to run from a configuration: whatever section or subsection they are in, whatever the subsection is called
// (a driver, a tool, a remote, a credential helper), such a key is closed. filter.<driver>.clean and .smudge become `cat` (the content passes unchanged), .required false, every other is empty.
var programVars = map[string]bool{"clean": true, "smudge": true, "process": true, "required": true, "textconv": true, "command": true, "driver": true, "program": true, "helper": true,
	"cmd": true, "pager": true, "editor": true, "askpass": true, "sshcommand": true, "fsmonitor": true, "hookspath": true, "packobjectshook": true, "alternaterefscommand": true,
	"gitproxy": true, "external": true, "uploadpack": true, "receivepack": true, "vcs": true, "mergetool": true, "difftool": true, "sequenceeditor": true}

// closeKey is the value that closes a configuration key that names a program, or false for a key that does not. A key is section[.subsection].variable as git prints it with --name-only
// (section and variable in lower case, the subsection as written, with any character in it).
func closeKey(k string) (string, bool) {
	i := strings.LastIndexByte(k, '.')
	if k == "" || i <= 0 || i == len(k)-1 {
		return "", false
	}
	v := strings.ToLower(k[i+1:])
	if !programVars[v] {
		return "", false
	}
	if sec, _, sub := strings.Cut(k, "."); sec == "filter" && sub {
		switch v {
		case "clean", "smudge":
			return "cat", true
		case "required":
			return "false", true
		}
	}
	return "", true
}

// newCanaryValue is a fresh unguessable value for one canary question.
func newCanaryValue() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "" // the canary then cannot pass: an empty value is refused below
	}
	return hex.EncodeToString(b)
}
