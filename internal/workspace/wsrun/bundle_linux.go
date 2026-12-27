//go:build linux

package wsrun

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"syscall"
)

// PUB-1 (ADR-022 A3, task #2137): `cirak-ws-run bundle <agent> <base|-> <max-bytes>`. Like the export, it runs in a helper container of the workspace's own image with no network and the work
// tree read-only, git is the export's closed git (no hook, no fsmonitor, no external diff or textconv, no global or system configuration, every program the repository names closed, the canary
// of a git that ignores the closing), and it writes ONE file, BundleFile: the bundle of refs/heads/cirak/<agent> since <base>. Exit 0: done; 1: failed; 3: the bundle would pass max-bytes
// (or the repository names more programs than can be closed); 4: the git does not read the overrides; 5, 6, 7: no repository, no branch, nothing new; 125: a command line that is not this one.

var (
	bundleAgent = regexp.MustCompile(`^[a-z][a-z0-9-]{0,15}$`) // ADR-022 A2 2.1
	bundleBase  = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func bundle(argv []string, o Options) int {
	if len(argv) != 4 || argv[0] != BundleCommand || !bundleAgent.MatchString(argv[1]) || (argv[2] != "-" && !bundleBase.MatchString(argv[2])) {
		return refuse(o)
	}
	max, err := strconv.ParseInt(argv[3], 10, 64)
	if err != nil || max <= 0 || strconv.FormatInt(max, 10) != argv[3] {
		return refuse(o)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return exportFailed(o, "no git")
	}
	return bundleUnder(ExportWork, ExportScratch, argv[1], argv[2], max, git, o)
}

// bundleUnder is the testable core of bundle (a test passes directories of its own).
func bundleUnder(work, scratch, agent, base string, max int64, git string, o Options) int {
	syscall.Umask(0) // the file is made 0660: the Bridge's named entry keeps its rw- under the mask
	if names, err := os.ReadDir(scratch); err != nil || len(names) != 0 {
		return exportFailed(o, "the scratch directory is not an empty directory")
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		return exportFailed(o, "the work tree cannot be read")
	}
	defer root.Close()
	if li, err := root.Lstat(agent); err != nil || !li.IsDir() {
		if _, gerr := root.Lstat(".git"); err != nil && agent == "main" && gerr == nil { // layout 1: the one agent main works in /work itself
			return bundleExit(o, ExitBundleLayoutOne, "the work tree is one repository (layout 1)")
		}
		return bundleExit(o, ExitBundleNoRepo, "no repository for the agent")
	}
	if _, err := root.Lstat(agent + "/.git"); err != nil {
		return bundleExit(o, ExitBundleNoRepo, "no repository for the agent")
	}
	dir := work + "/" + agent
	budget := max
	g := &exportGit{git: git, work: dir, budget: &budget}
	ctx, cancel := context.WithTimeout(context.Background(), exportGitTimeout)
	defer cancel()
	if err := g.closeFilters(ctx); err != nil {
		switch {
		case errors.Is(err, errGitIgnoresOverrides):
			return bundleExit(o, ExitExportGitIgnoresOverrides, "the git does not read the configuration overrides (older than 2.31)")
		case errors.Is(err, errExportOver):
			return bundleExit(o, ExitExportOverBound, "too many programs named by the repository's configuration")
		}
		return exportFailed(o, "a step failed")
	}
	ref := "refs/heads/cirak/" + agent
	if _, err := g.out(ctx, 1<<10, "rev-parse", "--verify", "-q", ref+"^{commit}"); err != nil {
		return bundleExit(o, ExitBundleNoBranch, "no branch cirak/"+agent)
	}
	if base != "-" {
		if _, err := g.out(ctx, 1<<10, "rev-parse", "--verify", "-q", base+"^{commit}"); err != nil {
			return bundleExit(o, ExitBundleBadBase, "the repository has no commit "+base)
		}
	}
	rng := []string{ref}
	if base == "-" {
		rng = append(rng, "--not", "--remotes=origin")
	} else {
		rng = append(rng, "^"+base)
	}
	n, err := g.out(ctx, 1<<10, append([]string{"rev-list", "--count"}, rng...)...)
	if err != nil {
		return exportFailed(o, "a step failed")
	}
	if strings.TrimSpace(string(n)) == "0" {
		return bundleExit(o, ExitBundleNothingNew, "nothing new on the branch")
	}
	if err := g.toFile(ctx, scratch, BundleFile, max, append([]string{"bundle", "create", "-"}, rng...)...); err != nil {
		if errors.Is(err, errExportOver) {
			return bundleExit(o, ExitExportOverBound, "the bundle passed its bound")
		}
		return exportFailed(o, "a step failed")
	}
	return 0
}

func bundleExit(o Options, code int, why string) int {
	if o.Stderr != nil {
		_, _ = io.WriteString(o.Stderr, "cirak-ws-run: bundle: "+why+"\n")
	}
	return code
}
