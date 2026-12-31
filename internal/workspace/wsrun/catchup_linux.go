//go:build linux

package wsrun

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
)

// BRANCH-CATCH-UP (D220): `cirak-ws-run catchup <agent> <branch> <last> <tip>`. The export-style helper (no network, no capability, read-only root) with the agent's work tree writable and the one
// file BundleFile in the scratch directory: the commits last..tip of the branch a person pushed to, made by the Bridge from its own clone. The git is the export's closed git (no hook, no
// fsmonitor, no filter, no configuration of the user or the system). The commits are only added to the object store and named refs/remotes/github/<branch>; the agent's own branch moves only when
// it is exactly <last>, HEAD is on it and the tree is clean, and then only by a fast-forward.

var (
	catchUpBranch = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*(/[a-z0-9][a-z0-9._-]*){1,3}$`)
	catchUpOID    = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

func catchUp(argv []string, o Options) int {
	if len(argv) != 5 || argv[0] != CatchUpCommand || !bundleAgent.MatchString(argv[1]) || !catchUpBranch.MatchString(argv[2]) || strings.Contains(argv[2], "..") ||
		!catchUpOID.MatchString(argv[3]) || !catchUpOID.MatchString(argv[4]) || argv[3] == argv[4] {
		return refuse(o)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return exportFailed(o, "no git")
	}
	return catchUpUnder(ExportWork, ExportScratch, argv[1], argv[2], argv[3], argv[4], git, o)
}

// catchUpUnder is the testable core of catchUp.
func catchUpUnder(work, scratch, agent, branch, last, tip, git string, o Options) int {
	syscall.Umask(0)
	names, err := os.ReadDir(scratch)
	if err != nil || len(names) != 1 || names[0].Name() != BundleFile || !names[0].Type().IsRegular() {
		return bundleExit(o, ExitCatchUpBadBundle, "the scratch directory holds not exactly the bundle")
	}
	root, err := os.OpenRoot(work)
	if err != nil {
		return exportFailed(o, "the work tree cannot be read")
	}
	defer root.Close()
	if li, err := root.Lstat(agent); err != nil || !li.IsDir() {
		return bundleExit(o, ExitBundleNoRepo, "no repository for the agent")
	}
	if _, err := root.Lstat(agent + "/.git"); err != nil {
		return bundleExit(o, ExitBundleNoRepo, "no repository for the agent")
	}
	budget := int64(1 << 30)
	g := &exportGit{git: git, work: work + "/" + agent, budget: &budget}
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
	cur, err := g.out(ctx, 1<<10, "rev-parse", "--verify", "-q", ref+"^{commit}")
	if err != nil {
		return bundleExit(o, ExitBundleNoBranch, "no branch cirak/"+agent)
	}
	// the bundle is the one named: it verifies against this repository (its prerequisite <last> is there) and its one head is <tip>
	if _, err := g.out(ctx, 1<<10, "rev-parse", "--verify", "-q", last+"^{commit}"); err != nil {
		return bundleExit(o, ExitBundleBadBase, "the repository has no commit "+last)
	}
	bf := scratch + "/" + BundleFile
	if _, err := g.out(ctx, 1<<16, "-c", "transfer.fsckObjects=true", "bundle", "verify", bf); err != nil {
		return bundleExit(o, ExitCatchUpBadBundle, "the bundle does not verify")
	}
	heads, err := g.out(ctx, 1<<12, "bundle", "list-heads", bf)
	if err != nil {
		return bundleExit(o, ExitCatchUpBadBundle, "the bundle cannot be read")
	}
	hl := strings.Fields(string(heads))
	if len(hl) != 2 || hl[0] != tip || !strings.HasPrefix(hl[1], "refs/") {
		return bundleExit(o, ExitCatchUpBadBundle, "the bundle is not the one named")
	}
	if _, err := g.out(ctx, 1<<20, "-c", "transfer.fsckObjects=true", "bundle", "unbundle", bf); err != nil {
		return bundleExit(o, ExitCatchUpBadBundle, "the bundle cannot be taken in")
	}
	if _, err := g.out(ctx, 1<<10, "rev-parse", "--verify", "-q", tip+"^{commit}"); err != nil {
		return bundleExit(o, ExitCatchUpBadBundle, "the tip is not in the repository")
	}
	if _, err := g.out(ctx, 1<<10, "merge-base", "--is-ancestor", last, tip); err != nil {
		return bundleExit(o, ExitCatchUpBadBundle, "the tip does not follow the last published commit")
	}
	if _, err := g.out(ctx, 1<<10, "update-ref", "refs/remotes/github/"+branch, tip); err != nil {
		return exportFailed(o, "a step failed")
	}
	if strings.TrimSpace(string(cur)) != last {
		return bundleExit(o, ExitCatchUpOwn, "the agent has commits of its own since the last publication")
	}
	if head, err := g.out(ctx, 1<<10, "symbolic-ref", "-q", "HEAD"); err != nil || strings.TrimSpace(string(head)) != ref {
		return bundleExit(o, ExitCatchUpDirty, "HEAD is not the agent's branch")
	}
	st, err := g.out(ctx, 1<<16, "status", "--porcelain=v1", "-z", "--untracked-files=normal", "--ignore-submodules=all")
	if err != nil {
		return exportFailed(o, "a step failed")
	}
	if len(st) > 0 {
		return bundleExit(o, ExitCatchUpDirty, "the tree is not clean")
	}
	// FIX-2853 P2-1: `status` never lists an IGNORED file, and a fast-forward overwrites one that an incoming commit adds. A path the commits add that the agent already holds in any form waits.
	added, err := g.out(ctx, 1<<20, "diff", "--name-only", "-z", "--no-renames", "--diff-filter=A", ref, "refs/remotes/github/"+branch)
	if err != nil {
		return exportFailed(o, "a step failed")
	}
	for _, p := range strings.Split(string(added), "\x00") {
		if p == "" {
			continue
		}
		if heldPath(root, agent, p) {
			return bundleExit(o, ExitCatchUpDirty, "a file of the agent is where a new file of the commits would be")
		}
	}
	if _, err := g.out(ctx, 1<<16, "merge", "--ff-only", "--no-edit", "--quiet", "refs/remotes/github/"+branch); err != nil {
		return bundleExit(o, ExitCatchUpDirty, "the branch could not be moved forward")
	}
	return 0
}

// heldPath says whether the agent holds something where an added path (or a folder of it) would be made: any folder of the path that exists as anything but a directory (a file or a link would be
// replaced by a directory), the path itself in any form, or any Lstat answer but "does not exist" (fail closed).
func heldPath(root *os.Root, agent, p string) bool {
	parts := strings.Split(p, "/")
	for i := range parts {
		fi, err := root.Lstat(agent + "/" + strings.Join(parts[:i+1], "/"))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return false // nothing from here down can exist
		case err != nil:
			return true
		case i == len(parts)-1 || !fi.IsDir():
			return true
		}
	}
	return false
}
