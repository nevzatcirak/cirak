//go:build unix

package console

import (
	"os"
	"syscall"
)

// osLstatSocket is the operating system's lstat, reduced to what the gate asks of a workspace socket.
func osLstatSocket(p string) (SocketInfo, error) {
	i, err := os.Lstat(p)
	if err != nil {
		return SocketInfo{}, err
	}
	si := SocketInfo{IsSocket: i.Mode()&os.ModeSocket != 0, IsLink: i.Mode()&os.ModeSymlink != 0}
	if st, ok := i.Sys().(*syscall.Stat_t); ok {
		si.UID = uint32(st.Uid)
	}
	return si, nil
}
