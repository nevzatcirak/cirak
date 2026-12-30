package claudewire

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// K8S-7b (task #2684, D207): a workspace whose directories are not on the Bridge's host (Kubernetes: they are in its claim) is read through its Remote: the discovery walks the
// Remote's snapshot under the workspace's own two paths, the tail opens the transcript through the Remote's reader, and nothing of the host's tree is read for it. A workspace
// whose pod does not run contributes nothing, starts nothing and is reported as stopped: its history is read when it is started.

// podRemote is a Remote over a directory that stands for the claim: the workspace's paths `<state>/<id>/{work,claude}` are served from `<pod>/{work,claude}`, and `<state>/<id>`
// itself from `<pod>`.
type podRemote struct {
	host, pod string
	stopped   bool
	fail      error
	trees     int
	opens     []string
}

func (p *podRemote) mapPath(path string) string {
	if path == p.host || strings.HasPrefix(path, p.host+"/") {
		return p.pod + strings.TrimPrefix(path, p.host)
	}
	return path
}

type mappedTree struct{ p *podRemote }

func (m mappedTree) Lstat(path string) (claudecode.NodeInfo, error) {
	return claudecode.OSTree{}.Lstat(m.p.mapPath(path))
}
func (m mappedTree) OpenDir(path string) (claudecode.DirReader, error) {
	return claudecode.OSTree{}.OpenDir(m.p.mapPath(path))
}

func (p *podRemote) Tree(context.Context) (claudecode.TreeFS, error) {
	p.trees++
	switch {
	case p.stopped:
		return nil, ErrWorkspaceStopped
	case p.fail != nil:
		return nil, p.fail
	}
	return mappedTree{p}, nil
}

type mappedTail struct{ p *podRemote }

func (m mappedTail) OpenTail(path string) (claudecode.TailFile, error) {
	m.p.opens = append(m.p.opens, path)
	if m.p.stopped {
		return nil, ErrWorkspaceStopped
	}
	return OSTail{}.OpenTail(m.p.mapPath(path))
}

func (p *podRemote) Tail(context.Context) claudecode.TailFS { return mappedTail{p} }

// remoteWS registers a remote workspace: nothing is made under the host's state directory, the session's transcript is written in the pod's directory.
func (r *wsRig) remoteWS(id, proj, uuid string) (*podRemote, string, string) {
	r.t.Helper()
	pod := filepath.Join(r.base, "pods", id)
	rem := &podRemote{host: filepath.Join(r.state, id), pod: pod}
	work, claude := filepath.Join(r.state, id, "work"), filepath.Join(r.state, id, "claude")
	if err := os.MkdirAll(filepath.Join(pod, "work", proj), 0o755); err != nil {
		r.t.Fatal(err)
	}
	nd := mkPrivate(r.t, filepath.Join(pod, "claude", "projects", ctrName(filepath.Join(work, proj))))
	if err := os.WriteFile(filepath.Join(nd, uuid+".jsonl"), []byte(`{"type":"user","message":{"role":"user","content":"hi"}}`+"\n"), 0o600); err != nil {
		r.t.Fatal(err)
	}
	r.dirs = append(r.dirs, WorkspaceDir{ID: id, Work: work, Claude: claude, Remote: rem})
	return rem, filepath.Join(work, proj), filepath.Join(claude, "projects", ctrName(filepath.Join(work, proj)), uuid+".jsonl")
}

