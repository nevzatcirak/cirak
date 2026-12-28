// Package unixsock says whether a process answers on a unix socket file, so a start never removes the socket of a running one (FIX-SECOND-SERVE, incident #2315:
// a second `cirak` replaced the socket files of the running Bridge and then died on its taken TCP port).
package unixsock

import (
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"
)

// ErrInUse is a socket a process answers on: it is not removed.
var ErrInUse = errors.New("socket in use")

// probeTimeout bounds the connect: a local connect is answered at once or refused at once.
const probeTimeout = time.Second

// CheckStale says whether the socket file at path may be removed: only when a connect to it is refused, the kernel's word that nobody listens on it any more (a
// crash or a kill left the file). A connect that is accepted, or that fails another way (a full queue of a busy listener, a timeout, a permission), is a process
// that may be running: ErrInUse, with a plain sentence that names the path. A file that is gone by now is no error (the caller binds next). what names the socket
// in the sentence ("admin socket").
func CheckStale(path, what string) error {
	c, err := net.DialTimeout("unix", path, probeTimeout)
	if err == nil {
		_ = c.Close()
		return inUse(path, what)
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) {
		return nil
	}
	return inUse(path, what)
}

func inUse(path, what string) error {
	return fmt.Errorf("%w: a process answers on the %s %s: another cirak is already running with this configuration (see `cirak status`; stop it first with `cirak stop`); refusing to start, nothing was changed", ErrInUse, what, path)
}
