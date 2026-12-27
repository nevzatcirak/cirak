package docker

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FIX-2063 (P3-4): the page of a workspace tells, before the person types its ID, how many stashes a removal would refuse over. The count is the lines of git's own reflog of the stash
// ref (`.git/logs/refs/stash`) of /work (layout 1) or of each /work/<agent> (layout 2, ADR-022 A2 2.1), read as a file: no git is run on the host, nothing is followed (a link is never
// read), each file is read to 1 MiB at most. It is a hint for a person; the export's own count (git stash list in the helper) is what a removal goes by.

const stashLogMax = 1 << 20

var stashAgent = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// StashCount returns the stashes of the workspace's repositories. ok is false when it could not be told (an unreadable directory, a file that is not a regular one).
func (p *Provider) StashCount(id workspace.ID) (n int, ok bool) {
	if !workspace.ValidID(string(id)) {
		return 0, false
	}
	work, err := os.OpenRoot(filepath.Join(p.cfg.StateDir, string(id), "work"))
	if err != nil {
		return 0, false
	}
	defer work.Close()
	repos := []string{"."}
	if _, err := work.Lstat(".git"); err != nil {
		repos = nil
		ents, err := fs.ReadDir(work.FS(), ".")
		if err != nil {
			return 0, false
		}
		for _, e := range ents {
			if e.IsDir() && stashAgent.MatchString(e.Name()) && len(repos) < 32 {
				if li, err := work.Lstat(e.Name()); err == nil && li.IsDir() {
					repos = append(repos, e.Name())
				}
			}
		}
	}
	for _, r := range repos {
		c, ok := stashLines(work, filepath.Join(r, ".git", "logs", "refs", "stash"))
		if !ok {
			return 0, false
		}
		n += c
	}
	return n, true
}

func stashLines(root *os.Root, name string) (int, bool) {
	li, err := root.Lstat(name)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return 0, true // no stash log: no stashes (a .git that is not a directory, a repository without one)
	case err != nil || !li.Mode().IsRegular() || li.Size() > stashLogMax:
		return 0, false
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, stashLogMax+1))
	if err != nil || len(b) > stashLogMax {
		return 0, false
	}
	return bytes.Count(b, []byte("\n")), true
}