func TestASessionOfARemoteWorkspaceIsAdmittedFromItsRemoteAndItsTailReadThere(t *testing.T) {
	r := newWSRig(t)
	r.h.uid = uint32(os.Getuid()) + 1 // the pod's files are another user's: a workspace's tail takes any owner
	rem, proj, tr := r.remoteWS(wsA, "proj", wsU1)
	if _, err := os.Lstat(filepath.Join(r.state, wsA)); !os.IsNotExist(err) {
		t.Fatal("the rig made the workspace's directory on the host")
	}
	ctx := context.Background()
	list, err := r.h.ListByRoot(ctx)
	if err != nil || len(list) != 1 || list[0].Root != proj || list[0].Admitted == nil || list[0].Admitted.Transcript != tr {
		t.Fatalf("listing %+v %v", list, err)
	}
	s, err := r.h.AdmitByRoot(ctx, "claudecode:"+wsU1)
	if err != nil || s.Admitted.Transcript != tr {
		t.Fatalf("admit %+v %v", s, err)
	}
	if a, err := r.h.resolveAll(ctx, wsU1); err != nil || a.Dir != proj {
		t.Fatalf("resolve %+v %v", a, err)
	}
	tl, err := r.h.NativeTail(ctx, *s.Admitted, time.Now())
	if err != nil || len(rem.opens) != 1 || rem.opens[0] != tr {
		t.Fatalf("the tail: %+v %v %q", tl, err, rem.opens)
	}
	if len(r.h.WorkspaceProblems()) != 0 {
		t.Errorf("problems %v", r.h.WorkspaceProblems())
	}
	// the removal of a session works on the host's files: a remote workspace's session has none there, and nothing of the pod's is touched
	if err := r.h.CheckRemoval(*s.Admitted); err == nil {
		t.Error("the removal of a remote session was not refused")
	}
	if _, err := r.h.RemoveSession(*s.Admitted, func(string) { t.Error("an unlink") }); err == nil {
		t.Error("a remote session was removed")
	}
	if _, err := os.Stat(rem.mapPath(tr)); err != nil {
		t.Errorf("the pod's transcript: %v", err)
	}
}

func TestAStoppedRemoteWorkspaceGivesNothingStartsNothingAndIsReportedStopped(t *testing.T) {
	r := newWSRig(t)
	_, claude, proj := r.ws(wsB, "proj") // a workspace on the host goes on
	r.transcript(claude, proj, wsU2)
	rem, _, _ := r.remoteWS(wsA, "proj", wsU1)
	ctx := context.Background()
	s, err := r.h.AdmitByRoot(ctx, "claudecode:"+wsU1)
	if err != nil {
		t.Fatal(err)
	}
	rem.stopped = true
	list, err := r.h.ListByRoot(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "claudecode:"+wsU2 {
		t.Fatalf("listing with a stopped workspace: %+v %v", list, err)
	}
	if p := r.h.WorkspaceProblems(); p[wsA] != wsReasonStopped || len(p) != 1 {
		t.Errorf("problems %v", p)
	}
	if _, err := r.h.NativeTail(ctx, *s.Admitted, time.Now()); err == nil {
		t.Error("the tail of a stopped workspace's session")
	}
	if _, err := r.h.resolveAll(ctx, wsU1); err == nil {
		t.Error("a stopped workspace's session resolved")
	}
	rem.stopped, rem.fail = false, errors.New("exec failed")
	if _, err := r.h.ListByRoot(ctx); err != nil {
		t.Fatal(err)
	}
	if p := r.h.WorkspaceProblems(); p[wsA] != wsReasonUnreadable {
		t.Errorf("an unreadable remote: %v", p)
	}
}

// The remote is the only way to a remote workspace's tree: the host's files at the workspace's paths are never read for it, even when something put them there.
func TestARemoteWorkspaceNeverReadsTheHostsFilesAtItsPaths(t *testing.T) {
	r := newWSRig(t)
	r.remoteWS(wsA, "proj", wsU1)
	planted := filepath.Join(r.state, wsA, "claude", "projects", ctrName(filepath.Join(r.state, wsA, "work", "other")))
	mkPrivate(t, planted)
	if err := os.MkdirAll(filepath.Join(r.state, wsA, "work", "other"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(planted, wsU2+".jsonl"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := r.h.ListByRoot(context.Background())
	if err != nil || len(list) != 1 || list[0].ID != "claudecode:"+wsU1 {
		t.Fatalf("listing %+v %v", list, err)
	}
}
