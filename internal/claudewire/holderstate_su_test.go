package claudewire

import (
	"context"
	"os"
	"reflect"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// D74: OpenSingleUser wires the session-id single-writer scan for the console's attach question, over the Proc seam (here a fake /proc), for the
// service uid and the directories of the claude command. Without those directories the scan cannot match anything, and the answer is "unknown".

type suProc struct{ procs map[int]suProcess }

type suProcess struct {
	uid  uint32
	exe  string
	args []string
}

func (p suProc) PIDs() ([]int, error) {
	var out []int
	for pid := range p.procs {
		out = append(out, pid)
	}
	return out, nil
}
func (p suProc) get(pid int) (suProcess, error) {
	e, ok := p.procs[pid]
	if !ok {
		return e, os.ErrNotExist
	}
	return e, nil
}
func (p suProc) Owner(pid int) (uint32, error)     { e, err := p.get(pid); return e.uid, err }
func (p suProc) Exe(pid int) (string, error)       { e, err := p.get(pid); return e.exe, err }
func (p suProc) Comm(pid int) (string, error)      { _, err := p.get(pid); return "claude", err }
func (p suProc) Cwd(int) (string, error)           { return "/", nil }
func (p suProc) Cmdline(pid int) ([]string, error) { e, err := p.get(pid); return e.args, err }
func (p suProc) PPid(pid int) (int, error)         { _, err := p.get(pid); return 1, err }

var _ claudecode.ProcFS = suProc{}

func openSU(t *testing.T, proc claudecode.ProcFS, dirs []string) *Harness {
	t.Helper()
	root := t.TempDir()
	h, err := OpenSingleUser(SingleUserConfig{Command: wrapper, Versions: "2.1.322", HistoryDir: private(t), LockDir: private(t), Home: t.TempDir(),
		Roots: []string{root}, ServiceUID: uint32(os.Geteuid()), FS: wrapperFS{}, Spawner: &spawner{}, CommandDirs: dirs, Proc: proc})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h
}

func TestSingleUserHarnessScansBySessionID(t *testing.T) {
	uid := uint32(os.Geteuid())
	proc := suProc{procs: map[int]suProcess{
		4242: {uid: uid, exe: "/usr/local/libexec/claude", args: []string{"claude", "--resume", uuid1}},
		4343: {uid: uid + 1, exe: "/usr/local/libexec/claude", args: []string{"claude", "--resume", uuid1}},
	}}
	h := openSU(t, proc, []string{"/usr/local/libexec"})
	if w, pids := h.HolderState(context.Background(), uuid1, "/srv/x"); w != "found" || !reflect.DeepEqual(pids, []int{4242}) {
		t.Fatalf("a holder of the service uid: %q %v, want found [4242]", w, pids)
	}
	if w, pids := h.HolderState(context.Background(), "00000000-0000-4000-8000-000000000002", "/srv/x"); w != "none" || pids != nil {
		t.Fatalf("another session: %q %v, want none", w, pids)
	}
	if w, _ := openSU(t, proc, nil).HolderState(context.Background(), uuid1, "/srv/x"); w != "unknown" {
		t.Fatalf("no command directory: %q, want unknown", w)
	}
}
