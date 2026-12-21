package claudecode

import (
	"context"
	"errors"
	"io/fs"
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
	comm    string // /proc/<pid>/comm
	commErr error
	ppid    int // /proc/<pid>/stat (D93 item 2)
	ppidErr error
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

func (f *fakeProc) Comm(pid int) (string, error) {
	f.calls = append(f.calls, "comm")
	return f.procs[pid].comm, f.procs[pid].commErr
}

func (f *fakeProc) PPid(pid int) (int, error) {
	f.calls = append(f.calls, "ppid")
	p, ok := f.procs[pid]
	if !ok {
		return 0, fs.ErrNotExist
	}
	return p.ppid, p.ppidErr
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

// Review #1073 P3-3: the kernel spells a replaced binary "<path> (deleted)". For a family binary the directory test already matches it; for the node
// launcher the suffix would hide the name, so a claude run by a node that an update replaced underneath it was invisible to the scan.
func TestHolderScanSeesANodeLauncherWhoseBinaryWasReplaced(t *testing.T) {
	f := newFakeProc(map[int]fakeProcess{
		1: {uid: 1000, exe: "/usr/bin/node (deleted)", cwd: holderDir, cmdline: []string{"node", "/home/u/.local/lib/claude/cli.js"}},
		2: {uid: 1000, exe: "/usr/bin/node (deleted)", cwd: holderDir, cmdline: []string{"node", "/srv/app/server.js"}}, // another program
	})
	if n, err := scanOf(f).Holders(context.Background(), holderDir, nil); err != nil || n != 1 {
		t.Fatalf("holders=%d err=%v, want the replaced node running the claude entry point", n, err)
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
	g := newFakeProc(map[int]fakeProcess{1: {uid: 1000, exe: "/usr/bin/node", cwd: holderDir, cmdErr: syscall.EACCES, comm: "node"}})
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

// An unreadable candidate is classified by its comm (D82); a process that vanished mid-scan is not a holder; an unreadable owner still counts.
func TestHolderScanCountsAnUnreadableCandidateAndIgnoresAVanishedOne(t *testing.T) {
	gone := fs.ErrNotExist
	for name, tc := range map[string]struct {
		p    fakeProcess
		want int
	}{
		"exe unreadable, comm claude": {fakeProcess{uid: 1000, exeErr: syscall.EACCES, cwd: holderDir, comm: "claude"}, 1},
		"cwd unreadable, comm claude": {fakeProcess{uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwdErr: syscall.EACCES, comm: "claude"}, 1},
		"owner unreadable":            {fakeProcess{ownErr: syscall.EACCES, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: holderDir}, 1},
		"exe vanished":                {fakeProcess{uid: 1000, exeErr: gone}, 0},
		"cwd vanished":                {fakeProcess{uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwdErr: gone}, 0},
		"owner vanished":              {fakeProcess{ownErr: gone}, 0},
	} {
		f := newFakeProc(map[int]fakeProcess{7: tc.p})
		n, err := scanOf(f).Holders(context.Background(), holderDir, nil)
		if err != nil || n != tc.want {
			t.Errorf("%s: holders=%d err=%v, want %d", name, n, err, tc.want)
		}
	}
}

// D82: the systemd user helper "(sd-pam)" is non-dumpable, so its exe is unreadable even to the same uid; comm classifies it.
func TestHolderScanClassifiesAnUnreadableCandidateByComm(t *testing.T) {
	gone := fs.ErrNotExist
	for name, tc := range map[string]struct {
		p    fakeProcess
		want int
	}{
		"(sd-pam), EACCES exe":                  {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "(sd-pam)"}, 0},
		"bash, EACCES exe":                      {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "bash"}, 0},
		"systemd, EPERM exe":                    {fakeProcess{uid: 1000, exeErr: syscall.EPERM, comm: "systemd"}, 0},
		"claude, EACCES exe":                    {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "claude"}, 1},
		"node, EACCES exe":                      {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "node"}, 1},
		"version-shaped, EACCES exe":            {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "2.1.340"}, 1},
		"version-shaped, three parts":           {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "10.20.30.4"}, 1},
		"comm with a trailing newline":          {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "claude\n"}, 1},
		"nodejs is not node":                    {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "nodejs"}, 0},
		"claude-helper is not claude":           {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "claude-helper"}, 0},
		"Claude (case) is not claude":           {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "Claude"}, 0},
		"digits only is not version-shaped":     {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "2340"}, 0},
		"a name with a version-like suffix":     {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "x2.1.340"}, 0},
		"a version-like prefix":                 {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "2.1.340x"}, 0},
		"a trailing dot":                        {fakeProcess{uid: 1000, exeErr: syscall.EACCES, comm: "2.1."}, 0},
		"EACCES exe and EACCES comm":            {fakeProcess{uid: 1000, exeErr: syscall.EACCES, commErr: syscall.EACCES}, 1},
		"EACCES exe, vanished at comm":          {fakeProcess{uid: 1000, exeErr: syscall.EACCES, commErr: gone}, 0},
		"EACCES cwd, comm (sd-pam)":             {fakeProcess{uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwdErr: syscall.EACCES, comm: "(sd-pam)"}, 0},
		"EACCES cwd, comm unreadable":           {fakeProcess{uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwdErr: syscall.EACCES, commErr: syscall.EACCES}, 1},
		"node, unreadable command line, bash":   {fakeProcess{uid: 1000, exe: "/usr/bin/node", cwd: holderDir, cmdErr: syscall.EACCES, comm: "bash"}, 0},
		"node, unreadable command line, gone":   {fakeProcess{uid: 1000, exe: "/usr/bin/node", cwd: holderDir, cmdErr: gone}, 0},
		"readable claude, related cwd":          {fakeProcess{uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: holderDir, comm: "(sd-pam)"}, 1},
		"readable claude, unrelated cwd":        {fakeProcess{uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: "/srv/w/wb", comm: "claude"}, 0},
		"unreadable owner counts whatever comm": {fakeProcess{ownErr: syscall.EACCES, comm: "(sd-pam)"}, 1},
	} {
		f := newFakeProc(map[int]fakeProcess{7: tc.p})
		n, err := scanOf(f).Holders(context.Background(), holderDir, nil)
		if err != nil || n != tc.want {
			t.Errorf("%s: holders=%d err=%v, want %d", name, n, err, tc.want)
		}
	}
	// comm is read for a candidate that could not be read otherwise and, since D93 item 1 (the diagnostic names each counted process), for a
	// process that counts; never for a readable process that does not count
	f := newFakeProc(map[int]fakeProcess{1: claudeAt(holderDir), 2: {uid: 1000, exe: "/usr/bin/vim", cwd: holderDir}, 3: {uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: "/elsewhere"}})
	if _, err := scanOf(f).Holders(context.Background(), holderDir, nil); err != nil {
		t.Fatal(err)
	}
	comms := 0
	for _, c := range f.calls {
		if c == "comm" {
			comms++
		}
	}
	if comms != 1 {
		t.Fatalf("comm was read %d times, want once (for the one process that counts)", comms)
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
