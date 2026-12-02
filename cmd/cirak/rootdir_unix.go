//go:build unix

package main

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// secureNewDir sets the mode of a directory this process just created to 0700 through a descriptor opened without
// following a symbolic link, after checking that the directory is owned by uid.
func secureNewDir(path string, uid int) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("%s was replaced while it was being created: %w", path, err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return err
	}
	if int(st.Uid) != uid {
		return fmt.Errorf("%s is not owned by you", path)
	}
	if err := unix.Fchmod(fd, 0o700); err != nil {
		return fmt.Errorf("its mode could not be set to 0700: %w", err)
	}
	return nil
}
