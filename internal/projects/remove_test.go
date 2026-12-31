package projects

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// PROJECT-REMOVE (D219 (8), D230): the clone is archived first, read by a REAL git; then the entry goes and the clone is always removed.

func TestRegistryRemoveDropsTheEntryAtomicallyAndOnlyThat(t *testing.T) {
	cfg, dir := testConfig(t)
	r := open(t, cfg, true)
	for _, n := range []string{"shyntr", "support"} {
		if _, err := r.Add(n, "shyntr/"+n, nil, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Remove("nope"); !errors.Is(err, ErrProjectUnknown) {
		t.Errorf("an unknown project: %v", err)
	}
	if err := r.SetState("support", StateRegistered, StateCloning); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove("support"); !errors.Is(err, ErrProjectCloning) {
		t.Errorf("a project being cloned: %v", err)
	}
	if err := r.Remove("shyntr"); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Get("shyntr"); ok || r.Len() != 1 {
		t.Error("the entry is still there")
	}
	b, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil || strings.Contains(string(b), `"shyntr/shyntr"`) || !strings.Contains(string(b), `"support"`) {
		t.Errorf("the file: %q %v", b, err)
	}
	if fi, _ := os.Stat(filepath.Join(dir, FileName)); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	r2 := open(t, cfg, true) // a restart does not bring it back
	if _, ok := r2.Get("shyntr"); ok {
		t.Error("it came back at the next start")
	}
	// the name is free again
	if _, err := r2.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Errorf("the name is not free: %v", err)
	}
}

func TestRegistryRemoveIsRefusedInAReadOnlyProcessAndChangesNothing(t *testing.T) {
	cfg, dir := testConfig(t)
	w := open(t, cfg, true)
	if _, err := w.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	ro := open(t, cfg, false)
	if err := ro.Remove("shyntr"); err == nil {
		t.Error("a reader removed a project")
	}
	if _, ok := ro.Get("shyntr"); !ok {
		t.Error("the reader lost it")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, FileName)); !strings.Contains(string(b), "shyntr/shyntr") {
		t.Error("the file changed")
	}
}

// ---- the Remover, with a real git

type removeRig struct {
	h    *harness
	rm   *Remover
	git  string
	src  string
	arch *memArchive
}

