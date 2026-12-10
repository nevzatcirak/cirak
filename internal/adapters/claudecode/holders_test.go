package claudecode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// ADR-035 slice S3 (D61 Q4): the single-writer process scan, behind a fake /proc. Nothing here reads a real process.

var holderFamilies = []string{"/home/u/.local/share/claude/versions", "/home/u/.local/lib/claude"}

const holderDir = "/srv/w/wa/repo"

type fakeProcess struct {
	uid     uint32
	exe     string
	exeErr  error
	cwd     string
	cwdErr  error
	cmdline []string
	cmdErr  error
	ownErr  error
}

type fakeProc struct {
	procs  map[int]fakeProcess
	order  []int
	pidErr error
	calls  []string
}

func newFakeProc(procs map[int]fakeProcess) *fakeProc {
	f := &fakeProc{procs: procs}
	for pid := range procs {
		f.order = append(f.order, pid)
	}
	return f
}

func (f *fakeProc) PIDs() ([]int, error) { return f.order, f.pidErr }
func (f *fakeProc) Owner(pid int) (uint32, error) {
	f.calls = append(f.calls, "owner")
	return f.procs[pid].uid, f.procs[pid].ownErr
}
func (f *fakeProc) Exe(pid int) (string, error) {
	f.calls = append(f.calls, "exe")
	return f.procs[pid].exe, f.procs[pid].exeErr
}
func (f *fakeProc) Cwd(pid int) (string, error) {
	f.calls = append(f.calls, "cwd")
	return f.procs[pid].cwd, f.procs[pid].cwdErr
}
func (f *fakeProc) Cmdline(pid int) ([]string, error) {
	f.calls = append(f.calls, "cmdline")
	return f.procs[pid].cmdline, f.procs[pid].cmdErr
}

func scanOf(f *fakeProc) HolderScan {
	return HolderScan{FS: f, UID: 1000, Families: holderFamilies, Now: time.Now}
}

func claudeAt(cwd string) fakeProcess {
	return fakeProcess{uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: cwd}
}

func TestHolderScanFindsAnInteractiveClaudeByItsDirectory(t *testing.T) {
	for name, tc := range map[string]struct {
		cwd    string
		holder bool
	}{
		"the session directory":          {holderDir, true},
		"below the session directory":    {holderDir + "/sub/deeper", true},
		"the worker root (an ancestor)":  {"/srv/w/wa", true},
		"the lifecycle root (ancestor)":  {"/srv/w", true},
		"the filesystem root (ancestor)": {"/", true},
		"a sibling directory":            {"/srv/w/wa/other", false},
		"a string-prefix look-alike":     {"/srv/w/wa/repo2", false},
		"another worker":                 {"/srv/w/wb", false},
		"an unrelated directory":         {"/home/u", false},
	} {
		f := newFakeProc(map[int]fakeProcess{10: claudeAt(tc.cwd)})
		n, err := scanOf(f).Holders(context.Background(), holderDir, nil)
		if err != nil || (n == 1) != tc.holder || n > 1 {
			t.Errorf("%s: holders=%d err=%v, want holder=%v", name, n, err, tc.holder)
		}
	}
}

