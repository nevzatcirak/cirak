package mcp

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
)

func TestParseNumstat(t *testing.T) {
	files, err := parseNumstat([]byte("3\t2\tfoo/bar.go\x00-\t-\timg.bin\x000\t5\tgone.txt\x00"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("%d files, want 2 (a binary row is skipped)", len(files))
	}
	if files[0].Path != "foo/bar.go" || files[0].Additions != 3 || files[0].Deletions != 2 || files[0].Status != "modified" {
		t.Fatalf("file 0: %+v", files[0])
	}
	if files[1].Path != "gone.txt" || files[1].Status != "deleted" || files[1].Deletions != 5 || files[1].Additions != 0 {
		t.Fatalf("file 1: %+v", files[1])
	}
}

func TestParseNumstatFailsClosedOnMalformed(t *testing.T) {
	if _, err := parseNumstat([]byte("nonsense")); err == nil {
		t.Fatal("a malformed record must fail, never a partial list")
	}
}

func TestParseNumstatEmpty(t *testing.T) {
	files, err := parseNumstat([]byte(""))
	if err != nil || files != nil {
		t.Fatalf("%v %v", files, err)
	}
}

// TestClaudeWorkingDiffRunsGitReadOnly runs the real git binary through claudeWorkingDiff: a tracked modification is one
// file; a non-repository directory is unavailable, never a partial list.
func TestClaudeWorkingDiffRunsGitReadOnly(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1", "HOME=" + t.TempDir()}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	run("init", "-q", root)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("-C", root, "add", "a.txt")
	run("-C", root, "-c", "user.name=t", "-c", "user.email=t@invalid", "commit", "-q", "-m", "base")
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\ntwo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := claudeWorkingDiff(context.Background(), root)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Files) != 1 || res.Files[0].Path != "a.txt" || res.Files[0].Status != "modified" || res.Files[0].Additions != 1 {
		t.Fatalf("diff: %+v", res)
	}
	nongit, err := os.MkdirTemp("", "nongit")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(nongit) })
	if _, err := claudeWorkingDiff(context.Background(), nongit); err != dashboard.ErrUnavailable {
		t.Fatalf("a non-repository directory: %v", err)
	}
	if _, err := claudeWorkingDiff(context.Background(), ""); err != dashboard.ErrUnavailable {
		t.Fatalf("an empty directory: %v", err)
	}
}
