//go:build !unix

package history

import "os"

// ownedByMe: there is no owner to compare on this platform; the mode check still runs.
func ownedByMe(os.FileInfo) bool { return true }

// noFollow: no such flag on this platform; the read of the file's kind below still runs.
const noFollow = 0

// ownFile: a plain file; there is no owner or link count to compare on this platform.
func ownFile(fi os.FileInfo) bool { return fi.Mode().IsRegular() }
