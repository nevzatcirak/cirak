package wsrun

import (
	"errors"
	"io"
	"os"
	"path/filepath"
)

// CopyPartsCommand is `cirak-ws-run copy-parts <src> <dst>` (K8S-6b, D201 DQ-2640-2 (b)): the init container of a pod that has no image volumes copies the programs of the parts image
// into the pod's emptyDir. Only the regular files of src, each at most maxPartFile and at most maxParts of them, become 0555 files of a new dst; anything else in src refuses the copy,
// and an existing file of dst is never written over.
const CopyPartsCommand = "copy-parts"

const (
	maxParts    = 64
	maxPartFile = 1 << 30
)

var errParts = errors.New("wsrun: the parts cannot be copied")

func copyParts(argv []string, o Options) int {
	if len(argv) != 3 || !filepath.IsAbs(argv[1]) || filepath.Clean(argv[1]) != argv[1] || !filepath.IsAbs(argv[2]) || filepath.Clean(argv[2]) != argv[2] {
		return refuse(o)
	}
	if err := copyPartsDir(argv[1], argv[2]); err != nil {
		if o.Stderr != nil {
			_, _ = io.WriteString(o.Stderr, "cirak-ws-run: the parts cannot be copied\n")
		}
		return 1
	}
	return 0
}

func copyPartsDir(src, dst string) error {
	ents, err := os.ReadDir(src)
	if err != nil || len(ents) > maxParts {
		return errParts
	}
	for _, e := range ents { // the whole source is checked before anything is written
		i, err := e.Info()
		if err != nil || !i.Mode().IsRegular() || i.Size() > maxPartFile {
			return errParts
		}
	}
	if err := os.MkdirAll(dst, 0o755); err != nil || os.Chmod(dst, 0o755) != nil { // whatever the umask: the workspace's user is not the copier
		return errParts
	}
	for _, e := range ents {
		if err := copyPart(filepath.Join(src, e.Name()), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyPart(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return errParts
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o555)
	if err != nil {
		return errParts
	}
	_, cerr := io.Copy(out, io.LimitReader(in, maxPartFile+1))
	if err := out.Close(); cerr != nil || err != nil {
		return errParts
	}
	return os.Chmod(to, 0o555)
}
