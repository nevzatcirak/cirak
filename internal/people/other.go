//go:build !unix

package people

import (
	"os"
	"time"
)

const noFollow = 0

func ownedByMe(os.FileInfo) bool { return true }

// lockFile: off Unix there is no inter-process lock; the store's own mutex orders its callers and only the Bridge writes the file.
func lockFile(string, time.Duration) (func(), error) { return func() {}, nil }
