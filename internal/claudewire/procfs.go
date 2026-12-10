package claudewire

// ADR-035 slice S3: the real /proc reader of the single-writer scan. The pure scan (claudecode.HolderScan) reads processes only through the
// claudecode.ProcFS interface, which has no method for environ; this is its production implementation, and it never opens environ either.

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

var _ claudecode.ProcFS = OSProcFS{}

// ProcSeams are the file operations of OSProcFS, replaceable by a test that records every path it touches.
type ProcSeams struct {
	ReadDir  func(string) ([]os.DirEntry, error)
	Readlink func(string) (string, error)
	ReadFile func(string) ([]byte, error)
	Stat     func(string) (fs.FileInfo, error)
}

// maxCmdline bounds the command line read for a node process.
const maxCmdline = 64 << 10

// OSProcFS reads /proc (Root "" is /proc). It has no method that opens environ.
type OSProcFS struct {
	Root  string
	Seams *ProcSeams
}

func (p OSProcFS) seams() ProcSeams {
	s := ProcSeams{ReadDir: os.ReadDir, Readlink: os.Readlink, ReadFile: os.ReadFile, Stat: os.Stat}
	if p.Seams != nil {
		if p.Seams.ReadDir != nil {
			s.ReadDir = p.Seams.ReadDir
		}
		if p.Seams.Readlink != nil {
			s.Readlink = p.Seams.Readlink
		}
		if p.Seams.ReadFile != nil {
			s.ReadFile = p.Seams.ReadFile
		}
		if p.Seams.Stat != nil {
			s.Stat = p.Seams.Stat
		}
	}
	return s
}

func (p OSProcFS) root() (string, error) {
	if p.Root != "" {
		return p.Root, nil
	}
	if runtime.GOOS != "linux" {
		return "", claudecode.ErrScanUnavailable
	}
	return "/proc", nil
}

func (p OSProcFS) entry(pid int, name string) (string, error) {
	root, err := p.root()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, strconv.Itoa(pid), name), nil
}

// PIDs lists the numeric entries of the process directory.
func (p OSProcFS) PIDs() ([]int, error) {
	root, err := p.root()
	if err != nil {
		return nil, err
	}
	ents, err := p.seams().ReadDir(root)
	if err != nil {
		return nil, err
	}
	var out []int
	for _, e := range ents {
		if n, err := strconv.Atoi(e.Name()); err == nil && n > 0 && strconv.Itoa(n) == e.Name() {
			out = append(out, n)
		}
	}
	return out, nil
}

// Owner is the uid of the process directory.
func (p OSProcFS) Owner(pid int) (uint32, error) {
	dir, err := p.entry(pid, "")
	if err != nil {
		return 0, err
	}
	fi, err := p.seams().Stat(strings.TrimSuffix(dir, "/"))
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, claudecode.ErrScanUnavailable
	}
	return st.Uid, nil
}

// Exe is the resolved binary of the process.
func (p OSProcFS) Exe(pid int) (string, error) {
	f, err := p.entry(pid, "exe")
	if err != nil {
		return "", err
	}
	return p.seams().Readlink(f)
}

// Cwd is the working directory of the process.
func (p OSProcFS) Cwd(pid int) (string, error) {
	f, err := p.entry(pid, "cwd")
	if err != nil {
		return "", err
	}
	return p.seams().Readlink(f)
}

// Cmdline is the command line of the process, bounded, split at NUL.
func (p OSProcFS) Cmdline(pid int) ([]string, error) {
	f, err := p.entry(pid, "cmdline")
	if err != nil {
		return nil, err
	}
	data, err := p.seams().ReadFile(f)
	if err != nil {
		return nil, err
	}
	if len(data) > maxCmdline {
		data = data[:maxCmdline]
	}
	var out []string
	for _, a := range strings.Split(strings.TrimRight(string(data), "\x00"), "\x00") {
		if a != "" {
			out = append(out, a)
		}
	}
	return out, nil
}
