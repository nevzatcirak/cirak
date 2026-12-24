//go:build linux

package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// CONTAINER-UID (task #1763): the daemon's real uid map, not a guess. The process that listens on the rootless socket is asked for with SO_PEERCRED (the kernel's answer, not a claim
// of the peer), and its /proc/<pid>/uid_map (world readable, mode 0444) is read. Anything that goes wrong is an error and the provider refuses the workspace.
const maxUIDMapBytes = 16 << 10

// uidMapAfterRead is a test seam, called between the read of the map and the second look at the process. Nil in production.
var uidMapAfterRead func()

func procUIDMap(socket string, daemonUID uint32) ([]docker.IDRange, error) {
	return readUIDMapOf(socket, "/proc", daemonUID)
}

// readUIDMapOf is procUIDMap with the proc directory as a parameter (a test points it at a fixture). Reviews #1772 P3-1 and #1773 P3-1 (task #1777): the process on the other end must be
// the daemon's user (the uid the kernel reports for the peer, and again the real uid of /proc/<pid>/status), and it must still be the same process when the map has been read (its start
// time in /proc/<pid>/stat before and after): a recycled pid is refused. The directory of the socket is the daemon user's 0700, so this refuses what could not happen; it makes the read itself
// say so.
func readUIDMapOf(socket, procDir string, daemonUID uint32) ([]docker.IDRange, error) {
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
	if err := checkPeer(cred, cerr, daemonUID); err != nil {
		return nil, err
	}
	pid := procDir + "/" + strconv.Itoa(int(cred.Pid))
	start, err := procStart(pid)
	if err != nil {
		return nil, err
	}
	if uid, err := procRealUID(pid); err != nil || uid != daemonUID {
		return nil, errors.New("the process on the socket is not the daemon's user")
	}
	f, err := os.Open(pid + "/uid_map")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxUIDMapBytes+1))
	if err != nil || len(b) > maxUIDMapBytes {
		return nil, errors.New("the uid map is unreadable")
	}
	if uidMapAfterRead != nil {
		uidMapAfterRead()
	}
	if again, err := procStart(pid); err != nil || again != start {
		return nil, errors.New("the process on the socket changed while its map was read")
	}
	return docker.ParseUIDMap(b)
}

// checkPeer is the kernel's answer about the peer, judged: it must be known, have a pid, and be the daemon's user.
func checkPeer(cred *syscall.Ucred, cerr error, daemonUID uint32) error {
	if cerr != nil || cred == nil || cred.Pid <= 0 {
		return errors.New("the daemon's process is not known")
	}
	if cred.Uid != daemonUID {
		return errors.New("the process on the socket is not the daemon's user")
	}
	return nil
}

// procStart is the start time of a process (field 22 of /proc/<pid>/stat, counted after the command's closing parenthesis, which may itself hold spaces and parentheses).
func procStart(pidDir string) (string, error) {
	b, err := os.ReadFile(pidDir + "/stat")
	if err != nil || len(b) > 8192 {
		return "", errors.New("the process is unreadable")
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return "", errors.New("the process is unreadable")
	}
	f := strings.Fields(string(b[i+1:]))
	if len(f) < 20 { // field 3 is f[0]; field 22 is f[19]
		return "", errors.New("the process is unreadable")
	}
	return f[19], nil
}

// procRealUID is the real uid of /proc/<pid>/status ("Uid:\treal\teffective\t...").
func procRealUID(pidDir string) (uint32, error) {
	b, err := os.ReadFile(pidDir + "/status")
	if err != nil || len(b) > 16<<10 {
		return 0, errors.New("the process is unreadable")
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, "Uid:") {
			f := strings.Fields(l[4:])
			if len(f) < 2 {
				break
			}
			n, err := strconv.ParseUint(f[0], 10, 32)
			if err != nil {
				break
			}
			return uint32(n), nil
		}
	}
	return 0, errors.New("the process is unreadable")
}
