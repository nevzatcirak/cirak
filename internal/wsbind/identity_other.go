//go:build !unix

package wsbind

// fsIdentity needs a file system that reports a device and an inode; without one no project can be bound.
func fsIdentity(cloneRoot, name string) (uint64, uint64, error) {
	return 0, 0, refuse(ReasonRootUnsafe)
}
