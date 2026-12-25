//go:build unix

package wsauth

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/security"
	"golang.org/x/sys/unix"
)

// ancestorCheck is the shared private-chain rule of ADR-032 S1; a test replaces it to reach the checks that come after it.
var ancestorCheck = security.CheckPrivateChain

func ownerUID(info fs.FileInfo) (uint32, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return uint32(st.Uid), true
}

// LoadKey reads the key file (`console.ws_key_file`, ADR-038 A5 2.2 step 3) the way ADR-031 section 2 reads the gate's secret: every ancestor directory owned by root or the service
// user and not group- or other-writable (a sticky root-owned one is allowed), the last component opened with O_NOFOLLOW (a link is refused) and O_NONBLOCK (a FIFO cannot block the
// open), a regular file of mode exactly 0600 owned by the service user, no setuid, setgid or sticky bit, at least MinKey bytes and at most 4096. One trailing newline is dropped. The
// error texts name no path and no byte of the file.
func LoadKey(path string, serviceUID uint32) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("ws key file: the path must be absolute and clean")
	}
	dir, base := filepath.Split(path)
	realDir, err := filepath.EvalSymlinks(filepath.Clean(dir))
	if err != nil {
		return nil, errors.New("ws key file: the directory is inaccessible")
	}
	issues, exists, err := ancestorCheck(realDir, int(serviceUID), security.ChainOptions{Lstat: os.Lstat,
		Owner: func(_ string, info fs.FileInfo) (uint32, bool) { return ownerUID(info) }})
	if err != nil || !exists {
		return nil, errors.New("ws key file: an ancestor directory cannot be inspected")
	}
	if len(issues) != 0 {
		return nil, errors.New("ws key file: an ancestor directory is not private to root and the service user")
	}
	fd, err := unix.Open(filepath.Join(realDir, base), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, errors.New("ws key file: inaccessible (a symlink is refused)")
	}
	f := os.NewFile(uintptr(fd), "ws-key")
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, errors.New("ws key file: inaccessible")
	}
	if !info.Mode().IsRegular() || info.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 || info.Mode().Perm() != 0o600 {
		return nil, errors.New("ws key file: must be a regular file with mode 0600")
	}
	if owner, ok := ownerUID(info); !ok || owner != serviceUID {
		return nil, errors.New("ws key file: must be owned by the service user")
	}
	const maxKeyFile = 4096
	if info.Size() < MinKey || info.Size() > maxKeyFile+1 {
		return nil, errors.New("ws key file: size out of range")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxKeyFile+2))
	if err != nil || len(b) < MinKey || len(b) > maxKeyFile+1 {
		return nil, errors.New("ws key file: unreadable or size out of range")
	}
	if b[len(b)-1] == '\n' {
		b = b[:len(b)-1]
	}
	if len(b) < MinKey || len(b) > maxKeyFile {
		return nil, errors.New("ws key file: size out of range")
	}
	return b, nil
}