func gitQuiet(t *testing.T, git, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(git, append([]string{"-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "PATH=/usr/bin:/bin", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@invalid"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newRemoveRig registers "shyntr" and clones a real repository (one commit, a tracked .gitignore) to its destination with a real git, so its remote-tracking refs are as a clone's.
func newRemoveRig(t *testing.T) *removeRig {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	h := newHarness(t)
	src := filepath.Join(t.TempDir(), "src")
	gitQuiet(t, git, t.TempDir(), "init", "-q", "-b", "main", src)
	if err := os.WriteFile(filepath.Join(src, ".gitignore"), []byte("*.log\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitQuiet(t, git, src, "add", "-A")
	gitQuiet(t, git, src, "commit", "-q", "-m", "one")
	if _, err := h.reg.Add("shyntr", "shyntr/shyntr", nil, false); err != nil {
		t.Fatal(err)
	}
	gitQuiet(t, git, t.TempDir(), "clone", "-q", src, filepath.Join(h.cfg.CloneRoot, "shyntr"))
	rm := NewRemover(h.cfg, h.reg, &ExecRunner{Path: git})
	arch := &memArchive{dir: t.TempDir()}
	rm.Archive = arch.write
	return &removeRig{h: h, rm: rm, git: git, src: src, arch: arch}
}

// change rewrites a tracked file so that git cannot take it for unchanged from its stat data: the content has another size than the checkout's, and the mtime is set apart from it. (A same-size
// rewrite in the tick of the checkout let "git diff" answer "" now and then under load: FIX-2800-2, the main flake of #2800.)
func (r *removeRig) change(t *testing.T, name, content string) {
	t.Helper()
	p := filepath.Join(r.dest(), name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, later, later); err != nil {
		t.Fatal(err)
	}
}

func (r *removeRig) dest() string { return filepath.Join(r.h.cfg.CloneRoot, "shyntr") }
func (r *removeRig) in(t *testing.T, args ...string) string {
	return gitQuiet(t, r.git, r.dest(), args...)
}

// memArchive is an archive writer that keeps the files in memory (the real one is wslife.ExportProject, tried with the real git in cmd/cirak).
type memArchive struct {
	files   map[string][]byte
	stashes int
	err     error
	called  int
	during  func() // runs while the archive is made: the entry must still be there
	dir     string // where the bundle is put to be verified
}

func (a *memArchive) write(ctx context.Context, _ string, produce func(emit ArchiveEmit) (int, error), verify func(context.Context, string) error) (string, error) {
	a.called++
	if a.during != nil {
		a.during()
	}
	if a.err != nil {
		return "", a.err
	}
	a.files = map[string][]byte{}
	n, err := produce(func(name string, r io.Reader) error {
		b, err := io.ReadAll(r)
		a.files[name] = b
		return err
	})
	a.stashes = n
	if err != nil {
		return "", err
	}
	if b, ok := a.files["repo.bundle"]; ok {
		f := filepath.Join(a.dir, "repo.bundle")
		if err := os.WriteFile(f, b, 0o600); err != nil {
			return "", err
		}
		if err := verify(ctx, f); err != nil {
			return "", err
		}
	}
	return "20261230T120000Z", nil
}

func bundleHeads(t *testing.T, git string, bundle []byte) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "b.bundle")
	if err := os.WriteFile(f, bundle, 0o600); err != nil {
		t.Fatal(err)
	}
	return gitQuiet(t, git, t.TempDir(), "bundle", "list-heads", f)
}

func untrackedNames(t *testing.T, b []byte) map[string]*tar.Header {
	t.Helper()
	out := map[string]*tar.Header{}
	tr := tar.NewReader(bytes.NewReader(b))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		out[h.Name] = h
	}
}

func TestACloneIsArchivedBeforeTheEntryGoesAndThenAlwaysRemoved(t *testing.T) {
	r := newRemoveRig(t)
	r.arch.during = func() {
		if _, ok := r.h.reg.Get("shyntr"); !ok {
			t.Error("the entry was gone while the archive was made")
		}
		if _, serr := os.Lstat(filepath.Join(r.dest(), ".git")); serr != nil {
			t.Error("the clone was gone while the archive was made")
		}
	}
	res, err := r.rm.Remove(context.Background(), "shyntr")
	if err != nil || res.CloneKept != "" || res.Archive != "20261230T120000Z" || len(res.Names) != 0 || r.arch.called != 1 {
		t.Fatalf("%+v %v called=%d", res, err, r.arch.called)
	}
	if _, serr := os.Lstat(r.dest()); !os.IsNotExist(serr) {
		t.Error("the clone is still there")
	}
	if _, ok := r.h.reg.Get("shyntr"); ok {
		t.Error("the entry is still there")
	}
	if _, serr := os.Stat(r.h.cfg.CloneRoot); serr != nil {
		t.Error("the clone root itself went")
	}
	// a clean clone: the bundle, an empty diff and no untracked file
	if _, ok := r.arch.files["repo.bundle"]; !ok || len(r.arch.files["worktree.diff"]) != 0 {
		t.Errorf("the files: %v", r.arch.files)
	}
	if _, ok := r.arch.files["untracked.tar"]; ok {
		t.Error("a tar of nothing")
	}
	if r.arch.stashes != 0 {
		t.Errorf("stashes %d", r.arch.stashes)
	}
}

// What is not at GitHub (or not anywhere any more) is in the archive: the bundle holds every ref, the diff the tracked changes, the tar the new files, and what the project ignores is not in it.
func TestTheArchiveHoldsWhatIsNotAtGitHubAndNotWhatTheProjectIgnores(t *testing.T) {
	r := newRemoveRig(t)
	r.in(t, "checkout", "-q", "-b", "side")
	os.WriteFile(filepath.Join(r.dest(), "s.txt"), []byte("s\n"), 0o644)
	r.in(t, "add", "s.txt")
	r.in(t, "commit", "-q", "-m", "side")
	r.in(t, "tag", "v1")
	r.in(t, "checkout", "-q", "main")
	os.WriteFile(filepath.Join(r.dest(), "a.txt"), []byte("kept in a stash\n"), 0o644)
	r.in(t, "stash", "-q")
	r.change(t, "a.txt", "two, changed\n") // a changed tracked file
	os.WriteFile(filepath.Join(r.dest(), "new.txt"), []byte("brand new\n"), 0o644)
	os.MkdirAll(filepath.Join(r.dest(), "d", "e"), 0o755)
	os.WriteFile(filepath.Join(r.dest(), "d", "e", "x.txt"), []byte("deep\n"), 0o755)
	os.WriteFile(filepath.Join(r.dest(), "build.log"), []byte("ignored\n"), 0o644)
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, "secret"), []byte("OUTSIDE"), 0o644)
	if err := os.Symlink(other, filepath.Join(r.dest(), "out")); err != nil {
		t.Fatal(err)
	}
	res, err := r.rm.Remove(context.Background(), "shyntr")
	if err != nil || res.CloneKept != "" {
		t.Fatalf("%+v %v", res, err)
	}
	heads := bundleHeads(t, r.git, r.arch.files["repo.bundle"])
	for _, want := range []string{"refs/heads/main", "refs/heads/side", "refs/tags/v1", "refs/stash", "refs/remotes/origin/main"} {
		if !strings.Contains(heads, want) {
			t.Errorf("the bundle lacks %s:\n%s", want, heads)
		}
	}
	d := string(r.arch.files["worktree.diff"])
	if !strings.Contains(d, "+two, changed") || !strings.Contains(d, "a.txt") || strings.Contains(d, "new.txt") {
		t.Errorf("the diff: %q", d)
	}
	tarred := untrackedNames(t, r.arch.files["untracked.tar"])
	if tarred["new.txt"] == nil || tarred["d/e/x.txt"] == nil || tarred["build.log"] != nil || tarred[".git/config"] != nil {
		t.Errorf("the tar holds %v", tarred)
	}
	if h := tarred["out"]; h == nil || h.Typeflag != tar.TypeSymlink || h.Linkname != other {
		t.Errorf("a link is stored as a link: %+v", h)
	}
	for n := range tarred {
		if strings.Contains(n, "secret") {
			t.Error("a link was followed")
		}
	}
	if h := tarred["d/e/x.txt"]; h.Mode&0o111 == 0 {
		t.Errorf("the mode of an executable file: %o", h.Mode)
	}
	if r.arch.stashes != 1 {
		t.Errorf("stashes %d", r.arch.stashes)
	}
}

// The bundle is real: a clone of it restores every ref with its commit.
func TestTheBundleOfTheArchiveRestoresTheCommitsOfEveryBranch(t *testing.T) {
	r := newRemoveRig(t)
	r.in(t, "checkout", "-q", "-b", "side")
	os.WriteFile(filepath.Join(r.dest(), "s.txt"), []byte("only here\n"), 0o644)
	r.in(t, "add", "s.txt")
	r.in(t, "commit", "-q", "-m", "side")
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(t.TempDir(), "r.bundle")
	os.WriteFile(f, r.arch.files["repo.bundle"], 0o600)
	back := filepath.Join(t.TempDir(), "back")
	gitQuiet(t, r.git, t.TempDir(), "clone", "-q", "-b", "side", f, back)
	if b, err := os.ReadFile(filepath.Join(back, "s.txt")); err != nil || string(b) != "only here\n" {
		t.Errorf("the restored clone: %q %v", b, err)
	}
}

func TestACloneWithNoCommitYetIsArchivedWithoutABundle(t *testing.T) {
	r := newRemoveRig(t)
	os.RemoveAll(r.dest())
	gitQuiet(t, r.git, t.TempDir(), "init", "-q", "-b", "main", r.dest())
	os.WriteFile(filepath.Join(r.dest(), "staged.txt"), []byte("s\n"), 0o644)
	r.in(t, "add", "staged.txt")
	os.WriteFile(filepath.Join(r.dest(), "loose.txt"), []byte("l\n"), 0o644)
	if res, err := r.rm.Remove(context.Background(), "shyntr"); err != nil || res.Archive == "" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, ok := r.arch.files["repo.bundle"]; ok {
		t.Error("a bundle of no refs")
	}
	if !strings.Contains(string(r.arch.files["worktree.diff"]), "staged.txt") || untrackedNames(t, r.arch.files["untracked.tar"])["loose.txt"] == nil {
		t.Errorf("the files: %v", r.arch.files)
	}
}

// Without the archive nothing is removed: not the entry, not the clone, not the publishing records.
func TestWithoutTheArchiveNothingIsRemoved(t *testing.T) {
	type tc struct {
		name   string
		setup  func(r *removeRig)
		reason string
		code   string
	}
	for _, c := range []tc{
		{"no writer of archives", func(r *removeRig) { r.rm.Archive = nil }, ReasonArchiveUnavailable, "FORBIDDEN"},
		{"the writer fails", func(r *removeRig) { r.arch.err = errors.New("disk") }, ReasonArchiveFailed, "INTERNAL"},
		{"the archive is over its bound", func(r *removeRig) { r.arch.err = ErrArchiveOverBound }, ReasonArchiveTooBig, "CONFLICT"},
		{"the folder has no .git", func(r *removeRig) { os.RemoveAll(filepath.Join(r.dest(), ".git")) }, ReasonArchiveFailed, "INTERNAL"},
		{".git is a link", func(r *removeRig) {
			g := filepath.Join(t.TempDir(), "elsewhere")
			os.Rename(filepath.Join(r.dest(), ".git"), g)
			os.Symlink(g, filepath.Join(r.dest(), ".git"))
		}, ReasonArchiveFailed, "INTERNAL"},
		{"the clone is a link", func(r *removeRig) {
			os.RemoveAll(r.dest())
			os.Symlink(t.TempDir(), r.dest())
		}, ReasonArchiveFailed, "CONFLICT"},
		{"the clone is a file", func(r *removeRig) {
			os.RemoveAll(r.dest())
			os.WriteFile(r.dest(), []byte("f"), 0o644)
		}, ReasonArchiveFailed, "CONFLICT"},
		{"git cannot be started", func(r *removeRig) {
			r.rm.run = &fakeRunner{fn: func(context.Context, RunSpec) (RunResult, error) { return RunResult{}, ErrNotStarted }}
		}, ReasonArchiveFailed, "INTERNAL"},
		{"git fails", func(r *removeRig) {
			r.rm.run = &fakeRunner{fn: func(context.Context, RunSpec) (RunResult, error) { return RunResult{ExitCode: 128}, nil }}
		}, ReasonArchiveFailed, "INTERNAL"},
		{"git cannot restore the bundle", func(r *removeRig) { r.rm.run = &failOn{real: r.rm.run, word: "unbundle"} }, ReasonArchiveFailed, "INTERNAL"},
		{"git cannot make the scratch repository", func(r *removeRig) { r.rm.run = &failOn{real: r.rm.run, word: "--bare"} }, ReasonArchiveFailed, "INTERNAL"},
		{"git cannot make the bundle", func(r *removeRig) { r.rm.run = &failOn{real: r.rm.run, word: "create"} }, ReasonArchiveFailed, "INTERNAL"},
		{"git cannot make the diff", func(r *removeRig) { r.rm.run = &failOn{real: r.rm.run, word: "diff"} }, ReasonArchiveFailed, "INTERNAL"},
		{"git cannot list the new files", func(r *removeRig) { r.rm.run = &failOn{real: r.rm.run, word: "ls-files"} }, ReasonArchiveFailed, "INTERNAL"},
	} {
		r := newRemoveRig(t)
		c.setup(r)
		forgot := false
		r.rm.Forget = func(string) { forgot = true }
		res, err := r.rm.Remove(context.Background(), "shyntr")
		if err == nil || err.Reason != c.reason || err.Code != c.code || res.Archive != "" || res.CloneKept != "" || forgot {
			t.Errorf("%s: %+v %v forgot=%v", c.name, res, err, forgot)
		}
		if _, ok := r.h.reg.Get("shyntr"); !ok {
			t.Errorf("%s: the entry went", c.name)
		}
		if _, serr := os.Lstat(r.dest()); serr != nil {
			t.Errorf("%s: the clone went", c.name)
		}
	}
}

// failOn runs the real git except for the one that has the word among its arguments.
type failOn struct {
	real Runner
	word string
}

func (f *failOn) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	for _, a := range spec.Argv {
		if a == f.word {
			return RunResult{ExitCode: 1}, nil
		}
	}
	return f.real.Run(ctx, spec)
}

