package projects

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// R970-FIX-1 (#972 B1, #973 C1): the REAL git binary through the whole Cloner, offline. A real clone copies the template's executable hooks/*.sample
// unless the template is empty, and the post-clone check then refused every clone; no fake runner can see that.

// offlineGit runs the production ExecRunner with two probe-only settings in front of the production argv: the built https URL is rewritten to a local
// repository and the file protocol is allowed. Everything else (argv, environment, verification) is the production code.
type offlineGit struct {
	real     *ExecRunner
	from, to string
}

func (o offlineGit) Run(ctx context.Context, spec RunSpec) (RunResult, error) {
	spec.Argv = append([]string{spec.Argv[0], "-c", "protocol.file.allow=always", "-c", "url." + o.to + ".insteadOf=" + o.from}, spec.Argv[1:]...)
	return o.real.Run(ctx, spec)
}

func TestARealGitClonePassesThePostCloneCheck(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	src := filepath.Join(t.TempDir(), "src")
	for _, args := range [][]string{{"init", "-q", "-b", "main", src},
		{"-C", src, "-c", "user.name=t", "-c", "user.email=t@invalid", "commit", "-q", "--allow-empty", "-m", "one"}} {
		cmd := exec.Command(git, args...)
		cmd.Env = []string{"HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "PATH=/usr/bin:/bin"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	h := newHarness(t)
	h.cfg.CredentialHelper = ""
	rem := shyntr(t, "shyntr")
	cl := NewCloner(h.cfg, h.reg, offlineGit{real: &ExecRunner{Path: git}, from: rem.URL(), to: "file://" + src})
	if cerr := cl.Run(context.Background(), "shyntr", rem); cerr != nil {
		t.Fatalf("a real clone is refused: %s: %v", cerr.Reason, cerr)
	}
	if _, err := os.Lstat(filepath.Join(cl.Dest("shyntr"), ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
}
