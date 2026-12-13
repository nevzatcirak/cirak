//go:build linux

package docker

import (
	"errors"
	"net"
	"syscall"
)

// OSPeerUID is the uid of the process at the other end of a Unix connection (SO_PEERCRED: the kernel's record, not the file system's). Anything that is not a Unix connection
// is refused, never guessed.
func OSPeerUID(c net.Conn) (uint32, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, errors.New("not a Unix connection")
	}
	rc, err := uc.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var cerr error
	if err := rc.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return 0, err
	}
	if cerr != nil || cred == nil {
		return 0, errors.New("no peer credentials")
	}
	return cred.Uid, nil
}
