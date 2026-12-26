//go:build !linux

package seed

import (
	"errors"
	"os"
)

func renameNoReplace(from, to *os.Root, name string) error {
	return errors.New("renameat2 needs Linux")
}