func TestAProjectWithNoCloneIsRemovedWithoutAnArchive(t *testing.T) {
	r := newRemoveRig(t)
	os.RemoveAll(r.dest())
	r.rm.Archive = nil
	res, err := r.rm.Remove(context.Background(), "shyntr")
	if err != nil || res.CloneKept != "" || res.Archive != "" {
		t.Errorf("%+v %v", res, err)
	}
	if _, ok := r.h.reg.Get("shyntr"); ok {
		t.Error("the entry stays")
	}
}

func TestAProjectThatStillHasWorkspacesIsRefusedWithTheirNamesAndNothingChanges(t *testing.T) {
	r := newRemoveRig(t)
	var asked string
	r.rm.InUse = func(_ context.Context, n string) ([]string, error) { asked = n; return []string{"ws-b", "ws-a"}, nil }
	res, err := r.rm.Remove(context.Background(), "shyntr")
	if err == nil || err.Reason != ReasonWorkspacesExist || err.Code != "CONFLICT" || !reflect.DeepEqual(res.Names, []string{"ws-b", "ws-a"}) || asked != "shyntr" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, ok := r.h.reg.Get("shyntr"); !ok {
		t.Error("the entry went")
	}
	if _, serr := os.Lstat(filepath.Join(r.dest(), ".git")); serr != nil {
		t.Error("the clone went")
	}
	many := make([]string, 50)
	for i := range many {
		many[i] = "w"
	}
	r.rm.InUse = func(context.Context, string) ([]string, error) { return many, nil }
	if res, _ := r.rm.Remove(context.Background(), "shyntr"); len(res.Names) != maxRemoveNames {
		t.Errorf("names are not capped: %d", len(res.Names))
	}
	r.rm.InUse = func(context.Context, string) ([]string, error) { return nil, nil }
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err != nil {
		t.Errorf("nothing in use: %v", err)
	}
}

