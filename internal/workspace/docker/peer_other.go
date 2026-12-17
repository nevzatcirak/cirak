//go:build !linux

package docker

import (
	"errors"
	"net"
)

// OSPeerUID is not available off Linux: every dial of the daemon is refused.
func OSPeerUID(net.Conn) (uint32, error) { return 0, errors.New("the Docker provider needs Linux") }
