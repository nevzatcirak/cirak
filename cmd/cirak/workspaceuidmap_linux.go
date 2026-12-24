//go:build linux

package main

import (
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// CONTAINER-UID (task #1763): the daemon's real uid map, not a guess. The process that listens on the rootless socket is asked for with SO_PEERCRED (the kernel's answer, not a claim
// of the peer), and its /proc/<pid>/uid_map (world readable, mode 0444) is read. Anything that goes wrong is an error and the provider refuses the workspace.
const maxUIDMapBytes = 16 << 10

func procUIDMap(socket string) ([]docker.IDRange, error) {
	return readUIDMapOf(socket, "/proc")
}

// readUIDMapOf is procUIDMap with the proc directory as a parameter (a test points it at a fixture).
func readUIDMapOf(socket, procDir string) ([]docker.IDRange, error) {
	c, err := net.DialTimeout("unix", socket, 2*time.Second)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return nil, errors.New("not a unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *syscall.Ucred
	var cerr error
	if err := raw.Control(func(fd uintptr) {
		cred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil {
		return nil, err
	}
	if cerr != nil || cred == nil || cred.Pid <= 0 {
		return nil, errors.New("the daemon's process is not known")
	}
	f, err := os.Open(procDir + "/" + strconv.Itoa(int(cred.Pid)) + "/uid_map")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxUIDMapBytes+1))
	if err != nil || len(b) > maxUIDMapBytes {
		return nil, errors.New("the uid map is unreadable")
	}
	return docker.ParseUIDMap(b)
}
