package claudecode

import (
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTree is the fake filesystem of the S3 tests: a map of nodes, chunked directory reads, and a recorded-open sentinel
// (opened lists every OpenDir; the resolution has no way to open a file, and the tests assert that no .jsonl was ever the
// subject of an OpenDir or a read).
type fakeTree struct {
	mu       sync.Mutex
	nodes    map[string]*fakeNode
	chunk    int
	opened   []string
	lstats   int
	reads    map[string]int // OpenDir count per directory
	nextIno  uint64
	readHook func(path string)
	// failLstat makes Lstat of a path fail with a permission error (a readable but not searchable directory);
	// foldCase makes Lstat match names case-insensitively (a case-insensitive filesystem such as the default macOS one).
	failLstat map[string]bool
	foldCase  bool
}

type fakeNode struct {
	mode     fs.FileMode
	dev, ino uint64
	mtime    time.Time
	children []string
}

func newFakeTree() *fakeTree {
	f := &fakeTree{nodes: map[string]*fakeNode{}, chunk: 3, reads: map[string]int{}}
	f.nodes["/"] = &fakeNode{mode: fs.ModeDir | 0o755, dev: 1, ino: 1}
	return f
}

func (f *fakeTree) ensure(p string, mode fs.FileMode) *fakeNode {
	if n, ok := f.nodes[p]; ok {
		return n
	}
	parent := path.Dir(p)
	if _, ok := f.nodes[parent]; !ok {
		f.ensure(parent, fs.ModeDir|0o755)
	}
	f.nextIno++
	n := &fakeNode{mode: mode, dev: 1, ino: 100 + f.nextIno, mtime: time.Unix(1_800_000_000, 0)}
	f.nodes[p] = n
	pn := f.nodes[parent]
	pn.children = append(pn.children, path.Base(p))
	return n
}

func (f *fakeTree) dir(p string) *fakeTree  { f.ensure(p, fs.ModeDir|0o755); return f }
func (f *fakeTree) file(p string) *fakeTree { f.ensure(p, 0o600); return f }
func (f *fakeTree) symlink(p string) *fakeTree {
	f.ensure(p, fs.ModeSymlink|0o777)
	return f
}

func (f *fakeTree) remove(p string) {
	delete(f.nodes, p)
	pn := f.nodes[path.Dir(p)]
	for i, c := range pn.children {
		if c == path.Base(p) {
			pn.children = append(pn.children[:i], pn.children[i+1:]...)
			break
		}
	}
}

func (f *fakeTree) Lstat(p string) (NodeInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lstats++
	if f.failLstat[p] {
		return NodeInfo{}, &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrPermission}
	}
	n, ok := f.nodes[p]
	if !ok && f.foldCase {
		for k, v := range f.nodes {
			if strings.EqualFold(k, p) {
				n, ok = v, true
				break
			}
		}
	}
	if !ok {
		return NodeInfo{}, &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrNotExist}
	}
	return NodeInfo{Mode: n.mode, Dev: n.dev, Ino: n.ino, MTime: n.mtime}, nil
}

type fakeReader struct {
	names []string
	pos   int
	chunk int
}

func (r *fakeReader) Next(n int) ([]string, bool, error) {
	if n <= 0 || n > r.chunk {
		n = r.chunk
	}
	end := r.pos + n
	if end > len(r.names) {
		end = len(r.names)
	}
	out := append([]string(nil), r.names[r.pos:end]...)
	r.pos = end
	return out, r.pos >= len(r.names), nil
}
func (r *fakeReader) Close() error { return nil }

func (f *fakeTree) OpenDir(p string) (DirReader, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, p)
	f.reads[p]++
	if f.readHook != nil {
		f.readHook(p)
	}
	n, ok := f.nodes[p]
	if !ok || n.mode&fs.ModeDir == 0 {
		return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrInvalid}
	}
	return &fakeReader{names: append([]string(nil), n.children...), chunk: f.chunk}, nil
}

func (f *fakeTree) sawJSONL() bool {
	for _, p := range f.opened {
		if strings.HasSuffix(p, ".jsonl") {
			return true
		}
	}
	return false
}

// ---- the standard world of the tests ----

const (
	dHome  = "/home/u"
	dRoot  = "/srv/app"
	dUUID1 = "11111111-1111-4111-8111-111111111111"
	dUUID2 = "22222222-2222-4222-8222-222222222222"
	dUUID3 = "33333333-3333-4333-8333-333333333333"
)

// encodeName is the CLI's documented rule for an ASCII path: every byte outside [A-Za-z0-9] becomes '-'.
func encodeName(p string) string {
	b := []byte(p)
	for i, c := range b {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
			b[i] = '-'
		}
	}
	return string(b)
}

// world builds ~/.claude/projects with one transcript per (directory, uuid) given, and the real directories.
func world(t *testing.T, sessions map[string]string, realDirs ...string) *fakeTree {
	t.Helper()
	f := newFakeTree()
	f.dir(dHome + "/.claude/projects")
	for _, d := range realDirs {
		f.dir(d)
	}
	keys := make([]string, 0, len(sessions))
	for u := range sessions {
		keys = append(keys, u)
	}
	sort.Strings(keys)
	for _, u := range keys {
		f.file(dHome + "/.claude/projects/" + encodeName(sessions[u]) + "/" + u + ".jsonl")
	}
	return f
}

func newDisc(f *fakeTree) *Discovery {
	clock := time.Unix(1_800_000_100, 0)
	return &Discovery{FS: f, Home: dHome, Roots: []string{dRoot}, Now: func() time.Time { return clock }}
}

func notAdmitted(t *testing.T, d *Discovery, uuid, why string) {
	t.Helper()
	a, err := d.Resolve(t.Context(), uuid)
	if err == nil {
		t.Errorf("%s: admitted %+v", why, a)
		return
	}
	if !isRefusal(err) {
		t.Errorf("%s: error %v is not a plain refusal", why, err)
	}
}

func isRefusal(err error) bool {
	return err != nil && strings.Contains(fmt.Sprint(err), "not admitted")
}
