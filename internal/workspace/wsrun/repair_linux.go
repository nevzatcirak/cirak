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

// Review #1772 P2-2 and #1773 P3-3 (task #1777): the budget of a pass counts what it CHANGES, not what it looks at. The earlier budget counted every entry looked at, and every pass
// began at the top of the same directory order, so a tree with more than 20,000 entries kept its first 20,000 repaired and never reached the rest (a program could make 20,000 files and
// then write the transcript the operator wants to see). Now a pass changes at most repairMaxChange entries and the next pass finds the first ones already right, passes over them
// (they cost a look, not budget) and goes on with the rest, so any tree is repaired completely in a bounded number of passes. What a pass looks at is bounded by repairMaxVisit
// (a safety, ten times the earlier budget of a whole pass) and by the depth; directories are read in batches, never all at once.
const repairTick = 500 * time.Millisecond

var (
	repairMaxChange = 20000   // entries changed per pass
	repairMaxVisit  = 1000000 // entries looked at per pass
)

// repairMasks makes one pass and returns how many entries it changed. A tree that is not there is not an error.
func repairMasks(dir string) int {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0
	}
	defer root.Close()
	r := &repairer{root: root}
	// the root itself
	if fi, err := root.Lstat("."); err == nil && fi.IsDir() && fi.Mode().Perm()&0o050 != 0o050 {
		if root.Chmod(".", fi.Mode().Perm()|0o050) == nil {
			r.changed++
		}
	}
	r.walk(".", 0)
	return r.changed
}

type repairer struct {
	root          *os.Root
	seen, changed int
}

func (r *repairer) full() bool { return r.changed >= repairMaxChange || r.seen >= repairMaxVisit }

func (r *repairer) walk(rel string, depth int) {
	if depth > 16 || r.full() {
		return
	}
	f, err := r.root.Open(rel)
	if err != nil {
		return
	}
	defer f.Close()
	for {
		ents, rerr := f.ReadDir(256) // in batches: a directory of millions of entries is not loaded at once
		for _, e := range ents {
			if r.full() {
				return
			}
			r.seen++
			r.entry(rel, e.Name(), depth)
		}
		if rerr != nil { // io.EOF or a read error: either way this directory is done
			return
		}
	}
}

func (r *repairer) entry(rel, name string, depth int) {
	p := name
	if rel != "." {
		p = rel + "/" + name
	}
	fi, err := r.root.Lstat(p)
	if err != nil || fi.Mode()&fs.ModeSymlink != 0 {
		return
	}
	add := fs.FileMode(0)
	switch {
	case fi.Mode().IsRegular():
		add = 0o040
	case fi.IsDir():
		add = 0o050
	default:
		return
	}
	if fi.Mode().Perm()&add != add { // an entry that is already right costs a look, not budget
		if r.root.Chmod(p, fi.Mode().Perm()|add) == nil {
			r.changed++
		}
	}
	if fi.IsDir() {
		r.walk(p, depth+1)
	}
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
