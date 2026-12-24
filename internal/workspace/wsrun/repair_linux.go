//go:build linux

package wsrun

import (
	"io/fs"
	"os"
	"sync"
	"time"
)

// CONTAINER-UID (task #1763, item 3): a program that makes a file with an explicit 0600 gives it an EMPTY mask under the default list of the workspace's `claude/` directory (the mask of
// a file made there is the list's mask ANDed with the group bits of the mode the creator asked for), so the Bridge, named with rwx, can read nothing of it. Claude Code's transcripts
// are such files, and the Bridge must read them during a run (the live view, the admission right after the bootstrap) and after it. The wrapper runs as the same user as the program
// (the owner of the files), so it is the one that can set the group bits, which on a file with a list are the mask: while the run lives, and once more after the child is reaped and
// before the wrapper writes its end marker, it adds READ for the group to every regular file and read and search to every directory of the transcript tree. Never write: the Bridge gets
// no more than it needs to read; the container's own user keeps what it had. It works inside an os.Root of the tree, so a link a program planted is never followed out of it, and a
// link is never changed.

// ClaudeProjectsDir is the transcript tree of the container's Claude config directory (A2: CLAUDE_CONFIG_DIR is /home/ws/.claude).
const ClaudeProjectsDir = "/home/ws/.claude/projects"

const (
	repairTick    = 500 * time.Millisecond
	repairMaxWalk = 20000 // entries looked at per pass: a tree past that is repaired in part and the next pass goes on from the top
)

// repairMasks makes one pass and returns how many entries it changed. A tree that is not there is not an error.
func repairMasks(dir string) int {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0
	}
	defer root.Close()
	seen, changed := 0, 0
	var walk func(rel string, depth int)
	walk = func(rel string, depth int) {
		if depth > 16 || seen >= repairMaxWalk {
			return
		}
		f, err := root.Open(rel)
		if err != nil {
			return
		}
		ents, err := f.ReadDir(-1)
		f.Close()
		if err != nil {
			return
		}
		for _, e := range ents {
			if seen++; seen > repairMaxWalk {
				return
			}
			p := e.Name()
			if rel != "." {
				p = rel + "/" + e.Name()
			}
			fi, err := root.Lstat(p)
			if err != nil || fi.Mode()&fs.ModeSymlink != 0 {
				continue
			}
			add := fs.FileMode(0)
			switch {
			case fi.Mode().IsRegular():
				add = 0o040
			case fi.IsDir():
				add = 0o050
			default:
				continue
			}
			if fi.Mode().Perm()&add != add {
				if root.Chmod(p, fi.Mode().Perm()|add) == nil {
					changed++
				}
			}
			if fi.IsDir() {
				walk(p, depth+1)
			}
		}
	}
	// the root itself
	if fi, err := root.Lstat("."); err == nil && fi.IsDir() && fi.Mode().Perm()&0o050 != 0o050 {
		if root.Chmod(".", fi.Mode().Perm()|0o050) == nil {
			changed++
		}
	}
	walk(".", 0)
	return changed
}

// startRepair repairs the tree every tick until stop is called, and returns the stop function, which also makes a last pass (the child has been reaped by then).
func startRepair(dir string, tick time.Duration) (stop func()) {
	if dir == "" {
		return func() {}
	}
	if tick <= 0 {
		tick = repairTick
	}
	done, finished := make(chan struct{}), make(chan struct{})
	var once sync.Once
	go func() {
		defer close(finished)
		t := time.NewTicker(tick)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				repairMasks(dir)
			}
		}
	}()
	return func() {
		once.Do(func() {
			close(done)
			<-finished
			repairMasks(dir) // after the child is reaped, before the marker
		})
	}
}
