package wslife

// The two checks of an export's destination, for the archive of a project's clone (PROJECT-REMOVE, D230), which is written by its own package (internal/workspace/projectarchive) because this
// package's guard (guard_test.go) lets only Export remove or rename anything. Neither of these removes, renames or writes a file's content.

// CheckArtifactDir, the owner rule of ADR-038 6.3 for the artifact directory, is in artifactcheck.go (ARCHIVE-DOWNLOAD, #2723): main and this branch both declared it, one is kept.

// EnsurePrivateDir makes the directory p (one level, not its parents) with mode 0700 when it is absent, and checks that it is a real directory of the Bridge's uid with exactly that mode.
func EnsurePrivateDir(p string) error { return privateDir(p, true) }
