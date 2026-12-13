//go:build linux

package docker

import (
	"errors"
	"net"
)

// OSPeerUID is a STUB (no behaviour yet).
func OSPeerUID(net.Conn) (uint32, error) { return 0, errors.New("stub") }
