package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// The chain validators (the command's directories, the history directory's ancestors) read the filesystem through claudeChainFS.
// A temp tree lives under /tmp, which the every-ancestor rule refuses (a world-writable directory), so the whole suite reads the
// real tree through tolerantChainFS: the real type and permission bits of everything below the temp directory, a root-owned 0755
// directory for the temp directory's own ancestors. The parity tests below replace it with an explicit map.

type tolerantChainFS struct{}

func (tolerantChainFS) Lstat(p string) (claudecode.FileInfo, error) {
	tmp, _ := filepath.EvalSymlinks(os.TempDir())
	if p == "/" || tmp == p || strings.HasPrefix(tmp+"/", p+"/") {
		return claudecode.FileInfo{Mode: fs.ModeDir | 0o755, UID: 0, Nlink: 2}, nil
	}
	i, err := claudecode.OSFS{}.Lstat(p)
	if err != nil {
		return i, err
	}
	if int(i.UID) == os.Geteuid() {
		i.UID = uint32(fakeUID) // the suite's own files belong to the single-user rules' caller (see fakeUID); owners are exercised through the explicit maps
	}
	return i, nil
}

func TestMain(m *testing.M) {
	if mode := os.Getenv("DOCKER_HELPER"); mode != "" { // the in-image claude of the end-to-end tests, run by the real wrapper inside the fake daemon's exec (wse2e_test.go)
		os.Exit(e2eClaude(mode))
	}
	claudeChainFS = tolerantChainFS{}
	code := m.Run()
	removeStaticBuilds() // CI-TIME (#3079): the static builds the real-Docker tests share
	os.Exit(code)
}

// mapChainFS is an explicit tree for the parity tests.
type mapChainFS map[string]claudecode.FileInfo

func (c mapChainFS) Lstat(p string) (claudecode.FileInfo, error) {
	if i, ok := c[p]; ok {
		return i, nil
	}
	return claudecode.FileInfo{}, &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrNotExist}
}

func withChainFS(t *testing.T, f claudecode.FS) {
	t.Helper()
	old := claudeChainFS
	claudeChainFS = f
	t.Cleanup(func() { claudeChainFS = old })
}

func cdir(mode fs.FileMode, uid uint32) claudecode.FileInfo {
	return claudecode.FileInfo{Mode: fs.ModeDir | mode, UID: uid, Nlink: 2}
}
