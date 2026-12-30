package wsrun

import (
	"io"
	"os"
	"syscall"
)

func read(argv []string, o Options) int {
	root, rel, off, n, ok := readArgs(argv)
	if !ok {
		return refuse(o)
	}
	fail := func() int {
		if o.Stderr != nil {
			_, _ = io.WriteString(o.Stderr, "cirak-ws-run: the file cannot be read\n")
		}
		return 1
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return fail()
	}
	defer r.Close()
	if fi, err := r.Lstat(rel); err != nil || !fi.Mode().IsRegular() { // a link, a directory, a pipe or a device is refused before it is opened
		return fail()
	}
	f, err := r.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return fail()
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() { // what was opened is still a regular file
		return fail()
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return fail()
	}
	if _, err := io.Copy(o.Stdout, io.LimitReader(f, n)); err != nil {
		return 1
	}
	return 0
}
