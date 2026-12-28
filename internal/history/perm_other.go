//go:build !unix

package history

import "os"

// ownedByMe: there is no owner to compare on this platform; the mode check still runs.
func ownedByMe(os.FileInfo) bool { return true }
