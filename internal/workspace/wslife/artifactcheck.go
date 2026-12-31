package wslife

import "os"

// ARCHIVE-DOWNLOAD (task #2723): the checks of the artifact directory that internal/archives (the record of the archives and the download) shares with the export. They read and remove nothing.

// StampLayout is the layout of an export's directory name (a UTC time).
const StampLayout = stampLayout

// CheckArtifactDir is the owner rule of ADR-038 6.3 for the artifact directory and every ancestor of it.
func CheckArtifactDir(dir string) error { return checkArtifactDir(dir) }

// PrivateDirExists says p is a real directory of the Bridge's uid with mode 0700 (the workspace's directory of the artifact directory, or an export's).
func PrivateDirExists(p string) error { return privateDir(p, false) }

// OwnedByBridge says the file's owner is the Bridge's own uid (a file system that does not say is not trusted).
func OwnedByBridge(i os.FileInfo) bool { return owner(i, bridgeUID()) }
