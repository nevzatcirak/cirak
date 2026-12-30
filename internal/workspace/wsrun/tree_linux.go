package wsrun

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// treeLstat is the walk's lstat (a seam for the test of an entry that goes away while the tree is read).
var treeLstat = syscall.Lstat

func tree(argv []string, o Options) int {
	if !treeArgs(argv) {
		return refuse(o)
	}
	max := o.TreeMax
	if max <= 0 {
		max = defaultTreeMax
	}
	w := bufio.NewWriter(o.Stdout)
	n, truncated := 0, false
	var walk func(p string, depth int) error
	walk = func(p string, depth int) error {
		if n >= max {
			truncated = true
			return nil
		}
		var st syscall.Stat_t
		if err := treeLstat(p, &st); err != nil {
			switch {
			case depth == 0 && errors.Is(err, syscall.ENOENT): // a root that is not there is said
				n++
				_, werr := fmt.Fprintf(w, "%s missing\n", strconv.Quote(p))
				return werr
			case errors.Is(err, syscall.ENOENT): // an entry that went away while the tree was read (the CLI writes while runs live): it is not there
				return nil
			}
			return err
		}
		n++
		if _, err := fmt.Fprintf(w, "%s %o %d %d %d %d %d %d\n", strconv.Quote(p), st.Mode, uint64(st.Dev), st.Ino, st.Mtim.Nano(), st.Size, uint64(st.Nlink), st.Uid); err != nil {
			return err
		}
		if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
			return nil
		}
		if depth >= maxTreeDepth {
			truncated = true
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		names, err := f.Readdirnames(-1)
		f.Close()
		if err != nil {
			return err
		}
		for _, name := range names {
			if err := walk(filepath.Join(p, name), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	for _, r := range argv[1:] {
		if err := walk(r, 0); err != nil {
			if o.Stderr != nil {
				_, _ = io.WriteString(o.Stderr, "cirak-ws-run: the tree cannot be read\n")
			}
			return 1
		}
	}
	end := "end complete\n"
	if truncated {
		end = "end truncated\n"
	}
	if _, err := io.WriteString(w, end); err != nil || w.Flush() != nil {
		return 1
	}
	return 0
}
