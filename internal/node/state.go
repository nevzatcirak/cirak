package node

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nevzatcirak/cirak/internal/passauth"
)

// The node's password, setup code, lockout and local reset are internal/passauth's (ADR-031 A5, D191): one package for the console's sign-in and the node's page. This file only
// makes the directory: 0700, in the node's own state directory, and refuses a link or a looser one before passauth looks at the files in it.

// OpenAuth makes the state directory when it is not there, checks it, and opens the password service on it.
func OpenAuth(dir string, o passauth.Options) (*passauth.Service, error) {
	if dir == "" || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return nil, errors.New("node.state_dir must be an absolute, clean path")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("the node's state directory cannot be made: %v", err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return nil, fmt.Errorf("the node's state directory cannot be read: %v", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return nil, errors.New("the node's state directory is a link or not a directory")
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("the node's state directory is open to others (mode %04o): it must be 0700", fi.Mode().Perm())
	}
	o.Dir = dir
	return passauth.Open(o)
}
