//go:build linux

package seed

import (
	"os"

	"golang.org/x/sys/unix"
)

// renameNoReplace moves `from/<name>` to `to/<name>` with renameat2(RENAME_NOREPLACE), through descriptors of the two directories opened without following a link: a name that exists in `to`
// (the container can write there) is an error that is fs.ErrExist, and nothing is replaced. The container cannot make the Bridge write elsewhere by planting a link under that name.
func renameNoReplace(from, to *os.Root, name string) error {
	ff, err := from.Open(".")
	if err != nil {
		return err
	}
	defer ff.Close()
	tf, err := to.Open(".")
	if err != nil {
		return err
	}
	defer tf.Close()
	return unix.Renameat2(int(ff.Fd()), name, int(tf.Fd()), name, unix.RENAME_NOREPLACE)
}