func TestARemovalOfAnUnknownOrBusyProjectChangesNothing(t *testing.T) {
	r := newRemoveRig(t)
	if _, err := r.rm.Remove(context.Background(), "nope"); err == nil || err.Reason != ReasonProjectUnknown || err.Code != "NOT_FOUND" {
		t.Errorf("unknown: %v", err)
	}
	if _, err := r.rm.Remove(context.Background(), "../etc"); err == nil || err.Reason != ReasonProjectUnknown {
		t.Errorf("a bad name: %v", err)
	}
	if err := r.h.reg.SetState("shyntr", StateRegistered, StateCloning); err != nil {
		t.Fatal(err)
	}
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err == nil || err.Reason != ReasonProjectBusy {
		t.Errorf("cloning: %v", err)
	}
	if _, serr := os.Lstat(filepath.Join(r.dest(), ".git")); serr != nil {
		t.Error("the clone of a project being cloned went")
	}
}

func TestForgetIsCalledOnceAfterTheEntryIsGoneAndNotOtherwise(t *testing.T) {
	r := newRemoveRig(t)
	var got []string
	r.rm.Forget = func(n string) {
		if _, ok := r.h.reg.Get(n); ok {
			t.Error("forget ran while the entry was still there")
		}
		got = append(got, n)
	}
	r.rm.InUse = func(context.Context, string) ([]string, error) { return []string{"w"}, nil }
	r.rm.Remove(context.Background(), "shyntr")
	if len(got) != 0 {
		t.Error("forget ran for a refused removal")
	}
	r.rm.InUse = nil
	r.rm.Remove(context.Background(), "shyntr")
	if !reflect.DeepEqual(got, []string{"shyntr"}) {
		t.Errorf("forget: %v", got)
	}
}

func TestACloneThatCannotBeRemovedIsSaidAndTheEntryStillGoes(t *testing.T) {
	r := newRemoveRig(t)
	sub := filepath.Join(r.dest(), "locked")
	os.Mkdir(sub, 0o755)
	os.WriteFile(filepath.Join(sub, "f"), nil, 0o644)
	// the folder is tracked-nothing: make git see it clean (an empty tracked-less file would be "new"), so add and commit it on origin's side too
	gitQuiet(t, r.git, r.src, "commit", "-q", "--allow-empty", "-m", "x")
	os.RemoveAll(sub)
	os.Mkdir(sub, 0o755)
	if err := os.Chmod(r.dest(), 0o555); err != nil { // the clone's own folder cannot lose an entry
		t.Fatal(err)
	}
	defer os.Chmod(r.dest(), 0o755)
	if os.Geteuid() == 0 {
		t.Skip("root can remove it")
	}
	res, err := r.rm.Remove(context.Background(), "shyntr")
	if err != nil || res.CloneKept != CloneKeptFailed {
		t.Errorf("%+v %v", res, err)
	}
	if _, ok := r.h.reg.Get("shyntr"); ok {
		t.Error("the entry stays")
	}
}

