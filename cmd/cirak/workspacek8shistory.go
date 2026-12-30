package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/kubernetes"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// K8S-7b (task #2684, D207): the Claude harness reads a Kubernetes workspace's sessions from its claim, through the provider's bounded, read-only reads (K8S-7a). kubeRemote is the
// harness's RemoteDir of one workspace: Tree is one snapshot of the claim served under the workspace's own paths (<state>/<id>/claude and <state>/<id>/work, which do not exist on
// this host), Tail reads a transcript of the claim's claude/ pinned to the device and inode of its entry. A workspace whose pod does not run is stopped: nothing is started to read
// it, and its history is read when it is started (D207).

// kubeHistorySource is the provider's three reads of the claim.
type kubeHistorySource interface {
	HistoryTree(ctx context.Context, id workspace.ID) (kubernetes.HistoryTree, error)
	HistoryStat(ctx context.Context, id workspace.ID, rel string) (wsrun.TreeEntry, error)
	HistoryRead(ctx context.Context, id workspace.ID, rel string, off, max int64, pin *wsrun.FileID) ([]byte, error)
}

type kubeRemote struct {
	src          kubeHistorySource
	id           workspace.ID
	work, claude string
}

// historyRemoteOf is the Remote of a workspace of the runtime's provider: a Kubernetes workspace has one, any other none.
func historyRemoteOf(p workspace.Provider, id workspace.ID, work, claude string) claudewire.RemoteDir {
	if kp, ok := p.(*kubeProvider); ok && kp != nil {
		return kubeRemote{src: kp, id: id, work: work, claude: claude}
	}
	return nil
}

var errKubeSnapshotCut = errors.New("workspace: the claim's tree is over the bound of one snapshot")

// podPath maps a path under the workspace's claude or work directory to the claim's, "" for any other.
func (k kubeRemote) podPath(p string) string {
	for _, r := range [...][2]string{{k.claude, "/claude"}, {k.work, "/work"}} {
		if p == r[0] || strings.HasPrefix(p, r[0]+"/") {
			return kubernetes.HistoryDir + r[1] + strings.TrimPrefix(p, r[0])
		}
	}
	return ""
}

func (k kubeRemote) Tree(ctx context.Context) (claudecode.TreeFS, error) {
	t, err := k.src.HistoryTree(ctx, k.id)
	if err != nil {
		var we *workspace.Error
		if errors.As(err, &we) && we.Reason == workspace.ReasonUnavailable {
			return nil, fmt.Errorf("%w", claudewire.ErrWorkspaceStopped)
		}
		return nil, err
	}
	if !t.Complete { // a cut snapshot could say a name is absent that is there: it is no answer
		return nil, errKubeSnapshotCut
	}
	s := &kubeSnapshot{k: k, entries: map[string]wsrun.TreeEntry{}, children: map[string][]string{}}
	for _, e := range t.Entries {
		if e.Missing {
			continue
		}
		s.entries[e.Path] = e
		if dir, name := path.Split(e.Path); e.Path != kubernetes.HistoryDir+"/claude" && e.Path != kubernetes.HistoryDir+"/work" {
			s.children[strings.TrimSuffix(dir, "/")] = append(s.children[strings.TrimSuffix(dir, "/")], name)
		}
	}
	for _, c := range s.children {
		sort.Strings(c)
	}
	return s, nil
}

// kubeSnapshot is one snapshot of the claim as a claudecode.TreeFS.
type kubeSnapshot struct {
	k        kubeRemote
	entries  map[string]wsrun.TreeEntry
	children map[string][]string
}

func notExist(op, p string) error { return &fs.PathError{Op: op, Path: p, Err: fs.ErrNotExist} }

func (s *kubeSnapshot) Lstat(p string) (claudecode.NodeInfo, error) {
	if !path.IsAbs(p) || path.Clean(p) != p {
		return claudecode.NodeInfo{}, notExist("lstat", p)
	}
	if pp := s.k.podPath(p); pp != "" {
		e, ok := s.entries[pp]
		if !ok {
			return claudecode.NodeInfo{}, notExist("lstat", p)
		}
		return claudecode.NodeInfo{Mode: e.Mode, Dev: e.Dev, Ino: e.Ino, MTime: e.MTime}, nil
	}
	if p == "/" || strings.HasPrefix(s.k.claude, p+"/") || strings.HasPrefix(s.k.work, p+"/") { // a directory above the workspace's two: no part of the claim, a plain directory
		return claudecode.NodeInfo{Mode: fs.ModeDir | 0o755}, nil
	}
	return claudecode.NodeInfo{}, notExist("lstat", p)
}

func (s *kubeSnapshot) OpenDir(p string) (claudecode.DirReader, error) {
	pp := ""
	if path.IsAbs(p) && path.Clean(p) == p {
		pp = s.k.podPath(p)
	}
	e, ok := s.entries[pp]
	if pp == "" || !ok || !e.Mode.IsDir() {
		return nil, notExist("open", p)
	}
	return &snapshotDir{names: s.children[pp]}, nil
}

type snapshotDir struct{ names []string }

func (d *snapshotDir) Next(n int) ([]string, bool, error) {
	if n <= 0 || n > len(d.names) {
		n = len(d.names)
	}
	out := d.names[:n]
	d.names = d.names[n:]
	return out, len(d.names) == 0, nil
}

func (d *snapshotDir) Close() error { return nil }

func (k kubeRemote) Tail(ctx context.Context) claudecode.TailFS { return kubeTail{k: k, ctx: ctx} }

type kubeTail struct {
	k   kubeRemote
	ctx context.Context
}

// OpenTail opens a transcript of the claim's claude/: its entry is what Stat answers, and every read is pinned to it.
func (t kubeTail) OpenTail(p string) (claudecode.TailFile, error) {
	if !path.IsAbs(p) || path.Clean(p) != p || !strings.HasPrefix(p, t.k.claude+"/") {
		return nil, notExist("open", p)
	}
	rel := "claude" + strings.TrimPrefix(p, t.k.claude)
	e, err := t.k.src.HistoryStat(t.ctx, t.k.id, rel)
	if err != nil {
		return nil, err
	}
	return &kubeTailFile{t: t, rel: rel, e: e}, nil
}

// kubeTailFile reads the window the tail asks for in one pinned read and serves the tail's chunks from it.
type kubeTailFile struct {
	t     kubeTail
	rel   string
	e     wsrun.TreeEntry
	off   int64
	cache []byte
}

func (f *kubeTailFile) Stat() (claudecode.TailInfo, error) {
	return claudecode.TailInfo{Size: f.e.Size, Mode: f.e.Mode, UID: f.e.UID, Nlink: f.e.Nlink, MTime: f.e.MTime, Dev: f.e.Dev, Ino: f.e.Ino}, nil
}

func (f *kubeTailFile) ReadAt(p []byte, off int64) (int, error) {
	if off < f.off || off+int64(len(p)) > f.off+int64(len(f.cache)) {
		if off >= f.e.Size {
			return 0, io.EOF
		}
		n := min(max(int64(len(p)), claudecode.MaxTailBytes), f.e.Size-off, wsrun.MaxRead)
		b, err := f.t.k.src.HistoryRead(f.t.ctx, f.t.k.id, f.rel, off, n, &wsrun.FileID{Dev: f.e.Dev, Ino: f.e.Ino})
		if err != nil {
			return 0, err
		}
		f.off, f.cache = off, b
	}
	m := copy(p, f.cache[off-f.off:])
	if m < len(p) {
		return m, io.EOF
	}
	return m, nil
}

func (f *kubeTailFile) Close() error { return nil }
