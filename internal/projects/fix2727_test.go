package projects

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// FIX-2727 (A's P2 in #2728): a path inside the repository must not choose the reason. A REAL git clones a repository whose tree holds a path that git cannot write here (a name over 255
// bytes), under directories named as git's own words for a network or a key failure; the clone reached the repository, so the reason is its own.

func gitOut(t *testing.T, git, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(git, args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "PATH=/usr/bin:/bin", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@invalid", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@invalid"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// repoWithPath makes a repository whose only file is at path (git plumbing: the path never has to exist on this disk).
func repoWithPath(t *testing.T, git, path string) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src")
	gitOut(t, git, t.TempDir(), "init", "-q", "-b", "main", src)
	blob := gitOut(t, git, src, "hash-object", "-w", "--stdin")
	_ = blob
	cmd := exec.Command(git, "hash-object", "-w", "--stdin")
	cmd.Dir = src
	cmd.Stdin = strings.NewReader("x\n")
	cmd.Env = []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "PATH=/usr/bin:/bin"}
	b, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	gitOut(t, git, src, "update-index", "--add", "--cacheinfo", "100644,"+strings.TrimSpace(string(b))+","+path)
	tree := gitOut(t, git, src, "write-tree")
	commit := gitOut(t, git, src, "commit-tree", "-m", "one", tree)
	gitOut(t, git, src, "update-ref", "refs/heads/main", commit)
	return src
}

func TestAPathInTheRepositoryNeverChoosesTheReason(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	long := strings.Repeat("a", 300)
	for _, dir := range []string{"permission denied", "terminal prompts disabled", "could not resolve host", "ssl certificate"} {
		src := repoWithPath(t, git, dir+"/"+long)
		for _, helper := range []string{"", "/h"} {
			h := newHarness(t)
			h.cfg.CredentialHelper = helper
			rem := shyntr(t, "shyntr")
			cl := NewCloner(h.cfg, h.reg, offlineGit{real: &ExecRunner{Path: git}, from: rem.URL(), to: "file://" + src})
			e := cl.Run(context.Background(), "shyntr", rem)
			if e == nil || e.Reason != "fetched_not_written" || e.Retryable || !strings.Contains(e.Message, "It was fetched, but its files could not be written here") {
				t.Errorf("%q (helper %q): %+v", dir, helper, e)
			}
		}
	}
}

func TestACloneThatFailedBeforeTheRepositoryWasReachedIsNotTakenForOneThatWas(t *testing.T) {
	d := t.TempDir()
	if fetched(filepath.Join(d, "none")) {
		t.Error("no directory")
	}
	if err := os.MkdirAll(filepath.Join(d, ".git", "refs", "heads"), 0o755); err != nil {
		t.Fatal(err)
	}
	if fetched(d) {
		t.Error("an init with nothing fetched")
	}
	if err := os.WriteFile(filepath.Join(d, ".git", "refs", "heads", "main"), []byte("0000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if fetched(d) {
		t.Error("a local branch is not a fetch")
	}
	if err := os.WriteFile(filepath.Join(d, ".git", "packed-refs"), []byte("0000 refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if fetched(d) {
		t.Error("packed local refs are not a fetch")
	}
	if err := os.WriteFile(filepath.Join(d, ".git", "packed-refs"), []byte("0000 refs/remotes/origin/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !fetched(d) {
		t.Error("packed remote refs are a fetch")
	}
	if err := os.Remove(filepath.Join(d, ".git", "packed-refs")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(d, ".git", "refs", "remotes", "origin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if fetched(d) {
		t.Error("an empty remotes directory")
	}
	if err := os.WriteFile(filepath.Join(d, ".git", "refs", "remotes", "origin", "main"), []byte("0000\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !fetched(d) {
		t.Error("a remote ref was written: the fetch ended")
	}
}

// git's own words, with and without the lines a repository can make: only a `fatal:` or `remote:` line is read.
func TestOnlyGitsOwnLinesAreReadForAKind(t *testing.T) {
	for name, c := range map[string]struct{ text, want string }{
		"a file name in an error line": {"error: unable to create file permission denied/aaa: File name too long\nwarning: Clone succeeded, but checkout failed.", ""},
		"a fatal line":                 {"fatal: could not read Username for 'https://github.com': terminal prompts disabled", GitKindLogin},
		"a remote line":                {"remote: Repository not found.", GitKindNotFound},
		"a fatal line after noise":     {"Cloning into 'x'...\nfatal: unable to access 'u': Could not resolve host: github.com", GitKindNetwork},
		"words in a warning":           {"warning: ssl certificate", ""},
		"indented":                     {"  fatal: repository not found", GitKindNotFound},
	} {
		if got := ClassifyGitStderr([]byte(c.text)); got != c.want {
			t.Errorf("%s: %q want %q", name, got, c.want)
		}
	}
}
