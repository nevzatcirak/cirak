// Package procfs is ADR-035 slice S3's real /proc reader of the single-writer scan, in a leaf package (it imports only claudecode, which makes no OS
// call) so that the in-workspace agent of ADR-038 A1 AG1 (cmd/cirak-ws-run, a static binary) shares it without the Bridge's dependencies. The pure scan (claudecode.HolderScan) reads processes only through the
// claudecode.ProcFS interface, which has no method for environ; this is its production implementation, and it never opens environ either.
package procfs

import (
	"errors"
	"io"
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
	// ReadN reads at most n bytes of a file (the comm read).
	ReadN func(name string, n int) ([]byte, error)
}

// maxCmdline bounds the command line read (review #1229 P2-1). It is above anything one argument can hold (the kernel's MAX_ARG_STRLEN is 128 KiB)
// and above the default ARG_MAX (2 MiB with an 8 MiB stack), so a real command line is read to its end; a longer one is not cut but refused
// (errCmdlineTooLong), which makes the scan "unknown", never "none".
const maxCmdline = 2 << 20

// errCmdlineTooLong: the command line is longer than maxCmdline, so it cannot be read to its end.
var errCmdlineTooLong = errors.New("procfs: the command line is longer than the reader's bound")

// OSProcFS reads /proc (Root "" is /proc). It has no method that opens environ.
type OSProcFS struct {
	Root  string
	Seams *ProcSeams
}

func (p OSProcFS) seams() ProcSeams {
	s := ProcSeams{ReadDir: os.ReadDir, Readlink: os.Readlink, ReadFile: readBounded, Stat: os.Stat, ReadN: readN}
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
		if p.Seams.ReadN != nil {
			s.ReadN = p.Seams.ReadN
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

// Cmdline is the command line of the process, split at NUL, read to its end; one longer than maxCmdline is errCmdlineTooLong, never cut.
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
		return nil, errCmdlineTooLong // never cut: an element past the cut could be the session id
	}
	var out []string
	for _, a := range strings.Split(strings.TrimRight(string(data), "\x00"), "\x00") {
		if a != "" {
			out = append(out, a)
		}
	}
	return out, nil
}

// maxComm is the kernel's comm length (TASK_COMM_LEN 16, so 15 bytes) plus the newline; the read is bounded to it.
const maxComm = 16

// Comm is the short name of the process (/proc/<pid>/comm), without its newline; never environ.
func (p OSProcFS) Comm(pid int) (string, error) {
	f, err := p.entry(pid, "comm")
	if err != nil {
		return "", err
	}
	data, err := p.seams().ReadN(f, maxComm+1)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(data), "\n"), nil
}

// maxStat bounds the /proc/<pid>/stat read (D93 item 2): the comm (at most 15 bytes in parentheses) and some fifty numeric fields are far below it; a
// longer file is refused, never cut.
const maxStat = 4096

// errStat: /proc/<pid>/stat is not the kernel's "pid (comm) state ppid ..." line.
var errStat = errors.New("procfs: a malformed stat line")

// PPid is the parent pid of the process: the fourth field of /proc/<pid>/stat, read after the last ')' because the comm may hold spaces and
// parentheses. A missing process is fs.ErrNotExist; never environ.
func (p OSProcFS) PPid(pid int) (int, error) {
	f, err := p.entry(pid, "stat")
	if err != nil {
		return 0, err
	}
	data, err := p.seams().ReadN(f, maxStat+1)
	if err != nil {
		return 0, err
	}
	if len(data) > maxStat {
		return 0, errStat
	}
	i := strings.LastIndexByte(string(data), ')')
	if i < 0 {
		return 0, errStat
	}
	fields := strings.Fields(string(data[i+1:]))
	if len(fields) < 2 {
		return 0, errStat
	}
	ppid, err := strconv.Atoi(fields[1])
	if err != nil || ppid < 0 {
		return 0, errStat
	}
	return ppid, nil
}

// readN reads at most n bytes of a /proc file.
func readN(name string, n int) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, int64(n)))
}

// readBounded reads a /proc file up to one byte past maxCmdline: enough to read any real command line to its end, and to see that a longer one is
// longer, without reading an unbounded file into memory.
func readBounded(name string) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxCmdline+1))
}
