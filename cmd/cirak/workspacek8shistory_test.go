package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/kubernetes"
	"github.com/nevzatcirak/cirak/internal/workspace/wsrun"
)

// fakeHistory is the provider's three reads of the claim, recorded.
type fakeHistory struct {
	tree    kubernetes.HistoryTree
	treeErr error
	stat    map[string]wsrun.TreeEntry
	stats   []string
	body    string
	reads   []string
	pins    []*wsrun.FileID
	readErr error
}

func (f *fakeHistory) HistoryTree(context.Context, workspace.ID) (kubernetes.HistoryTree, error) {
	return f.tree, f.treeErr
}

func (f *fakeHistory) HistoryStat(_ context.Context, _ workspace.ID, rel string) (wsrun.TreeEntry, error) {
	f.stats = append(f.stats, rel)
	e, ok := f.stat[rel]
	if !ok {
		return wsrun.TreeEntry{}, errors.New("no such entry")
	}
	return e, nil
}

func (f *fakeHistory) HistoryRead(_ context.Context, _ workspace.ID, rel string, off, max int64, pin *wsrun.FileID) ([]byte, error) {
	f.reads, f.pins = append(f.reads, rel+"@"+strconv.FormatInt(off, 10)+"+"+strconv.FormatInt(max, 10)), append(f.pins, pin)
	if f.readErr != nil {
		return nil, f.readErr
	}
	if off >= int64(len(f.body)) {
		return nil, nil
	}
	end := min(off+max, int64(len(f.body)))
	return []byte(f.body[off:end]), nil
}

const (
	khState = "/srv/state"
	khID    = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	khWork  = khState + "/" + khID + "/work"
	khCl    = khState + "/" + khID + "/claude"
)

func entry(path string, mode fs.FileMode, ino uint64) wsrun.TreeEntry {
	return wsrun.TreeEntry{Path: kubernetes.HistoryDir + path, Mode: mode, Dev: 9, Ino: ino, MTime: time.Unix(100, 0), Size: 3, Nlink: 1, UID: 1000}
}

func khTree() kubernetes.HistoryTree {
	return kubernetes.HistoryTree{Complete: true, Entries: []wsrun.TreeEntry{
		entry("/claude", fs.ModeDir|0o755, 1), entry("/claude/projects", fs.ModeDir|0o700, 2), entry("/claude/projects/-work-p", fs.ModeDir|0o700, 3),
		entry("/claude/projects/-work-p/s.jsonl", 0o600, 4), entry("/work", fs.ModeDir|0o755, 5), entry("/work/p", fs.ModeDir|0o755, 6),
		entry("/work/l", fs.ModeSymlink|0o777, 7)}}
}

func names(t *testing.T, fsys claudecode.TreeFS, dir string) []string {
	t.Helper()
	d, err := fsys.OpenDir(dir)
	if err != nil {
		t.Fatalf("open %s: %v", dir, err)
	}
	defer d.Close()
	var out []string
	for {
		n, done, err := d.Next(1)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, n...)
		if done {
			return out
		}
	}
}

// K8S-7b (task #2684): the snapshot of the claim answers under the workspace's own two paths: the claim's claude/ as <state>/<id>/claude and work/ as <state>/<id>/work, every
// directory above them as a plain directory (they are no part of the claim), anything else as absent. The pod's modes, devices and inodes are kept, links stay links.
func TestTheSnapshotOfTheClaimAnswersUnderTheWorkspacesOwnPaths(t *testing.T) {
	f := &fakeHistory{tree: khTree()}
	rem := kubeRemote{src: f, id: khID, work: khWork, claude: khCl}
	fsys, err := rem.Tree(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]uint64{khCl: 1, khCl + "/projects/-work-p/s.jsonl": 4, khWork + "/p": 6, khWork + "/l": 7} {
		if n, err := fsys.Lstat(path); err != nil || n.Ino != want || n.Dev != 9 {
			t.Errorf("%s: %+v %v", path, n, err)
		}
	}
	if n, _ := fsys.Lstat(khWork + "/l"); n.Mode&fs.ModeSymlink == 0 {
		t.Error("the link is not a link")
	}
	for _, up := range []string{"/", "/srv", khState, khState + "/" + khID} {
		if n, err := fsys.Lstat(up); err != nil || !n.Mode.IsDir() || n.Mode&fs.ModeSymlink != 0 {
			t.Errorf("above: %s %+v %v", up, n, err)
		}
	}
	for _, gone := range []string{khCl + "/nope", khWork + "/p/x", khState + "/" + khID + "/home", "/etc", khState + "/ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", "rel", khWork + "/../claude",
		"/sr", khState + "/ws_a", khCl[:len(khCl)-1]} {
		if _, err := fsys.Lstat(gone); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: %v", gone, err)
		}
	}
	if got := strings.Join(names(t, fsys, khCl+"/projects"), ","); got != "-work-p" {
		t.Errorf("projects: %q", got)
	}
	if got := strings.Join(names(t, fsys, khWork), ","); got != "l,p" {
		t.Errorf("work: %q", got)
	}
	for _, bad := range []string{khWork + "/l", khCl + "/projects/-work-p/s.jsonl", khState, "/", khCl + "/nope"} {
		if _, err := fsys.OpenDir(bad); err == nil {
			t.Errorf("opened %s", bad)
		}
	}
}

