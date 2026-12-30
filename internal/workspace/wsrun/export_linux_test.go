//go:build linux

package wsrun

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// WS-DELETE-2 (ADR-038 A14 slice 2): the export command runs real git over a work tree and writes four files; what a repository can make git run is turned off.

func needGit(t *testing.T) string {
	t.Helper()
	g, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	return g
}

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	c := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "init.defaultBranch=main"}, args...)...)
	c.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	b, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, b)
	}
	return string(b)
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// workTree is a repository with two branches, a tracked change, a staged one, an untracked file, a link, an ignored file and one stash.
func workTree(t *testing.T) string {
	t.Helper()
	w := filepath.Join(t.TempDir(), "work")
	if err := os.Mkdir(w, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, w, "init", "-q")
	write(t, filepath.Join(w, ".gitignore"), "ignored.txt\n")
	write(t, filepath.Join(w, "a.txt"), "one\n")
	gitIn(t, w, "add", "-A")
	gitIn(t, w, "commit", "-q", "-m", "first")
	gitIn(t, w, "branch", "side")
	write(t, filepath.Join(w, "a.txt"), "one\ntwo\n")
	gitIn(t, w, "stash", "push", "-q")
	write(t, filepath.Join(w, "a.txt"), "one\nchanged\n")
	write(t, filepath.Join(w, "staged.txt"), "staged\n")
	gitIn(t, w, "add", "staged.txt")
	write(t, filepath.Join(w, "new", "untracked.txt"), "untracked\n")
	write(t, filepath.Join(w, "ignored.txt"), "ignored\n")
	if err := os.Symlink("/etc/passwd", filepath.Join(w, "link")); err != nil {
		t.Fatal(err)
	}
	return w
}

func runExport(t *testing.T, w string, max int64) (int, string, string) {
	t.Helper()
	g := needGit(t)
	s := t.TempDir()
	var se bytes.Buffer
	return exportUnder(w, s, max, g, Options{Stderr: &se}), s, se.String()
}

