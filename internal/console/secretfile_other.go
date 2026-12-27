//go:build !unix

package console

import (
	"errors"
	"io/fs"
)

func ownerUID(fs.FileInfo) (uint32, bool) { return 0, false }

func readGateSecret(string, uint32, func([]byte) ([]byte, error)) ([]byte, error) {
	return nil, errors.New("gate secret file: not supported on this platform")
}
