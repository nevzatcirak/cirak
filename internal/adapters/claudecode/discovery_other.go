//go:build !unix

package claudecode

import (
	"errors"
	"io/fs"
)

// OSTree is not available off unix: the single-user root admission refuses.
type OSTree struct{}

func (OSTree) Lstat(string) (NodeInfo, error) {
	return NodeInfo{}, &fs.PathError{Op: "lstat", Err: errors.New("unsupported platform")}
}
func (OSTree) OpenDir(string) (DirReader, error) {
	return nil, &fs.PathError{Op: "open", Err: errors.New("unsupported platform")}
}
