//go:build !unix

package main

import (
	"fmt"
	"os"
)

// secureNewDir has no mode bits to set outside unix; it only refuses a path that is no longer the directory just made.
func secureNewDir(path string, _ int) error {
	st, err := os.Lstat(path)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s was replaced while it was being created", path)
	}
	return nil
}