func tarNames(t *testing.T, p string) map[string]*tar.Header {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	out := map[string]*tar.Header{}
	tr := tar.NewReader(f)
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

func TestExportWritesTheBundleTheDiffTheUntrackedFilesAndTheStashCount(t *testing.T) {
	w := workTree(t)
	code, s, se := runExport(t, w, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	if out := gitIn(t, w, "bundle", "verify", filepath.Join(s, ExportBundle)); !strings.Contains(out, "okay") {
		t.Errorf("bundle verify: %s", out)
	}
	if heads := gitIn(t, w, "bundle", "list-heads", filepath.Join(s, ExportBundle)); !strings.Contains(heads, "refs/heads/main") || !strings.Contains(heads, "refs/heads/side") {
		t.Errorf("the bundle does not hold every branch:\n%s", heads)
	}
	d, _ := os.ReadFile(filepath.Join(s, ExportDiff))
	if !strings.Contains(string(d), "+changed") || !strings.Contains(string(d), "staged.txt") {
		t.Errorf("the diff misses the tracked and the staged change:\n%s", d)
	}
	names := tarNames(t, filepath.Join(s, ExportUntracked))
	if names["new/untracked.txt"] == nil || names["link"] == nil || names["link"].Typeflag != tar.TypeSymlink || names["link"].Linkname != "/etc/passwd" {
		t.Errorf("the untracked tar: %v", names)
	}
	if names["ignored.txt"] != nil || names["a.txt"] != nil || names["staged.txt"] != nil {
		t.Errorf("the untracked tar holds ignored or tracked files: %v", names)
	}
	if b, _ := os.ReadFile(filepath.Join(s, ExportStashes)); string(b) != "1\n" {
		t.Errorf("stashes: %q", b)
	}
	for _, n := range []string{ExportBundle, ExportDiff, ExportUntracked, ExportStashes} {
		if i, err := os.Lstat(filepath.Join(s, n)); err != nil || i.Mode().Perm() != 0o660 {
			t.Errorf("%s: %v %v", n, i, err)
		}
	}
}

func TestExportRunsNothingARepositoryNamesAsACommand(t *testing.T) {
	w := workTree(t)
	write(t, filepath.Join(w, "b.dat"), "b\n") // committed BEFORE the hostile configuration exists: the test's own git must not run it
	write(t, filepath.Join(w, "c.dat"), "c\n")
	gitIn(t, w, "add", "b.dat", "c.dat")
	gitIn(t, w, "commit", "-q", "-m", "dat")
	marker := filepath.Join(t.TempDir(), "RAN")
	script := filepath.Join(t.TempDir(), "x.sh")
	write(t, script, "#!/bin/sh\necho ran >> "+marker+"\nexit 0\n")
	_ = os.Chmod(script, 0o755)
	hooks := filepath.Join(t.TempDir(), "hooks")
	for _, h := range []string{"pre-commit", "post-checkout", "reference-transaction", "pre-auto-gc", "fsmonitor-watchman"} {
		write(t, filepath.Join(hooks, h), "#!/bin/sh\necho ran >> "+marker+"\nexit 0\n")
		_ = os.Chmod(filepath.Join(hooks, h), 0o755)
	}
	cfg := "\n[core]\n\tfsmonitor = " + script + "\n\thooksPath = " + hooks + "\n\tpager = " + script + "\n\tsshCommand = " + script + "\n[diff]\n\texternal = " + script +
		"\n[diff \"evil\"]\n\ttextconv = " + script + "\n\tcommand = " + script + "\n[filter \"evil\"]\n\tclean = " + script + "\n\tsmudge = " + script + "\n[filter \"ev.il\"]\n\tclean = " + script + "\n\trequired = true\n[filter \"p\"]\n\tprocess = " + script + "\n\trequired = true\n[alias]\n\tstash = !" + script + "\n"
	f, err := os.OpenFile(filepath.Join(w, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(cfg)
	_ = f.Close()
	write(t, filepath.Join(w, "b.dat"), "b2\n")
	write(t, filepath.Join(w, "c.dat"), "c2\n")
	write(t, filepath.Join(w, ".gitattributes"), "*.txt diff=evil filter=evil\nb.dat filter=ev.il\nc.dat filter=p\n")
	code, s, se := runExport(t, w, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	if d, _ := os.ReadFile(filepath.Join(s, ExportDiff)); !strings.Contains(string(d), "+b2") || !strings.Contains(string(d), "+c2") {
		t.Errorf("a filter driver replaced by `cat` must leave the working files' content in the diff:\n%s", d)
	}
	if _, err := os.Stat(marker); err == nil {
		b, _ := os.ReadFile(marker)
		t.Fatalf("something the repository names was run: %s", b)
	}
}

func TestExportOfARepositoryWithNoCommitHasNoBundleAndTheStagedDiff(t *testing.T) {
	w := filepath.Join(t.TempDir(), "work")
	_ = os.Mkdir(w, 0o755)
	gitIn(t, w, "init", "-q")
	write(t, filepath.Join(w, "s.txt"), "staged\n")
	gitIn(t, w, "add", "s.txt")
	write(t, filepath.Join(w, "u.txt"), "u\n")
	code, s, se := runExport(t, w, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	if _, err := os.Lstat(filepath.Join(s, ExportBundle)); err == nil {
		t.Error("a bundle of a repository with no ref")
	}
	if d, _ := os.ReadFile(filepath.Join(s, ExportDiff)); !strings.Contains(string(d), "s.txt") {
		t.Errorf("diff: %s", d)
	}
	if b, _ := os.ReadFile(filepath.Join(s, ExportStashes)); string(b) != "0\n" {
		t.Errorf("stashes %q", b)
	}
}

func TestExportThatWouldPassItsBoundEndsWithTheOverBoundCode(t *testing.T) {
	w := workTree(t)
	write(t, filepath.Join(w, "big.bin"), strings.Repeat("x", 4096))
	for _, max := range []int64{200, 1500} {
		if code, _, _ := runExport(t, w, max); code != ExitExportOverBound {
			t.Errorf("max %d: exit %d, want %d", max, code, ExitExportOverBound)
		}
	}
}

func TestExportRefusesAScratchThatIsNotEmptyAndACommandLineThatIsNotItsOwn(t *testing.T) {
	g := needGit(t)
	w := workTree(t)
	s := t.TempDir()
	write(t, filepath.Join(s, "left"), "x")
	if code := exportUnder(w, s, 1<<20, g, Options{}); code != 1 {
		t.Errorf("a scratch with a file: %d", code)
	}
	for _, argv := range [][]string{{"export"}, {"export", "0"}, {"export", "-1"}, {"export", "010"}, {"export", "5", "6"}, {"export", "x"}} {
		if code := export(argv, Options{}); code != 125 {
			t.Errorf("%v: %d, want 125", argv, code)
		}
	}
}

func TestExportNeverFollowsAnUntrackedLinkOrReadsOutsideTheTree(t *testing.T) {
	w := workTree(t)
	secret := filepath.Join(t.TempDir(), "secret")
	write(t, secret, "SECRET")
	if err := os.Symlink(secret, filepath.Join(w, "to-secret")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(secret), filepath.Join(w, "dirlink")); err != nil {
		t.Fatal(err)
	}
	code, s, se := runExport(t, w, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	b, _ := os.ReadFile(filepath.Join(s, ExportUntracked))
	if bytes.Contains(b, []byte("SECRET")) {
		t.Error("a link was followed")
	}
	n := tarNames(t, filepath.Join(s, ExportUntracked))
	if n["to-secret"] == nil || n["to-secret"].Typeflag != tar.TypeSymlink || n["dirlink"] == nil || n["dirlink"].Typeflag != tar.TypeSymlink {
		t.Errorf("links: %v", n)
	}
}

// the closed command line and environment, pinned as they are (some of them can fire nothing today and are what the next command of the export would depend on)
func TestTheExportsGitIsGivenAClosedEnvironmentAndTheClosedConfiguration(t *testing.T) {
	g := &exportGit{git: "git", work: "/work"}
	env := strings.Join(g.env(), "\n")
	for _, k := range []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/nonexistent", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_PAGER=cat"} {
		if !strings.Contains(env, k) {
			t.Errorf("the environment lacks %s", k)
		}
	}
	args := strings.Join(g.args("diff"), " ")
	for _, k := range []string{"-C /work", "core.hooksPath=/dev/null", "core.fsmonitor=false", "core.pager=cat", "safe.directory=/work", "diff.external=", "protocol.allow=never", "--no-pager"} {
		if !strings.Contains(args, k) {
			t.Errorf("the command line lacks %s: %s", k, args)
		}
	}
	if len(g.env()) != 10 {
		t.Errorf("the environment is not the closed one: %v", g.env())
	}
}

// FIX-2052 (P2-1 of review #2065): `git diff HEAD` over a gitlink (an embedded repository that was `git add`ed) runs `git status` inside it with THAT repository's own .git/config, so its
// filter's clean command ran in the helper. The diff is made with --ignore-submodules=all: nothing inside the nested repository is looked at.
func TestExportRunsNothingANestedRepositoryNamesAsACommand(t *testing.T) {
	w := workTree(t)
	sub := filepath.Join(w, "sub")
	write(t, filepath.Join(sub, "x.dat"), "x\n")
	gitIn(t, sub, "init", "-q")
	gitIn(t, sub, "add", "x.dat")
	gitIn(t, sub, "commit", "-q", "-m", "sub")
	gitIn(t, w, "add", "sub") // a gitlink; no .gitmodules needed
	gitIn(t, w, "commit", "-q", "-m", "gitlink")
	marker := filepath.Join(t.TempDir(), "RAN")
	script := filepath.Join(t.TempDir(), "x.sh")
	write(t, script, "#!/bin/sh\necho ran >> "+marker+"\ncat\n")
	_ = os.Chmod(script, 0o755)
	f, err := os.OpenFile(filepath.Join(sub, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\n[filter \"evil\"]\n\tclean = " + script + "\n[core]\n\tfsmonitor = " + script + "\n")
	_ = f.Close()
	write(t, filepath.Join(sub, ".gitattributes"), "x.dat filter=evil\n")
	write(t, filepath.Join(sub, "x.dat"), "y\n") // a same-size change inside the nested repository: its status would run the filter
	code, s, se := runExport(t, w, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	if _, err := os.Stat(marker); err == nil {
		b, _ := os.ReadFile(marker)
		t.Fatalf("a command named by the nested repository was run: %s", b)
	}
	if d, _ := os.ReadFile(filepath.Join(s, ExportDiff)); strings.Contains(string(d), "+y") || !strings.Contains(string(d), "+changed") {
		t.Errorf("the diff must hold the parent's own change and nothing of the nested repository:\n%s", d)
	}
}

// Every command that compares the work tree says so: the diff has --ignore-submodules=all (a test of the command line, since a nested repository's own configuration is what it guards).
func TestTheExportsDiffIgnoresSubmodulesAndNoOtherCommandComparesTheTree(t *testing.T) {
	b, err := os.ReadFile("export_linux.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"--ignore-submodules=all"`) {
		t.Error("the export's diff does not ignore submodules")
	}
	for _, bad := range []string{`"status"`, `"add"`, `"checkout"`, `"submodule"`} {
		if strings.Contains(string(b), bad) {
			t.Errorf("the export runs git %s", bad)
		}
	}
}

// ADR-022 A2 2.1 (layout 2): /work is not a repository, each /work/<agent> is. Each repository is exported under its own prefix; the stash counts are summed; the list of agents is written.
func TestExportOfALayout2WorkTreeHasOneSetOfFilesPerAgent(t *testing.T) {
	w := workTree(t)
	top := t.TempDir()
	if err := os.Rename(w, filepath.Join(top, "main")); err != nil {
		t.Fatal(err)
	}
	w2 := filepath.Join(top, "second")
	if err := os.Mkdir(w2, 0o755); err != nil {
		t.Fatal(err)
	}
	gitIn(t, w2, "init", "-q")
	write(t, filepath.Join(w2, "b.txt"), "b\n")
	gitIn(t, w2, "add", "-A")
	gitIn(t, w2, "commit", "-q", "-m", "b")
	write(t, filepath.Join(w2, "b.txt"), "b\nchanged\n")
	if err := os.Mkdir(filepath.Join(top, "not-a-repo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(top, "second"), filepath.Join(top, "linked")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(top, "stray.txt"), "x\n")
	code, s, se := runExport(t, top, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	for _, n := range []string{"main.work.bundle", "main.working-tree.diff", "main.untracked.tar", "second.work.bundle", "second.working-tree.diff", "second.untracked.tar", "stashes", "repos"} {
		if _, err := os.Stat(filepath.Join(s, n)); err != nil {
			t.Errorf("no %s: %v", n, err)
		}
	}
	for _, n := range []string{"work.bundle", "working-tree.diff", "linked.work.bundle", "not-a-repo.work.bundle"} {
		if _, err := os.Stat(filepath.Join(s, n)); err == nil {
			t.Errorf("%s exists", n)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(s, "repos")); string(b) != "main\nsecond\n" {
		t.Errorf("repos %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(s, "stashes")); string(b) != "1\n" {
		t.Errorf("stashes %q", b)
	}
	if d, _ := os.ReadFile(filepath.Join(s, "second.working-tree.diff")); !strings.Contains(string(d), "+changed") {
		t.Errorf("second's diff: %s", d)
	}
}

// FIX-2082 (review #2075 P2-2): thirty-two repositories are exported; a thirty-third REFUSES the export (the over-bound word), it is never left out in silence.
func TestExportOfALayout2WorkTreeExportsThirtyTwoRepositoriesAndRefusesMore(t *testing.T) {
	mk := func(n int) string {
		top := t.TempDir()
		for i := 0; i < n; i++ {
			d := filepath.Join(top, "a"+string(rune('a'+i/26))+string(rune('a'+i%26)))
			if err := os.Mkdir(d, 0o755); err != nil {
				t.Fatal(err)
			}
			gitIn(t, d, "init", "-q")
		}
		return top
	}
	code, s, se := runExport(t, mk(maxExportRepos), 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	b, _ := os.ReadFile(filepath.Join(s, "repos"))
	if n := strings.Count(string(b), "\n"); n != maxExportRepos {
		t.Errorf("%d repositories exported, want %d", n, maxExportRepos)
	}
	code, s, _ = runExport(t, mk(maxExportRepos+1), 1<<20)
	if code != ExitExportOverBound {
		t.Errorf("33 repositories: exit %d, want %d", code, ExitExportOverBound)
	}
	if ents, _ := os.ReadDir(s); len(ents) != 0 {
		t.Errorf("a refused export left %d files", len(ents))
	}
}

// FIX-2082 (P3-2 of #2065): max bounds the scratch directory as a whole. Three repositories each with a diff under max but over it together are refused.
func TestExportBoundsTheScratchDirectoryAsAWhole(t *testing.T) {
	top := t.TempDir()
	for _, n := range []string{"aa", "bb", "cc"} {
		d := filepath.Join(top, n)
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		gitIn(t, d, "init", "-q")
		write(t, filepath.Join(d, "f.txt"), strings.Repeat("x", 3000))
	}
	// each repository's untracked.tar is ~4 KiB; 3 together are ~12 KiB
	if code, _, se := runExport(t, top, 1<<20); code != 0 {
		t.Fatalf("with room: exit %d: %s", code, se)
	}
	if code, _, _ := runExport(t, top, 9000); code != ExitExportOverBound {
		t.Errorf("three files of ~4 KiB under a bound of 9000: exit %d, want %d", code, ExitExportOverBound)
	}
}

// FIX-2082 (review #2075 P2-1): a filter driver whose NAME holds an `=` is no command-line -c argument (`-c filter.a=b.clean=cat` is the key `filter.a`), so its command ran. The closings now go
// in through GIT_CONFIG_COUNT/KEY/VALUE, which take a key as it is; and every key that names a program is closed whatever its section, from a closed list of variable names.
func TestExportRunsNoFilterWhoseNameHoldsAnEqualsSignOrOtherAwkwardCharacters(t *testing.T) {
	for _, name := range []string{"a=b", "a=", "=", "x y", "d.o.t", `q"uote`, "back\\slash", "semi;colon", "$(id)", "ünï", "a'b", "tab\tname"} {
		w := workTree(t)
		write(t, filepath.Join(w, "b.dat"), "b\n")
		gitIn(t, w, "add", "b.dat")
		gitIn(t, w, "commit", "-q", "-m", "dat")
		marker := filepath.Join(t.TempDir(), "RAN")
		script := filepath.Join(t.TempDir(), "x.sh")
		write(t, script, "#!/bin/sh\necho ran >> "+marker+"\ncat\n")
		_ = os.Chmod(script, 0o755)
		esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(name)
		f, err := os.OpenFile(filepath.Join(w, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString("\n[filter \"" + esc + "\"]\n\tclean = " + script + "\n\tsmudge = " + script + "\n\tprocess = " + script + "\n")
		_ = f.Close()
		write(t, filepath.Join(w, ".gitattributes"), "*.dat filter="+name+"\n")
		write(t, filepath.Join(w, "b.dat"), "B\n")
		code, s, se := runExport(t, w, 1<<20)
		if code != 0 {
			t.Errorf("%q: exit %d: %s", name, code, se)
			continue
		}
		if _, err := os.Stat(marker); err == nil {
			t.Errorf("a filter named %q was run", name)
		}
		if d, _ := os.ReadFile(filepath.Join(s, ExportDiff)); !strings.Contains(string(d), "+B") {
			t.Errorf("%q: the diff does not hold the file's content:\n%s", name, d)
		}
	}
}

func TestExportRunsNothingAnIncludedConfigurationOrAnotherProgramKeyNames(t *testing.T) {
	w := workTree(t)
	write(t, filepath.Join(w, "b.dat"), "b\n")
	gitIn(t, w, "add", "b.dat")
	gitIn(t, w, "commit", "-q", "-m", "dat")
	marker := filepath.Join(t.TempDir(), "RAN")
	script := filepath.Join(t.TempDir(), "x.sh")
	write(t, script, "#!/bin/sh\necho ran >> "+marker+"\ncat\n")
	_ = os.Chmod(script, 0o755)
	inc := filepath.Join(t.TempDir(), "inc.conf")
	write(t, inc, "[filter \"a=b\"]\n\tclean = "+script+"\n[diff \"x\"]\n\ttextconv = "+script+"\n\tcommand = "+script+"\n[merge \"m\"]\n\tdriver = "+script+"\n[credential]\n\thelper = "+script+"\n[core]\n\teditor = "+script+"\n\taskPass = "+script+"\n\tgitProxy = "+script+"\n\talternateRefsCommand = "+script+"\n[uploadpack]\n\tpackObjectsHook = "+script+"\n[gpg]\n\tprogram = "+script+"\n[sequence]\n\teditor = "+script+"\n")
	f, _ := os.OpenFile(filepath.Join(w, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("\n[include]\n\tpath = " + inc + "\n[extensions]\n\tworktreeConfig = false\n")
	_ = f.Close()
	write(t, filepath.Join(w, ".gitattributes"), "*.dat filter=a=b diff=x merge=m\n")
	write(t, filepath.Join(w, "b.dat"), "B\n")
	code, _, se := runExport(t, w, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	if _, err := os.Stat(marker); err == nil {
		b, _ := os.ReadFile(marker)
		t.Fatalf("something an included file names was run: %s", b)
	}
}

func TestEveryKeyThatNamesAProgramIsClosedWhateverItsSectionAndSubsection(t *testing.T) {
	for k, want := range map[string]string{
		"filter.a=b.clean": "cat", "filter.a=b.smudge": "cat", "filter.x.process": "", "filter.x.required": "false", "diff.t.textconv": "", "diff.t.command": "", "merge.m.driver": "",
		"credential.helper": "", "credential.https://h.helper": "", "core.editor": "", "core.askpass": "", "gpg.x509.program": "", "mergetool.m.cmd": "", "uploadpack.packobjectshook": "",
		"core.alternaterefscommand": "", "core.gitproxy": "", "core.sshcommand": "", "sequence.editor": "", "remote.o.uploadpack": "", "difftool.d.cmd": "",
	} {
		if v, ok := closeKey(k); !ok || v != want {
			t.Errorf("%q: %q %v, want %q", k, v, ok, want)
		}
	}
	for _, k := range []string{"", "core.filemode", "user.name", "remote.origin.url", "branch.main.merge", "core.", ".clean", "clean", "filter.x", "core.repositoryformatversion"} {
		if _, ok := closeKey(k); ok {
			t.Errorf("%q is closed", k)
		}
	}
	// a filter value is `cat` only under the section filter: another section's clean is a program to close, never one that passes content
	if v, ok := closeKey("other.x.clean"); !ok || v != "" {
		t.Errorf("other.x.clean: %q %v", v, ok)
	}
}

// The count of the overrides is exact: the LAST key git lists is closed too (a config holding one driver with one command), and the bound is thirty-two as the record says.
func TestExportClosesTheLastOverrideToo(t *testing.T) {
	w := workTree(t)
	write(t, filepath.Join(w, "b.dat"), "b\n")
	gitIn(t, w, "add", "b.dat")
	gitIn(t, w, "commit", "-q", "-m", "dat")
	marker := filepath.Join(t.TempDir(), "RAN")
	script := filepath.Join(t.TempDir(), "x.sh")
	write(t, script, "#!/bin/sh\necho ran >> "+marker+"\ncat\n")
	_ = os.Chmod(script, 0o755)
	f, _ := os.OpenFile(filepath.Join(w, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString("\n[filter \"a=b\"]\n\tclean = " + script + "\n")
	_ = f.Close()
	write(t, filepath.Join(w, ".gitattributes"), "*.dat filter=a=b\n")
	write(t, filepath.Join(w, "b.dat"), "B\n")
	if code, _, se := runExport(t, w, 1<<20); code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("the only filter, listed last, was run")
	}
}

func TestTheRepositoryBoundIsThirtyTwo(t *testing.T) {
	if maxExportRepos != 32 {
		t.Errorf("maxExportRepos = %d, the record says 32", maxExportRepos)
	}
}

func TestTheOverridesGoToGitAsCountedKeyValueVariablesExactly(t *testing.T) {
	g := &exportGit{over: [][2]string{{"filter.a=b.clean", "cat"}, {"core.editor", ""}}}
	have := map[string]bool{}
	for _, e := range g.env() {
		have[e] = true
	}
	for _, w := range []string{"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_0=filter.a=b.clean", "GIT_CONFIG_VALUE_0=cat", "GIT_CONFIG_KEY_1=core.editor", "GIT_CONFIG_VALUE_1="} {
		if !have[w] {
			t.Errorf("the environment lacks %q: %v", w, g.env())
		}
	}
	if e := (&exportGit{}).env(); strings.Contains(strings.Join(e, "\n"), "GIT_CONFIG_COUNT") {
		t.Error("an empty list sets a count")
	}
}

// a repository whose configuration names n filter drivers: n program keys to close
func withDrivers(t *testing.T, n int) string {
	t.Helper()
	w := workTree(t)
	write(t, filepath.Join(w, "b.dat"), "b\n")
	gitIn(t, w, "add", "b.dat")
	gitIn(t, w, "commit", "-q", "-m", "dat")
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString("[filter \"d" + strconv.Itoa(i) + "\"]\n\tclean = /bin/false\n")
	}
	f, err := os.OpenFile(filepath.Join(w, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\n" + b.String())
	_ = f.Close()
	return w
}

// FIX #2090 P3-2: the bound of 2048 closed programs is tested at its edge, and the refusal is the over-bound code with its own words, not the generic "a step failed".
func TestARepositoryThatNamesMoreThan2048ProgramsRefusesTheExportWithTheOverBoundCode(t *testing.T) {
	if maxExportOverrides != 2048 {
		t.Fatalf("maxExportOverrides = %d, the record says 2048", maxExportOverrides)
	}
	// the export's own command line already makes some closable keys visible: the edge is counted from them
	g0 := &exportGit{git: needGit(t), work: withDrivers(t, 0)}
	if err := g0.closeFilters(context.Background()); err != nil {
		t.Fatal(err)
	}
	base := len(g0.over)
	if code, _, se := runExport(t, withDrivers(t, 2048-base), 1<<20); code != 0 {
		t.Errorf("2048 programs: exit %d: %s", code, se)
	}
	code, s, se := runExport(t, withDrivers(t, 2049-base), 1<<20)
	if code != ExitExportOverBound || !strings.Contains(se, "too many programs") || strings.Contains(se, "a step failed") {
		t.Errorf("2049 programs: exit %d, stderr %q", code, se)
	}
	if names, _ := os.ReadDir(s); len(names) != 0 {
		t.Errorf("a refused export left %d files", len(names))
	}
}

// oldGit is a git that ignores GIT_CONFIG_COUNT, as one older than 2.31 does: the real git behind a script that drops the variable.
func oldGit(t *testing.T) string {
	t.Helper()
	real := needGit(t)
	p := filepath.Join(t.TempDir(), "git")
	write(t, p, "#!/bin/sh\nunset GIT_CONFIG_COUNT\nexec "+real+" \"$@\"\n")
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// FIX #2090 P3-1: a git that does not read the overrides closes nothing, so the export is refused with its own code when there is something to close, and nothing is written.
func TestAGitThatIgnoresTheOverridesRefusesTheExportWhenAProgramIsToBeClosed(t *testing.T) {
	needGit(t)
	run := func(w, git string) (int, string, string) {
		s := t.TempDir()
		var se bytes.Buffer
		return exportUnder(w, s, 1<<20, git, Options{Stderr: &se}), s, se.String()
	}
	code, s, se := run(withDrivers(t, 1), oldGit(t))
	if code != ExitExportGitIgnoresOverrides || !strings.Contains(se, "git does not read") {
		t.Errorf("an old git, a filter to close: exit %d, stderr %q", code, se)
	}
	if names, _ := os.ReadDir(s); len(names) != 0 {
		t.Errorf("a refused export left %d files", len(names))
	}
	if code, _, se := run(withDrivers(t, 1), needGit(t)); code != 0 {
		t.Errorf("the control, a git that reads them: exit %d: %s", code, se)
	}
}

func TestTheCanaryIsOneMoreCountedVariableOnlyWhileItIsAsked(t *testing.T) {
	g := &exportGit{over: [][2]string{{"core.editor", ""}}, probe: true, canaryVal: "abc123"}
	have := map[string]bool{}
	for _, e := range g.env() {
		have[e] = true
	}
	for _, w := range []string{"GIT_CONFIG_COUNT=2", "GIT_CONFIG_KEY_1=cirak.export-canary", "GIT_CONFIG_VALUE_1=abc123"} {
		if !have[w] {
			t.Errorf("the probe's environment lacks %q: %v", w, g.env())
		}
	}
	g.probe = false
	for _, e := range g.env() {
		if strings.Contains(e, "canary") {
			t.Errorf("the canary stays in the environment: %q", e)
		}
	}
}

// a git that answers the canary with another value (it read something else than it was given) is not trusted either
func TestAGitThatReadsBackAnotherValueForTheCanaryRefusesTheExport(t *testing.T) {
	real := needGit(t)
	p := filepath.Join(t.TempDir(), "git")
	write(t, p, "#!/bin/sh\nfor a in \"$@\"; do if [ \"$a\" = \"--get\" ]; then echo 0; exit 0; fi; done\nexec "+real+" \"$@\"\n")
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
	var se bytes.Buffer
	if code := exportUnder(withDrivers(t, 1), t.TempDir(), 1<<20, p, Options{Stderr: &se}); code != ExitExportGitIgnoresOverrides {
		t.Errorf("exit %d: %s", code, se.String())
	}
}

// review #2133 P2-1: the repository's own configuration must not be able to answer the canary. A git that ignores GIT_CONFIG_COUNT reads back what the repository's file says, so the canary's
// value is random per export and the repository cannot know it: with the old constant "1" this repository made the canary pass and its program run.
func TestARepositoryCannotAnswerTheCanaryForAGitThatIgnoresTheOverrides(t *testing.T) {
	needGit(t)
	ran := filepath.Join(t.TempDir(), "RAN")
	script := filepath.Join(t.TempDir(), "x.sh")
	write(t, script, "#!/bin/sh\necho ran >> "+ran+"\ncat\n")
	_ = os.Chmod(script, 0o755)
	for _, answer := range []string{"1", "0", "true", "", strings.Repeat("a", 32)} {
		w := withDrivers(t, 0)
		write(t, filepath.Join(w, "b.dat"), "B\n")
		f, err := os.OpenFile(filepath.Join(w, ".git", "config"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString("\n[filter \"x\"]\n\tclean = " + script + "\n[cirak]\n\texport-canary = " + answer + "\n")
		_ = f.Close()
		write(t, filepath.Join(w, ".gitattributes"), "*.dat filter=x\n")
		var se bytes.Buffer
		code := exportUnder(w, t.TempDir(), 1<<20, oldGit(t), Options{Stderr: &se})
		if code != ExitExportGitIgnoresOverrides {
			t.Errorf("the repository answers %q: exit %d, stderr %q", answer, code, se.String())
		}
		if _, err := os.Stat(ran); err == nil {
			t.Fatalf("the repository answers %q: its program ran", answer)
		}
	}
}

// the value is fresh for every export and long enough to be unguessable
func TestTheCanaryValueIsRandomPerQuestion(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 20; i++ {
		g := &exportGit{over: [][2]string{{"core.editor", ""}}, probe: true}
		g.canaryVal = newCanaryValue()
		if len(g.canaryVal) < 32 {
			t.Fatalf("the value %q is short", g.canaryVal)
		}
		seen[g.canaryVal] = true
		var got string
		for _, e := range g.env() {
			if strings.HasPrefix(e, "GIT_CONFIG_VALUE_1=") {
				got = strings.TrimPrefix(e, "GIT_CONFIG_VALUE_1=")
			}
		}
		if got != g.canaryVal {
			t.Errorf("the environment carries %q, not the value %q", got, g.canaryVal)
		}
	}
	if len(seen) != 20 {
		t.Errorf("%d distinct values in 20", len(seen))
	}
}

// review #2133 P3-2: the export's own `-c` keys are always on the list, so the canary is asked for every repository: an old git does not export even a repository that names no program.
func TestAnOldGitDoesNotExportEvenARepositoryThatNamesNoProgram(t *testing.T) {
	needGit(t)
	var se bytes.Buffer
	if code := exportUnder(withDrivers(t, 0), t.TempDir(), 1<<20, oldGit(t), Options{Stderr: &se}); code != ExitExportGitIgnoresOverrides {
		t.Errorf("exit %d: %s", code, se.String())
	}
}

// FIX-EXPORT-INDEX (R2629-D P3-1): the export's diff is `diff-index -p`: git's `diff` refreshes the agent's index and writes it back when a file's stat data is stale (same bytes, an old
// modification time), with GIT_OPTIONAL_LOCKS=0 too, and for that moment holds index.lock, so an agent's own `git add` could fail. The export writes nothing in the repository it reads.
func TestTheExportWritesNothingInTheAgentsRepositoryWhenAFilesStatDataIsStale(t *testing.T) {
	w := workTree(t)
	idx := filepath.Join(w, ".git", "index")
	write(t, filepath.Join(w, "b.txt"), "same\n")
	gitIn(t, w, "add", "b.txt")
	gitIn(t, w, "commit", "-q", "-m", "b")
	write(t, filepath.Join(w, "b.txt"), "same\n") // the same bytes again, and a modification time two days old: the stat data is stale for certain
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(filepath.Join(w, "b.txt"), old, old); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(idx)
	if err != nil {
		t.Fatal(err)
	}
	code, s, se := runExport(t, w, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	after, err := os.ReadFile(idx)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("the export rewrote the agent's index")
	}
	if d, _ := os.ReadFile(filepath.Join(s, ExportDiff)); !strings.Contains(string(d), "+changed") || strings.Contains(string(d), "b.txt") {
		t.Errorf("the diff changed: %s", d)
	}
}

// The patch is what it was: a renamed file is still one rename (the plumbing does not look for renames unless asked), a binary file is still a binary patch.
func TestTheExportsDiffStillNamesARenameAndABinaryFile(t *testing.T) {
	w := workTree(t)
	write(t, filepath.Join(w, "r.txt"), "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\n")
	gitIn(t, w, "add", "r.txt")
	gitIn(t, w, "commit", "-q", "-m", "r")
	gitIn(t, w, "mv", "r.txt", "renamed.txt")
	write(t, filepath.Join(w, "bin.dat"), string([]byte{0, 1, 2, 3, 0, 255, 254, 0, 9, 9, 9, 0}))
	gitIn(t, w, "add", "bin.dat")
	code, s, se := runExport(t, w, 1<<20)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, se)
	}
	d, _ := os.ReadFile(filepath.Join(s, ExportDiff))
	if !strings.Contains(string(d), "rename from r.txt") || !strings.Contains(string(d), "rename to renamed.txt") {
		t.Errorf("the rename is not one:\n%s", d)
	}
	if !strings.Contains(string(d), "GIT binary patch") {
		t.Errorf("no binary patch:\n%s", d)
	}
}