func TestHolderScanMatchesEveryInstalledVersionNotOnlyThePin(t *testing.T) {
	f := newFakeProc(map[int]fakeProcess{
		1: {uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: holderDir}, // the pin
		2: {uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.339", cwd: holderDir}, // another installed version
		3: {uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.340 (deleted)", cwd: holderDir},
		4: {uid: 1000, exe: "/usr/bin/vim", cwd: holderDir},                       // not claude
		5: {uid: 1000, exe: "/tmp/claude", cwd: holderDir},                        // a binary named claude outside every installed family
		6: {uid: 1000, exe: "/home/u/.local/share/claude-evil/x", cwd: holderDir}, // a prefix look-alike of a family
	})
	n, err := scanOf(f).Holders(context.Background(), holderDir, nil)
	if err != nil || n != 3 {
		t.Fatalf("holders=%d err=%v, want the pin, the other version and the deleted one", n, err)
	}
}

func TestHolderScanMatchesTheNodeLauncherByItsEntryPoint(t *testing.T) {
	f := newFakeProc(map[int]fakeProcess{
		1: {uid: 1000, exe: "/usr/bin/node", cwd: holderDir, cmdline: []string{"node", "/home/u/.local/lib/claude/cli.js", "--resume"}},
		2: {uid: 1000, exe: "/usr/bin/node", cwd: holderDir, cmdline: []string{"node", "/srv/app/server.js"}},                 // another node program
		3: {uid: 1000, exe: "/usr/bin/node", cwd: "/srv/w/wb", cmdline: []string{"node", "/home/u/.local/lib/claude/cli.js"}}, // claude elsewhere
	})
	n, err := scanOf(f).Holders(context.Background(), holderDir, nil)
	if err != nil || n != 1 {
		t.Fatalf("holders=%d err=%v, want only the claude entry point in the directory", n, err)
	}
	// a node process whose command line cannot be read might be claude: it counts when its directory is related
	g := newFakeProc(map[int]fakeProcess{1: {uid: 1000, exe: "/usr/bin/node", cwd: holderDir, cmdErr: syscall.EACCES}})
	if n, err := scanOf(g).Holders(context.Background(), holderDir, nil); err != nil || n != 1 {
		t.Fatalf("an unreadable node command line: holders=%d err=%v", n, err)
	}
	// and the command line is read only for a node process
	h := newFakeProc(map[int]fakeProcess{1: claudeAt(holderDir), 2: {uid: 1000, exe: "/usr/bin/vim", cwd: holderDir}})
	if _, err := scanOf(h).Holders(context.Background(), holderDir, nil); err != nil {
		t.Fatal(err)
	}
	for _, c := range h.calls {
		if c == "cmdline" {
			t.Fatal("a command line was read for a process that is not node")
		}
	}
}

func TestHolderScanSkipsTheBridgesOwnChildrenAndOtherUsers(t *testing.T) {
	f := newFakeProc(map[int]fakeProcess{
		1: claudeAt(holderDir),                                                           // the Bridge's own child
		2: claudeAt(holderDir),                                                           // a holder
		3: {uid: 0, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: holderDir}, // another user's process
	})
	n, err := scanOf(f).Holders(context.Background(), holderDir, map[int]bool{1: true})
	if err != nil || n != 1 {
		t.Fatalf("holders=%d err=%v", n, err)
	}
	for _, c := range f.calls {
		_ = c
	}
}

// An unreadable candidate is "possibly a holder" (fail closed); a process that vanished mid-scan is not.
func TestHolderScanCountsAnUnreadableCandidateAndIgnoresAVanishedOne(t *testing.T) {
	gone := fs.ErrNotExist
	for name, tc := range map[string]struct {
		p    fakeProcess
		want int
	}{
		"exe unreadable":   {fakeProcess{uid: 1000, exeErr: syscall.EACCES, cwd: holderDir}, 1},
		"cwd unreadable":   {fakeProcess{uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwdErr: syscall.EACCES}, 1},
		"owner unreadable": {fakeProcess{ownErr: syscall.EACCES, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: holderDir}, 1},
		"exe vanished":     {fakeProcess{uid: 1000, exeErr: gone}, 0},
		"cwd vanished":     {fakeProcess{uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwdErr: gone}, 0},
		"owner vanished":   {fakeProcess{ownErr: gone}, 0},
	} {
		f := newFakeProc(map[int]fakeProcess{7: tc.p})
		n, err := scanOf(f).Holders(context.Background(), holderDir, nil)
		if err != nil || n != tc.want {
			t.Errorf("%s: holders=%d err=%v, want %d", name, n, err, tc.want)
		}
	}
}

func TestHolderScanRefusesWhenItCannotFinish(t *testing.T) {
	procs := map[int]fakeProcess{}
	for pid := 1; pid <= 6; pid++ {
		procs[pid] = fakeProcess{uid: 1000, exe: "/usr/bin/vim"}
	}
	s := scanOf(newFakeProc(procs))
	s.MaxPIDs = 5
	if _, err := s.Holders(context.Background(), holderDir, nil); !errors.Is(err, ErrScanIncomplete) {
		t.Fatalf("over the pid bound: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := scanOf(newFakeProc(procs)).Holders(ctx, holderDir, nil); !errors.Is(err, ErrScanIncomplete) {
		t.Fatalf("a scan past its time bound: %v", err)
	}
	f := newFakeProc(nil)
	f.pidErr = errors.New("no /proc")
	if _, err := scanOf(f).Holders(context.Background(), holderDir, nil); !errors.Is(err, ErrScanUnavailable) {
		t.Fatalf("no process list: %v", err)
	}
}

// The real /proc reader never opens environ (secrets, ADR-021 A1 2.2): the tree below holds an environ file with a sentinel, and every
// path the reader touches is recorded.
func TestOSProcFSNeverTouchesEnviron(t *testing.T) {
	root := t.TempDir()
	pid := filepath.Join(root, "4242")
	if err := os.MkdirAll(pid, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"environ": "SECRET=sentinel\x00", "cmdline": "node\x00/home/u/.local/lib/claude/cli.js\x00"} {
		if err := os.WriteFile(filepath.Join(pid, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"exe": "/usr/bin/node", "cwd": holderDir} {
		if err := os.Symlink(target, filepath.Join(pid, name)); err != nil {
			t.Fatal(err)
		}
	}
	var touched []string
	p := OSProcFS{Root: root, Seams: &ProcSeams{
		ReadDir:  func(d string) ([]os.DirEntry, error) { touched = append(touched, d); return os.ReadDir(d) },
		Readlink: func(p string) (string, error) { touched = append(touched, p); return os.Readlink(p) },
		ReadFile: func(p string) ([]byte, error) { touched = append(touched, p); return os.ReadFile(p) },
		Stat:     func(p string) (fs.FileInfo, error) { touched = append(touched, p); return os.Stat(p) },
	}}
	pids, err := p.PIDs()
	if err != nil || len(pids) != 1 || pids[0] != 4242 {
		t.Fatalf("pids %v %v", pids, err)
	}
	if exe, err := p.Exe(4242); err != nil || exe != "/usr/bin/node" {
		t.Fatalf("exe %q %v", exe, err)
	}
	if cwd, err := p.Cwd(4242); err != nil || cwd != holderDir {
		t.Fatalf("cwd %q %v", cwd, err)
	}
	if args, err := p.Cmdline(4242); err != nil || len(args) != 2 || args[1] != "/home/u/.local/lib/claude/cli.js" {
		t.Fatalf("cmdline %v %v", args, err)
	}
	if _, err := p.Owner(4242); err != nil {
		t.Fatal(err)
	}
	for _, tp := range touched {
		if strings.HasSuffix(tp, "/environ") || strings.Contains(tp, "environ") {
			t.Fatalf("the reader touched %s", tp)
		}
	}
	// a non-numeric entry is not a process
	if err := os.MkdirAll(filepath.Join(root, "self"), 0o755); err != nil {
		t.Fatal(err)
	}
	if pids, _ := p.PIDs(); len(pids) != 1 {
		t.Fatalf("a non-numeric entry was listed: %v", pids)
	}
}

func TestRelatedDirectoryIsContainmentOrAncestryNotAStringPrefix(t *testing.T) {
	for _, tc := range []struct {
		cwd, d string
		want   bool
	}{
		{"/srv/w/wa/repo", "/srv/w/wa/repo", true}, {"/srv/w/wa/repo/x", "/srv/w/wa/repo", true}, {"/srv/w/wa", "/srv/w/wa/repo", true},
		{"/", "/srv/w/wa/repo", true}, {"/srv/w/wa/repo2", "/srv/w/wa/repo", false}, {"/srv/w/wa/rep", "/srv/w/wa/repo", false},
		{"/srv/w/wa/other", "/srv/w/wa/repo", false}, {"", "/srv/w/wa/repo", false}, {"relative", "/srv/w/wa/repo", false},
	} {
		if got := CwdRelated(tc.cwd, tc.d); got != tc.want {
			t.Errorf("CwdRelated(%q, %q) = %v, want %v", tc.cwd, tc.d, got, tc.want)
		}
	}
}
