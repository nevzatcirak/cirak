//go:build !linux

package docker

import "errors"

// GrantTree needs file-descriptor lists (Linux only).
func GrantTree(root string, bridge, c uint32, max int) (int, error) {
	return 0, errors.New("docker: access lists are Linux only")
}
