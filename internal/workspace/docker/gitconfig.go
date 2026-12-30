package docker

import (
	"os"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// D133 (planner, on #117; HOTFIX-GIT task #1951): `git status`, `git add`, `git commit` and `git switch -c` run in /work of a project's workspace as the container user, and the tree
// belongs to the Bridge's uid, so git refuses it as "dubious ownership". The workspace trusts /work (and what is below it) in a GLOBAL git configuration that Cirak renders, not
// by safe.directory=* and not by changing the owner of the files. The same file gives a fallback author, and a repository's own settings win over it (a global file is lower than
// the repository's).
//
// Where: a file of the workspace's claude/ directory, the Bridge's, 0640 with the container user's read entry, bound READ-ONLY over itself like the pinned settings.json (so the agent
// cannot rewrite what trusts a directory), and named by GIT_CONFIG_GLOBAL in the container's own pinned environment (cacheEnv), which every exec inherits. Why not a file of the volume of
// Cirak's parts: that is the operator's, digest-pinned, and not per workspace. Why not $HOME/.gitconfig: the root file system is read-only and the profile's own gitconfig bind (the
// identity of a profile with gh) is optional; this file includes it, last, so a profile's identity wins over the fallback. A missing include is ignored by git.
const (
	gitConfigFile = "gitconfig"
	// GitConfigPath is where the container sees it.
	GitConfigPath = containerClaude + "/" + gitConfigFile
)

// GitConfigText is the file. safe.directory names /work and, from git 2.46, "/work/*" (every directory below it, nested repositories included): the git of the image is 2.47, and a
// git older than 2.46 trusts /work itself only (a limit, stated in ADR-038 A8). The fallback author says it is an agent of Cirak and no real person.
var GitConfigText = gitConfigFor("/work")

// gitConfigFor renders the file for a work root (the tests use a temporary directory; a workspace always uses /work).
func gitConfigFor(root string) string {
	return "# rendered by Cirak (D133): do not edit, the workspace re-renders it\n" +
		"[safe]\n\tdirectory = " + root + "\n\tdirectory = " + root + "/*\n" +
		"[user]\n\tname = Cirak agent (no real person)\n\temail = cirak-agent@workspace.invalid\n" +
		"[include]\n\tpath = " + gitconfigTarget + "\n"
}

// writeGitConfig renders the file into the workspace's claude/ directory (the file PinDirs pinned): the same inode is rewritten, so the bind of it stays the same file.
func (p *Provider) writeGitConfig(id workspace.ID) error {
	write := OSWriteFile
	if w, ok := p.cfg.FS.(interface {
		WriteFile(string, []byte, os.FileMode) error
	}); ok {
		write = w.WriteFile // the file system of the provider, when it has a writer (the real one does; the tests' fake records what it was given)
	}
	if write(p.pinSrc(filepath.Join(p.cfg.StateDir, string(id), "claude", gitConfigFile)), []byte(GitConfigText), os.FileMode(0o640)) != nil {
		return unavailable()
	}
	return nil
}