func TestTheRunnerKeepsTheFirstBytesOfStdoutOnlyWhenAsked(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	run := &ExecRunner{Path: git}
	env := []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "PATH=/usr/bin:/bin"}
	res, rerr := run.Run(context.Background(), RunSpec{Argv: []string{"git", "--version"}, Env: env, Dir: t.TempDir(), Capture: 3})
	if rerr != nil || string(res.Out) != "git" {
		t.Errorf("capture 3: %q %v", res.Out, rerr)
	}
	res, rerr = run.Run(context.Background(), RunSpec{Argv: []string{"git", "--version"}, Env: env, Dir: t.TempDir()})
	if rerr != nil || len(res.Out) != 0 {
		t.Errorf("no capture: %q %v", res.Out, rerr)
	}
	res, rerr = run.Run(context.Background(), RunSpec{Argv: []string{"git", "no-such-command-x"}, Env: env, Dir: t.TempDir(), Capture: 8})
	if rerr != nil || res.ExitCode == 0 || len(res.Out) != 0 {
		t.Errorf("a failing one: %+v %v", res, rerr)
	}
	hw := &headWriter{max: 4}
	hw.Write([]byte("ab"))
	hw.Write([]byte("cdef"))
	hw.Write([]byte("gh"))
	if string(hw.bytes()) != "abcd" {
		t.Errorf("headWriter: %q", hw.bytes())
	}
}

// A process that may not write the registry cannot remove a project, and then it touches nothing else: the clone stays and the answer is an error.
func TestAReadOnlyProcessRemovesNothingAndSaysSo(t *testing.T) {
	r := newRemoveRig(t)
	ro := open(t, r.h.cfg, false)
	rm := NewRemover(r.h.cfg, ro, r.rm.run)
	forgot := false
	rm.Forget = func(string) { forgot = true }
	res, err := rm.Remove(context.Background(), "shyntr")
	if err == nil || err.Reason != "store" || res.CloneKept != "" || forgot {
		t.Fatalf("%+v %v forgot=%v", res, err, forgot)
	}
	if _, serr := os.Lstat(filepath.Join(r.dest(), ".git")); serr != nil {
		t.Error("the clone was removed by a reader")
	}
	if _, ok := r.h.reg.Get("shyntr"); !ok {
		t.Error("the entry went")
	}
}

func TestWhatTheProjectHoldsThatCannotBeReadRefusesTheRemovalAndChangesNothing(t *testing.T) {
	r := newRemoveRig(t)
	r.rm.InUse = func(context.Context, string) ([]string, error) { return nil, errors.New("boom") }
	res, err := r.rm.Remove(context.Background(), "shyntr")
	if err == nil || err.Reason != "workspaces_unread" || err.Code != "INTERNAL" || len(res.Names) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, ok := r.h.reg.Get("shyntr"); !ok {
		t.Error("the entry went on a guess")
	}
	if _, serr := os.Lstat(filepath.Join(r.dest(), ".git")); serr != nil {
		t.Error("the clone went on a guess")
	}
}

func TestTheRunnerCanFeedAndDrainAGitThatStreams(t *testing.T) {
	cat, err := exec.LookPath("cat")
	if err != nil {
		t.Skip("cat is not installed")
	}
	run := &ExecRunner{Path: cat}
	var out bytes.Buffer
	res, rerr := run.Run(context.Background(), RunSpec{Argv: []string{"cat"}, Env: []string{"PATH=/usr/bin:/bin"}, Dir: t.TempDir(), Stdin: strings.NewReader("through"), Stdout: &out, Capture: 2})
	if rerr != nil || res.ExitCode != 0 || out.String() != "through" || len(res.Out) != 0 {
		t.Errorf("%q %+v %v", out.String(), res, rerr)
	}
}

// A bundle with a bad pack is not accepted: `git bundle verify` alone would pass it (it reads the header), restoring it does not.
func TestABundleWhoseObjectsAreDamagedDoesNotVerify(t *testing.T) {
	r := newRemoveRig(t)
	for i := 0; i < 6; i++ {
		b := make([]byte, 30000)
		if _, err := rand.Read(b); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(r.dest(), "f"+string(rune('a'+i))), []byte(base64.StdEncoding.EncodeToString(b)), 0o644)
		r.in(t, "add", "-A")
		r.in(t, "commit", "-q", "-m", "c")
	}
	good := filepath.Join(t.TempDir(), "ok.bundle")
	r.in(t, "bundle", "create", good, "--all")
	if err := r.rm.verifyBundle(context.Background(), good); err != nil {
		t.Fatalf("a good bundle: %v", err)
	}
	raw, _ := os.ReadFile(good)
	copy(raw[len(raw)/2:], "XXXXXXXX")
	bad := filepath.Join(t.TempDir(), "bad.bundle")
	os.WriteFile(bad, raw, 0o600)
	if err := r.rm.verifyBundle(context.Background(), bad); err == nil {
		t.Error("a bundle with a damaged pack was accepted")
	}
	if err := r.rm.verifyBundle(context.Background(), filepath.Join(t.TempDir(), "absent.bundle")); err == nil {
		t.Error("an absent bundle was accepted")
	}
}

// The clone's own configuration is not trusted: an external diff program or a textconv filter named in it never runs while the diff is made.
func TestNoProgramOfTheClonesConfigurationRunsWhileTheArchiveIsMade(t *testing.T) {
	r := newRemoveRig(t)
	dir := t.TempDir()
	script := filepath.Join(dir, "x.sh")
	mark := filepath.Join(dir, "ran")
	os.WriteFile(script, []byte("#!/bin/sh\ntouch "+mark+"\ncat \"$1\"\n"), 0o755)
	r.in(t, "config", "diff.external", script)
	r.in(t, "config", "diff.x.textconv", script)
	os.WriteFile(filepath.Join(r.dest(), ".git", "info", "attributes"), []byte("a.txt diff=x\n"), 0o644)
	r.change(t, "a.txt", "two, changed\n")
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err != nil {
		t.Fatal(err)
	}
	if _, serr := os.Lstat(mark); serr == nil {
		t.Error("a program of the clone's configuration ran")
	}
	if !strings.Contains(string(r.arch.files["worktree.diff"]), "+two, changed") {
		t.Errorf("the diff: %q", r.arch.files["worktree.diff"])
	}
}

