package wsrun

import (
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// K8S-7a (task #2684): `cirak-ws-run tree <root>...` prints a read-only snapshot of up to four roots: every entry as `"<path>" <mode> <dev> <ino> <mtime ns>` (the path quoted as
// strconv.Quote writes it, the mode the kernel's st_mode in octal), a missing root as `"<path>" missing`, and a last line `end complete` or `end truncated` (a bound was hit). Links are
// listed, never followed. The Bridge reads it back with ParseTreeLine and serves it as the harness's tree of a Kubernetes workspace.

// TreeCommand is the snapshot's command.
const TreeCommand = "tree"

const (
	maxTreeRoots   = 4
	maxTreeDepth   = 8
	defaultTreeMax = 20000
)

// TreeEntry is one entry of a snapshot.
type TreeEntry struct {
	Path     string
	Mode     fs.FileMode
	Dev, Ino uint64
	MTime    time.Time
	Missing  bool
}

func treeArgs(argv []string) bool {
	if len(argv) < 2 || len(argv) > 1+maxTreeRoots {
		return false
	}
	for _, r := range argv[1:] {
		if !filepath.IsAbs(r) || filepath.Clean(r) != r || r == "/" {
			return false
		}
	}
	return true
}

// unixMode turns a kernel st_mode into an fs.FileMode (type bits and permissions).
func unixMode(m uint32) fs.FileMode {
	mode := fs.FileMode(m & 0o777)
	switch m & 0o170000 {
	case 0o040000:
		mode |= fs.ModeDir
	case 0o120000:
		mode |= fs.ModeSymlink
	case 0o100000:
	case 0o010000:
		mode |= fs.ModeNamedPipe
	case 0o140000:
		mode |= fs.ModeSocket
	case 0o020000:
		mode |= fs.ModeDevice | fs.ModeCharDevice
	case 0o060000:
		mode |= fs.ModeDevice
	default:
		mode |= fs.ModeIrregular
	}
	return mode
}

// ParseTreeLine reads one entry line back, exactly as the wrapper writes it.
func ParseTreeLine(l string) (TreeEntry, bool) {
	if !strings.HasPrefix(l, `"`) {
		return TreeEntry{}, false
	}
	q, err := strconv.QuotedPrefix(l)
	if err != nil {
		return TreeEntry{}, false
	}
	p, err := strconv.Unquote(q)
	if err != nil || !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return TreeEntry{}, false
	}
	rest := strings.TrimPrefix(l, q)
	if rest == " missing" {
		return TreeEntry{Path: p, Missing: true}, true
	}
	f := strings.Split(strings.TrimPrefix(rest, " "), " ")
	if !strings.HasPrefix(rest, " ") || len(f) != 4 {
		return TreeEntry{}, false
	}
	m, e1 := strconv.ParseUint(f[0], 8, 32)
	dev, e2 := strconv.ParseUint(f[1], 10, 64)
	ino, e3 := strconv.ParseUint(f[2], 10, 64)
	ns, e4 := strconv.ParseInt(f[3], 10, 64)
	if e1 != nil || e2 != nil || e3 != nil || e4 != nil {
		return TreeEntry{}, false
	}
	return TreeEntry{Path: p, Mode: unixMode(uint32(m)), Dev: dev, Ino: ino, MTime: time.Unix(0, ns)}, true
}

// ReadCommand is `cirak-ws-run read <root> <rel> <offset> <max>` (K8S-7a): at most max bytes (and never more than MaxRead) of one regular file under root, from offset.
const ReadCommand = "read"

// MaxRead bounds one read.
const MaxRead = 4 << 20

func readArgs(argv []string) (root, rel string, off, n int64, ok bool) {
	if len(argv) != 5 || !filepath.IsAbs(argv[1]) || filepath.Clean(argv[1]) != argv[1] || argv[1] == "/" || argv[2] == "" || filepath.IsAbs(argv[2]) {
		return "", "", 0, 0, false
	}
	off, e1 := strconv.ParseInt(argv[3], 10, 64)
	n, e2 := strconv.ParseInt(argv[4], 10, 64)
	if e1 != nil || e2 != nil || off < 0 || n <= 0 || n > MaxRead {
		return "", "", 0, 0, false
	}
	return argv[1], argv[2], off, n, true
}
