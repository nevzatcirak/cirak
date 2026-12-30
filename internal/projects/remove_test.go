package projects

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// PROJECT-REMOVE (D219 (8)): the entry goes; the clone goes only when nothing in it is missing from GitHub, read by a REAL git.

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
	h   *harness
	rm  *Remover
	git string
	src string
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
	return &removeRig{h: h, rm: rm, git: git, src: src}
}

func (r *removeRig) dest() string { return filepath.Join(r.h.cfg.CloneRoot, "shyntr") }
func (r *removeRig) in(t *testing.T, args ...string) string {
	return gitQuiet(t, r.git, r.dest(), args...)
}

func TestACleanCloneGoesWithItsEntry(t *testing.T) {
	r := newRemoveRig(t)
	res, err := r.rm.Remove(context.Background(), "shyntr")
	if err != nil || res.CloneKept != "" || len(res.Names) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, serr := os.Lstat(r.dest()); !os.IsNotExist(serr) {
		t.Error("the clone is still there")
	}
	if _, ok := r.h.reg.Get("shyntr"); ok {
		t.Error("the entry is still there")
	}
	// the clone root itself and a neighbour are untouched
	if _, serr := os.Stat(r.h.cfg.CloneRoot); serr != nil {
		t.Error("the clone root went")
	}
}

func TestACloneWithSomethingNotAtGitHubStaysAndTheEntryGoes(t *testing.T) {
	for name, mk := range map[string]func(t *testing.T, r *removeRig){
		"a changed tracked file": func(t *testing.T, r *removeRig) {
			os.WriteFile(filepath.Join(r.dest(), "a.txt"), []byte("two\n"), 0o644)
		},
		"a new file": func(t *testing.T, r *removeRig) {
			os.WriteFile(filepath.Join(r.dest(), "new.txt"), []byte("x\n"), 0o644)
		},
		"a new file in a new folder": func(t *testing.T, r *removeRig) {
			os.MkdirAll(filepath.Join(r.dest(), "d", "e"), 0o755)
			os.WriteFile(filepath.Join(r.dest(), "d", "e", "x.txt"), []byte("x\n"), 0o644)
		},
		"a commit no remote holds": func(t *testing.T, r *removeRig) {
			os.WriteFile(filepath.Join(r.dest(), "a.txt"), []byte("two\n"), 0o644)
			r.in(t, "commit", "-q", "-a", "-m", "two")
		},
		"a commit on another branch": func(t *testing.T, r *removeRig) {
			r.in(t, "checkout", "-q", "-b", "side")
			os.WriteFile(filepath.Join(r.dest(), "s.txt"), []byte("s\n"), 0o644)
			r.in(t, "add", "s.txt")
			r.in(t, "commit", "-q", "-m", "side")
			r.in(t, "checkout", "-q", "main")
		},
		"a stash": func(t *testing.T, r *removeRig) {
			os.WriteFile(filepath.Join(r.dest(), "a.txt"), []byte("two\n"), 0o644)
			r.in(t, "stash", "-q")
		},
		"a tag of its own": func(t *testing.T, r *removeRig) {
			os.WriteFile(filepath.Join(r.dest(), "a.txt"), []byte("two\n"), 0o644)
			r.in(t, "commit", "-q", "-a", "-m", "two")
			r.in(t, "tag", "v1")
			r.in(t, "reset", "-q", "--hard", "origin/main")
		},
	} {
		r := newRemoveRig(t)
		mk(t, r)
		res, err := r.rm.Remove(context.Background(), "shyntr")
		if err != nil || res.CloneKept != CloneKeptUnsaved {
			t.Errorf("%s: %+v %v", name, res, err)
		}
		if _, serr := os.Lstat(filepath.Join(r.dest(), ".git")); serr != nil {
			t.Errorf("%s: the clone was touched", name)
		}
		if _, ok := r.h.reg.Get("shyntr"); ok {
			t.Errorf("%s: the entry stays", name)
		}
	}
}