func TestAListOfNewFilesOverItsBoundIsAnArchiveTooBigAndNothingIsRemoved(t *testing.T) {
	old := maxListBytes
	maxListBytes = 16
	defer func() { maxListBytes = old }()
	r := newRemoveRig(t)
	os.WriteFile(filepath.Join(r.dest(), "a-name-that-is-longer-than-the-bound.txt"), []byte("x"), 0o644)
	r.rm.Archive = func(ctx context.Context, n string, p func(ArchiveEmit) (int, error), v func(context.Context, string) error) (string, error) {
		_, err := p(func(_ string, r io.Reader) error { _, e := io.Copy(io.Discard, r); return e })
		return "", err
	}
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err == nil || err.Reason != ReasonArchiveTooBig {
		t.Errorf("%v", err)
	}
	if _, ok := r.h.reg.Get("shyntr"); !ok {
		t.Error("the entry went")
	}
}

// A writer of the archive that stops reading cannot leave git blocked, and an archive that was not read to its end does not count.
func TestAWriterThatStopsReadingFailsTheArchiveAndLeavesNothingRunning(t *testing.T) {
	r := newRemoveRig(t)
	r.rm.Archive = func(_ context.Context, _ string, p func(ArchiveEmit) (int, error), _ func(context.Context, string) error) (string, error) {
		_, err := p(func(string, io.Reader) error { return nil }) // takes the item and reads none of it
		return "20261230T120000Z", err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, err := r.rm.Remove(context.Background(), "shyntr")
		if err == nil || err.Reason != ReasonArchiveFailed {
			t.Errorf("%v", err)
		}
	}()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		t.Fatal("the removal hangs on a writer that does not read")
	}
	if _, ok := r.h.reg.Get("shyntr"); !ok {
		t.Error("the entry went")
	}
}

// FIX-2800-2 (E's P1-1 in #2829): no program of the clone's configuration runs while the archive is made: a clean or process filter named by .gitattributes or .git/info/attributes (git
// diff runs it over every modified tracked file), an fsmonitor, an include that names a program's configuration, a hooks path, an external diff, a textconv, a pager. Each case is its own
// clone with a program that leaves a mark; the diff must still be the true one.
func TestNoProgramOfTheClonesConfigurationRunsWhileTheArchiveIsMadeEveryWay(t *testing.T) {
	type setup func(t *testing.T, r *removeRig, script string)
	cases := map[string]setup{
		"clean filter, info/attributes": func(t *testing.T, r *removeRig, s string) {
			r.in(t, "config", "filter.evil.clean", s)
			os.WriteFile(filepath.Join(r.dest(), ".git", "info", "attributes"), []byte("* filter=evil\n"), 0o644)
		},
		"clean filter, .gitattributes": func(t *testing.T, r *removeRig, s string) {
			r.in(t, "config", "filter.evil.clean", s)
			os.WriteFile(filepath.Join(r.dest(), ".gitattributes"), []byte("* filter=evil\n"), 0o644)
		},
		"process filter": func(t *testing.T, r *removeRig, s string) {
			r.in(t, "config", "filter.evil.process", s)
			r.in(t, "config", "filter.evil.required", "false")
			os.WriteFile(filepath.Join(r.dest(), ".git", "info", "attributes"), []byte("* filter=evil\n"), 0o644)
		},
		"smudge filter": func(t *testing.T, r *removeRig, s string) {
			r.in(t, "config", "filter.evil.smudge", s)
			os.WriteFile(filepath.Join(r.dest(), ".git", "info", "attributes"), []byte("* filter=evil\n"), 0o644)
		},
		"fsmonitor": func(t *testing.T, r *removeRig, s string) { r.in(t, "config", "core.fsmonitor", s) },
		"hooks path": func(t *testing.T, r *removeRig, s string) {
			r.in(t, "config", "core.hooksPath", filepath.Dir(s))
			os.Rename(s, filepath.Join(filepath.Dir(s), "pre-commit"))
		},
		"include of a config with a filter": func(t *testing.T, r *removeRig, s string) {
			inc := filepath.Join(filepath.Dir(s), "inc.cfg")
			os.WriteFile(inc, []byte("[filter \"evil\"]\n\tclean = "+s+"\n"), 0o644)
			r.in(t, "config", "include.path", inc)
			os.WriteFile(filepath.Join(r.dest(), ".git", "info", "attributes"), []byte("* filter=evil\n"), 0o644)
		},
		"pager and editor and external diff": func(t *testing.T, r *removeRig, s string) {
			r.in(t, "config", "core.pager", s)
			r.in(t, "config", "core.editor", s)
			r.in(t, "config", "diff.external", s)
		},
	}
	for name, set := range cases {
		t.Run(name, func(t *testing.T) {
			r := newRemoveRig(t)
			dir := t.TempDir()
			script := filepath.Join(dir, "x.sh")
			mark := filepath.Join(dir, "ran")
			os.WriteFile(script, []byte("#!/bin/sh\ntouch "+mark+"\ncat\n"), 0o755)
			set(t, r, script)
			r.change(t, "a.txt", "two, changed\n")
			if _, err := r.rm.Remove(context.Background(), "shyntr"); err != nil {
				t.Fatal(err)
			}
			if _, serr := os.Lstat(mark); serr == nil {
				t.Error("a program of the clone's configuration ran")
			}
			if !strings.Contains(string(r.arch.files["worktree.diff"]), "+two, changed") {
				t.Errorf("the diff: %q", r.arch.files["worktree.diff"])
			}
			if len(r.arch.files["repo.bundle"]) == 0 {
				t.Error("no bundle")
			}
		})
	}
}

