//go:build !linux

package docker

import (
	"errors"
	"os"
)

// OSFS is not available off Linux: the Docker provider is a Linux feature (a rootless daemon, /proc, group ids), so every check refuses.
type osFS struct{}

func OSFS() FS { return osFS{} }

var errNotLinux = errors.New("the Docker provider needs Linux")

func (osFS) Lstat(string) (FileInfo, error)           { return FileInfo{}, errNotLinux }
func (osFS) Mkdir(string, os.FileMode) error          { return errNotLinux }
func (osFS) CreateFile(string, os.FileMode) error     { return errNotLinux }
func (osFS) SetACL(string, bool, ACL) error           { return errNotLinux }
func (osFS) ACLSupported(string) error                { return errNotLinux }
func (osFS) Chmod(string, os.FileMode) error          { return errNotLinux }
func (osFS) RemoveAll(string) error                   { return errNotLinux }
func (osFS) FreeBytes(string) (uint64, error)         { return 0, errNotLinux }
func (osFS) Backing(string) (string, []string, error) { return "", nil, errNotLinux }

// TotalBytes is not available off Linux.
func TotalBytes(string) (uint64, error) { return 0, errNotLinux }

// ReadACLFile is not available off Linux: every list is unknown.
func ReadACLFile(*os.File) (access, def ACL, unknown bool) { return nil, nil, true }
