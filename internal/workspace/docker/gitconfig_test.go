package docker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// D133 (HOTFIX-GIT, #1951): git works in /work of a project's workspace as the container user. The proof is the REAL git on the rendered file, with the container's situation (a tree of
// another owner: GIT_TEST_ASSUME_DIFFERENT_OWNER, git's own switch for it) and without any global configuration of the machine.

func gitOK(t *testing.T) string {
	t.Helper()
	g, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git on this machine")
	}
	return g
}

func gitVersion(t *testing.T, g string) (major, minor int) {
	t.Helper()
	out, _ := exec.Command(g, "--version").Output()
	m := regexp.MustCompile(`(\d+)\.(\d+)`).FindStringSubmatch(string(out))
	if m == nil {
		t.Skip("cannot read the git version")
	}
	major, _ = strconv.Atoi(m[1])
	minor, _ = strconv.Atoi(m[2])
	return
}

func runGit(t *testing.T, g, dir, cfg string, extra []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(g, args...)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_TEST_ASSUME_DIFFERENT_OWNER=1", "GIT_CONFIG_GLOBAL=" + cfg, "LANG=C"}, extra...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestGitWorksInTheWorkTreeThroughTheRenderedConfigAndNotWithout(t *testing.T) {
	g := gitOK(t)
	root := t.TempDir()
	work := filepath.Join(root, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	mk := func(dir string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		// the repository is made by the Bridge's own uid (the seed): created here with the same switch off for init, on for the rest
		cmd := exec.Command(g, "init", "-q", "-b", "main", dir)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("init: %v %s", err, b)
		}
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk(work)
	// the premise: another owner and no configuration is "dubious ownership"
	if out, err := runGit(t, g, work, "/dev/null", nil, "status"); err == nil || !strings.Contains(out, "dubious ownership") {
		t.Fatalf("without the file git does not refuse the tree: %v %s", err, out)
	}
	cfg := filepath.Join(root, "gitconfig")
	if err := os.WriteFile(cfg, []byte(gitConfigFor(work)), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"status"}, {"add", "-A"}, {"switch", "-c", "feature"}, {"commit", "-q", "-m", "first"}, {"log", "--format=%an <%ae>"}, {"diff"}} {
		if out, err := runGit(t, g, work, cfg, nil, args...); err != nil {
			t.Fatalf("git %v with the rendered file: %v %s", args, err, out)
		}
	}
	// the fallback author is an agent of Cirak and no real person
	out, _ := runGit(t, g, work, cfg, nil, "log", "-1", "--format=%an <%ae>")
	if strings.TrimSpace(out) != "Cirak agent (no real person) <cirak-agent@workspace.invalid>" {
		t.Errorf("the fallback author: %q", out)
	}
	// a repository's own settings win over it
	if out, err := runGit(t, g, work, cfg, nil, "config", "user.name", "Repo Owner"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	_ = os.WriteFile(filepath.Join(work, "b.txt"), []byte("b\n"), 0o644)
	runGit(t, g, work, cfg, nil, "add", "-A")
	if out, err := runGit(t, g, work, cfg, nil, "commit", "-q", "-m", "second"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if out, _ := runGit(t, g, work, cfg, nil, "log", "-1", "--format=%an"); strings.TrimSpace(out) != "Repo Owner" {
		t.Errorf("the repository's own user.name did not win: %q", out)
	}
	// not safe.directory=* : a repository OUTSIDE /work is still refused
	other := filepath.Join(root, "other")
	mk(other)
	if out, err := runGit(t, g, other, cfg, nil, "status"); err == nil || !strings.Contains(out, "dubious ownership") {
		t.Errorf("a directory outside the work root is trusted: %v %s", err, out)
	}
	// below /work: from git 2.46 (the image has 2.47); an older git trusts /work itself only
	nested := filepath.Join(work, "vendor", "lib")
	mk(nested)
	_, err := runGit(t, g, nested, cfg, nil, "status")
	if maj, min := gitVersion(t, g); maj > 2 || maj == 2 && min >= 46 {
		if err != nil {
			t.Errorf("a repository below /work is not trusted by git %d.%d: %v", maj, min, err)
		}
	} else {
		t.Logf("git %d.%d is older than 2.46: a nested repository is not trusted by it (stated in the record)", maj, min)
	}
	// the include of the profile's own gitconfig is ignored when it is missing (the run above had none) and wins when it is there
	if gitconfigTarget != "/home/ws/.gitconfig" || !strings.Contains(gitConfigFor("/work"), "[include]\n\tpath = "+gitconfigTarget+"\n") {
		t.Errorf("the include of the profile's gitconfig: %q", gitConfigFor("/work"))
	}
}

func TestTheRenderedGitConfigIsWrittenAtCreateAndNamedByTheEnvironment(t *testing.T) {
	r := newRig(t, func(*Config) {})
	if _, err := r.p.Create(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	fs := r.p.cfg.FS.(*fakeFS)
	p := filepath.Join(state, string(wsA), "claude", gitConfigFile)
	if string(fs.written[p]) != GitConfigText {
		t.Fatalf("the file written at %s: %q", p, fs.written[p])
	}
	if !strings.Contains(GitConfigText, "directory = /work\n") || !strings.Contains(GitConfigText, "directory = /work/*\n") || strings.Contains(GitConfigText, "directory = *") {
		t.Errorf("the trusted directories: %q", GitConfigText)
	}
	i, err := fs.Lstat(p)
	st, serr := fs.Lstat(filepath.Join(state, string(wsA), "claude", "settings.json"))
	if err != nil || serr != nil || i.Mode != st.Mode || i.UID != st.UID || !aclIs(i, false, st.Access) || !aclIs(i, true, nil) {
		t.Errorf("the file is not pinned like settings.json: %+v %v / %+v %v", i, err, st, serr)
	}
	found := false
	for _, kv := range CacheEnv() {
		if kv == "GIT_CONFIG_GLOBAL="+GitConfigPath {
			found = true
		}
	}
	if !found || GitConfigPath != "/home/ws/.claude/gitconfig" {
		t.Errorf("GIT_CONFIG_GLOBAL is not in the container's pinned environment (%q)", GitConfigPath)
	}
}