// A workspace whose pod does not run is stopped (D207: its history is read when it is started); a snapshot cut at its bound, or one that cannot be read, is no answer.
func TestTheSnapshotOfAStoppedOrCutClaimIsNoAnswer(t *testing.T) {
	f := &fakeHistory{treeErr: &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonUnavailable}}
	rem := kubeRemote{src: f, id: khID, work: khWork, claude: khCl}
	if _, err := rem.Tree(context.Background()); !errors.Is(err, claudewire.ErrWorkspaceStopped) {
		t.Errorf("stopped: %v", err)
	}
	for _, other := range []error{errors.New("exec failed"), &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonUnknown}} {
		f.treeErr = other
		if _, err := rem.Tree(context.Background()); err == nil || errors.Is(err, claudewire.ErrWorkspaceStopped) {
			t.Errorf("failed %v: %v", other, err)
		}
	}
	f.treeErr, f.tree = nil, khTree()
	f.tree.Complete = false
	if _, err := rem.Tree(context.Background()); err == nil {
		t.Error("a cut snapshot was read")
	}
}

// The tail opens a transcript of the claim's claude/ only: its entry gives what the tail checks, and every read is one pinned to that entry's device and inode, as much as the tail
// window at once.
func TestTheTailOfAClaimTranscriptIsReadPinnedAndAtOnce(t *testing.T) {
	body := strings.Repeat("x", 100)
	f := &fakeHistory{body: body, stat: map[string]wsrun.TreeEntry{"claude/projects/-work-p/s.jsonl": {Path: kubernetes.HistoryDir + "/claude/projects/-work-p/s.jsonl", Mode: 0o600,
		Dev: 9, Ino: 4, Size: 100, Nlink: 1, UID: 1000, MTime: time.Unix(100, 0)}}}
	tfs := kubeRemote{src: f, id: khID, work: khWork, claude: khCl}.Tail(context.Background())
	tf, err := tfs.OpenTail(khCl + "/projects/-work-p/s.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	info, err := tf.Stat()
	if err != nil || info.Size != 100 || info.Dev != 9 || info.Ino != 4 || info.UID != 1000 || info.Nlink != 1 || !info.Mode.IsRegular() {
		t.Fatalf("%+v %v", info, err)
	}
	p := make([]byte, 10)
	for _, off := range []int64{40, 50, 90} {
		if n, err := tf.ReadAt(p, off); n != 10 || err != nil || string(p) != body[off:off+10] {
			t.Fatalf("at %d: %d %v", off, n, err)
		}
	}
	if n, err := tf.ReadAt(p, 100); n != 0 || err != io.EOF {
		t.Errorf("at the end: %d %v", n, err)
	}
	if len(f.reads) != 1 || f.reads[0] != "claude/projects/-work-p/s.jsonl@40+60" || f.pins[0] == nil || *f.pins[0] != (wsrun.FileID{Dev: 9, Ino: 4}) {
		t.Errorf("reads %q pins %v", f.reads, f.pins)
	}
	if err := tf.Close(); err != nil {
		t.Error(err)
	}
	f.stats = nil
	for _, bad := range []string{khWork + "/p/s.jsonl", khCl, "/etc/passwd", khCl + "/../claude/x", khState + "/ws_bbbbbbbbbbbbbbbbbbbbbbbbbb/claude/projects/x"} {
		if _, err := tfs.OpenTail(bad); err == nil {
			t.Errorf("opened %s", bad)
		}
	}
	if len(f.stats) != 0 {
		t.Errorf("a path outside the claim's claude/ reached the pod: %q", f.stats)
	}
	f.readErr = errors.New("exec failed")
	tf, _ = tfs.OpenTail(khCl + "/projects/-work-p/s.jsonl")
	if _, err := tf.ReadAt(p, 0); err == nil {
		t.Error("a failed read")
	}
}

// The runtime gives a Kubernetes workspace its Remote; a Docker workspace keeps the host's directories.
func TestOnlyAKubernetesWorkspaceIsRemote(t *testing.T) {
	if r := historyRemoteOf(&kubeProvider{}, workspace.ID(khID), khWork, khCl); r == nil {
		t.Error("a kubernetes workspace without a remote")
	}
	if r := historyRemoteOf(nil, workspace.ID(khID), khWork, khCl); r != nil {
		t.Error("another provider's workspace with a remote")
	}
}