// FIX-2800-2 (E's P2-1 in #2829): from the first look until the end the project is marked as being removed: no workspace, no agent, no fetch and no new clone of it starts (they all refuse a
// project that is not cloned), also after a restart in the middle (the mark is in projects.json); a refusal gives the old state back.
func TestFromTheFirstLookTheProjectIsMarkedAsRemovingAndAnyRefusalGivesTheStateBack(t *testing.T) {
	r := newRemoveRig(t)
	stateNow := func() string { e, _ := r.h.reg.Get("shyntr"); return e.State }
	var inUseSaw, archiveSaw []string
	r.rm.InUse = func(context.Context, string) ([]string, error) {
		inUseSaw = append(inUseSaw, stateNow())
		return nil, nil
	}
	r.arch.during = func() {
		archiveSaw = append(archiveSaw, stateNow())
		if raw, err := os.ReadFile(filepath.Join(r.h.cfg.RegistryDir, "projects.json")); err != nil || !strings.Contains(string(raw), `"removing"`) {
			t.Errorf("the mark is not in the file the registry restarts from: %v %q", err, raw)
		}
	}
	r.arch.err = errors.New("no")
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err == nil {
		t.Fatal("a failed archive removed the project")
	}
	start := StateRegistered // the rig registers the project and clones it by hand
	if s := stateNow(); s != start {
		t.Errorf("after a refused removal the state is %q, want %q", s, start)
	}
	if len(inUseSaw) == 0 || inUseSaw[0] != StateRemoving || len(archiveSaw) != 1 || archiveSaw[0] != StateRemoving {
		t.Errorf("the project was not marked at the first look: in use saw %v, the archive saw %v", inUseSaw, archiveSaw)
	}
	// a workspace that is there gives the state back too
	r.arch.err = nil
	r.rm.InUse = func(context.Context, string) ([]string, error) { return []string{"w1"}, nil }
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err == nil || err.Reason != ReasonWorkspacesExist || stateNow() != start {
		t.Errorf("%v %q", err, stateNow())
	}
	// no workspace or agent can be made of a project that is being removed
	r.rm.InUse = nil
	r.arch.during = func() {
		for _, to := range []string{StateSessionReady, StateCloning} {
			if r.h.reg.SetState("shyntr", start, to) == nil {
				t.Errorf("a project being removed moved to %s as if it were cloned", to)
			}
		}
	}
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err != nil {
		t.Fatal(err)
	}
}

// A workspace that is made after the first look and before the entry goes is seen by the last look, and nothing is removed.
func TestAWorkspaceMadeWhileTheArchiveRunsStopsTheRemovalAtTheLastLook(t *testing.T) {
	r := newRemoveRig(t)
	calls := 0
	r.rm.InUse = func(context.Context, string) ([]string, error) {
		calls++
		if calls >= 2 {
			return []string{"late"}, nil
		}
		return nil, nil
	}
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err == nil || err.Reason != ReasonWorkspacesExist {
		t.Fatalf("%v", err)
	}
	if e, ok := r.h.reg.Get("shyntr"); !ok || e.State != StateRegistered {
		t.Errorf("the entry: %v %+v", ok, e)
	}
	if _, serr := os.Lstat(r.dest()); serr != nil {
		t.Error("the clone went")
	}
	if calls != 2 {
		t.Errorf("InUse was asked %d times, want 2 (the first look and the last)", calls)
	}
}

// After a restart in the middle the project is still marked, and the person can remove it (the mark is not a dead end).
func TestAProjectLeftMarkedAsRemovingByARestartCanBeRemoved(t *testing.T) {
	r := newRemoveRig(t)
	if err := r.h.reg.SetState("shyntr", StateRegistered, StateRemoving); err != nil {
		t.Fatal(err)
	}
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err != nil {
		t.Fatalf("%v", err)
	}
	if _, ok := r.h.reg.Get("shyntr"); ok {
		t.Error("the entry stayed")
	}
}

