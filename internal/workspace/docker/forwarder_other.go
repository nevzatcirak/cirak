//go:build !linux

package docker

import (
	"context"
	"net"
	"os"
)

// ListenForwarder is not available off Linux: the Docker provider is a Linux feature (a rootless daemon, SO_PEERCRED).
func ListenForwarder(string, uint32, func(net.Conn) (uint32, error), func(context.Context) (net.Conn, error)) (Forwarder, error) {
	return nil, errNotLinux
}

// OSWriteNew is not available off Linux.
func OSWriteNew(string, []byte, os.FileMode) error { return errNotLinux }

// ListenForwarderAs is not available off Linux.
func ListenForwarderAs(string, string, uint32, func(net.Conn) (uint32, error), func(context.Context) (net.Conn, error)) (Forwarder, error) {
	return nil, errNotLinux
}