func TestWhatGitIgnoresAndWhatOriginHoldsDoesNotKeepTheClone(t *testing.T) {
	r := newRemoveRig(t)
	os.WriteFile(filepath.Join(r.dest(), "build.log"), []byte("x\n"), 0o644) // ignored by the project's own .gitignore
	r.in(t, "branch", "copy")                                                // a local branch at a commit that origin holds
	res, err := r.rm.Remove(context.Background(), "shyntr")
	if err != nil || res.CloneKept != "" {
		t.Fatalf("%+v %v", res, err)
	}
	if _, serr := os.Lstat(r.dest()); !os.IsNotExist(serr) {
		t.Error("the clone stayed")
	}
}

func TestACloneThatCannotBeReadStaysUntouched(t *testing.T) {
	// not a git directory
	r := newRemoveRig(t)
	os.RemoveAll(filepath.Join(r.dest(), ".git"))
	if res, err := r.rm.Remove(context.Background(), "shyntr"); err != nil || res.CloneKept != CloneKeptUnread {
		t.Errorf("no .git: %+v %v", res, err)
	}
	if _, serr := os.Lstat(filepath.Join(r.dest(), "a.txt")); serr != nil {
		t.Error("a folder without .git was removed")
	}
	// a link where the clone should be: never followed, never removed
	r = newRemoveRig(t)
	other := t.TempDir()
	os.WriteFile(filepath.Join(other, "keep"), []byte("k"), 0o644)
	os.RemoveAll(r.dest())
	if err := os.Symlink(other, r.dest()); err != nil {
		t.Fatal(err)
	}
	if res, err := r.rm.Remove(context.Background(), "shyntr"); err != nil || res.CloneKept != CloneKeptUnread {
		t.Errorf("a link: %+v %v", res, err)
	}
	if _, serr := os.Stat(filepath.Join(other, "keep")); serr != nil {
		t.Error("the link's target was touched")
	}
	if _, serr := os.Lstat(r.dest()); serr != nil {
		t.Error("the link was removed")
	}
	// .git is a link
	r = newRemoveRig(t)
	g := filepath.Join(t.TempDir(), "elsewhere")
	os.Rename(filepath.Join(r.dest(), ".git"), g)
	os.Symlink(g, filepath.Join(r.dest(), ".git"))
	if res, err := r.rm.Remove(context.Background(), "shyntr"); err != nil || res.CloneKept != CloneKeptUnread {
		t.Errorf(".git a link: %+v %v", res, err)
	}
	// git cannot be started, or fails
	for name, run := range map[string]Runner{
		"not started": &fakeRunner{fn: func(context.Context, RunSpec) (RunResult, error) { return RunResult{}, ErrNotStarted }},
		"exit 128":    &fakeRunner{fn: func(context.Context, RunSpec) (RunResult, error) { return RunResult{ExitCode: 128}, nil }},
	} {
		r = newRemoveRig(t)
		r.rm.run = run
		if res, err := r.rm.Remove(context.Background(), "shyntr"); err != nil || res.CloneKept != CloneKeptUnread {
			t.Errorf("%s: %+v %v", name, res, err)
		}
		if _, serr := os.Lstat(filepath.Join(r.dest(), ".git")); serr != nil {
			t.Errorf("%s: the clone was removed", name)
		}
	}
	// a plain file, and an absent clone
	r = newRemoveRig(t)
	os.RemoveAll(r.dest())
	if res, err := r.rm.Remove(context.Background(), "shyntr"); err != nil || res.CloneKept != "" {
		t.Errorf("absent: %+v %v", res, err)
	}
	r = newRemoveRig(t)
	os.RemoveAll(r.dest())
	os.WriteFile(r.dest(), []byte("f"), 0o644)
	if res, err := r.rm.Remove(context.Background(), "shyntr"); err != nil || res.CloneKept != CloneKeptUnread {
		t.Errorf("a file: %+v %v", res, err)
	}
	if _, serr := os.Lstat(r.dest()); serr != nil {
		t.Error("a file was removed")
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