// #2829 P2-2: a folder with nothing in it (a clone that never started) is no clone: it goes without an archive; a folder with something in it that is no clone is still archived or refused.
func TestAnEmptyFolderOfTheProjectGoesWithoutAnArchive(t *testing.T) {
	r := newRemoveRig(t)
	if err := os.RemoveAll(r.dest()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.dest(), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err != nil {
		t.Fatalf("%v", err)
	}
	if r.arch.called != 0 {
		t.Errorf("an empty folder was archived (%d)", r.arch.called)
	}
	if _, serr := os.Lstat(r.dest()); serr == nil {
		t.Error("the empty folder stayed")
	}
	r2 := newRemoveRig(t)
	os.RemoveAll(r2.dest())
	os.MkdirAll(r2.dest(), 0o755)
	os.WriteFile(filepath.Join(r2.dest(), "x"), []byte("x"), 0o644)
	r2.arch.err = errors.New("no")
	if _, err := r2.rm.Remove(context.Background(), "shyntr"); err == nil || r2.arch.called != 1 {
		t.Errorf("a folder with a file in it: %v, archive called %d", err, r2.arch.called)
	}
}

// A link inside the clone's git directory is never followed or copied: the archive fails and nothing is removed.
func TestALinkInTheClonesGitDirectoryFailsTheArchiveAndNothingIsRemoved(t *testing.T) {
	r := newRemoveRig(t)
	secret := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(secret, []byte("x"), 0o600)
	if err := os.Symlink(secret, filepath.Join(r.dest(), ".git", "refs", "heads", "evil")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err == nil || err.Reason != ReasonArchiveFailed {
		t.Fatalf("%v", err)
	}
	if _, ok := r.h.reg.Get("shyntr"); !ok {
		t.Error("the entry went")
	}
	if _, serr := os.Lstat(r.dest()); serr != nil {
		t.Error("the clone went")
	}
}

// An index split into a shared index is copied with it: the diff is the true one.
func TestACloneWithASplitIndexIsArchivedWithItsTrueDiff(t *testing.T) {
	r := newRemoveRig(t)
	r.in(t, "update-index", "--split-index")
	r.change(t, "a.txt", "two, changed\n")
	r.in(t, "add", "a.txt")
	os.WriteFile(filepath.Join(r.dest(), "a.txt"), []byte("three\n"), 0o644)
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err != nil {
		t.Fatal(err)
	}
	if d := string(r.arch.files["worktree.diff"]); !strings.Contains(d, "+three") {
		t.Errorf("the diff: %q", d)
	}
}

// FIX-2800-2 (A's P3-1 in #2806): a repository inside the clone that git only lists as a directory ("vendor/lib/"), or a checked-out submodule, is not in the bundle, the diff or the tar: the removal
// is refused by name BEFORE anything is archived or removed, never as a bare "archive failed".
func TestANestedRepositoryOrACheckedOutSubmoduleRefusesTheRemovalByName(t *testing.T) {
	r := newRemoveRig(t)
	nested := filepath.Join(r.dest(), "vendor", "lib")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	gitQuiet(t, r.git, nested, "init", "-q")
	os.WriteFile(filepath.Join(nested, "x.txt"), []byte("x\n"), 0o644)
	os.WriteFile(filepath.Join(r.dest(), "plain.txt"), []byte("p\n"), 0o644)
	res, err := r.rm.Remove(context.Background(), "shyntr")
	var e *Error
	if !errors.As(err, &e) || e.Reason != ReasonNestedRepository || e.Code != "CONFLICT" || !reflect.DeepEqual(res.Nested, []string{"vendor/lib"}) {
		t.Fatalf("%v %+v", err, res)
	}
	if _, ok := r.h.reg.Get("shyntr"); !ok {
		t.Error("the project went")
	}
	if _, serr := os.Lstat(r.dest()); serr != nil {
		t.Error("the clone went")
	}
	if len(r.arch.files) != 0 {
		t.Errorf("something was archived: %v", r.arch.files)
	}
	// a nested repository that is ignored is not listed by git: it does not refuse
	os.RemoveAll(nested)
	os.WriteFile(filepath.Join(r.dest(), ".gitignore"), []byte("vendor/\n"), 0o644)
	os.MkdirAll(nested, 0o755)
	gitQuiet(t, r.git, nested, "init", "-q")
	if _, err := r.rm.Remove(context.Background(), "shyntr"); err != nil {
		t.Errorf("an ignored nested repository refuses: %v", err)
	}
}

func TestACheckedOutSubmoduleIsNamedToo(t *testing.T) {
	r := newRemoveRig(t)
	sub := filepath.Join(t.TempDir(), "sub")
	os.MkdirAll(sub, 0o755)
	gitQuiet(t, r.git, sub, "init", "-q")
	os.WriteFile(filepath.Join(sub, "s.txt"), []byte("s\n"), 0o644)
	gitQuiet(t, r.git, sub, "add", ".")
	gitQuiet(t, r.git, sub, "commit", "-q", "-m", "s")
	gitQuiet(t, r.git, r.dest(), "-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "deps/sub")
	res, err := r.rm.Remove(context.Background(), "shyntr")
	var e *Error
	if !errors.As(err, &e) || e.Reason != ReasonNestedRepository || !reflect.DeepEqual(res.Nested, []string{"deps/sub"}) {
		t.Fatalf("%v %+v", err, res)
	}
}

// FIX-2877-2 (PROJECT-KEY, D211): a removed project leaves no key of its own behind without saying so: ForgetKey runs once the entry is gone (never for a refused removal) and the result says whether
// there was a key.
func TestARemovedProjectForgetsItsOwnKeyAndTheResultSaysSo(t *testing.T) {
	r := newRemoveRig(t)
	var got []string
	had := true
	r.rm.ForgetKey = func(n string) bool {
		if _, ok := r.h.reg.Get(n); ok {
			t.Error("the key was forgotten while the entry was still there")
		}
		got = append(got, n)
		return had
	}
	r.rm.InUse = func(context.Context, string) ([]string, error) { return []string{"w"}, nil }
	r.rm.Remove(context.Background(), "shyntr")
	if len(got) != 0 {
		t.Error("the key was forgotten for a refused removal")
	}
	r.rm.InUse = nil
	res, err := r.rm.Remove(context.Background(), "shyntr")
	if err != nil || !reflect.DeepEqual(got, []string{"shyntr"}) || !res.KeyRemoved {
		t.Fatalf("%v %v %+v", err, got, res)
	}
}
