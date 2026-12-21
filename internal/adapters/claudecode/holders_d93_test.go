package claudecode

import (
	"context"
	"errors"
	"reflect"
	"syscall"
	"testing"
)

// D93 item 1 (task #1497): every process the scan counts is named with its comm and the reason it counted, so a concurrent_writer decision can say
// which process tripped it. The comm is the 15-byte /proc/<pid>/comm, cleaned to printable ASCII; environ is never read (ProcFS has no method for it).
func TestHolderHitsNameEachCountedProcessWithItsCommAndReason(t *testing.T) {
	f := newFakeProc(map[int]fakeProcess{
		11: {uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: holderDir, comm: "2.1.333"},
		12: {uid: 1000, exe: "/usr/bin/node", cmdline: []string{"node", "/home/u/.local/lib/claude/cli.js"}, cwd: holderDir, comm: "node"},
		13: {uid: 1000, exeErr: errors.New("permission denied"), comm: "claude"},
		14: {uid: 1000, ownErr: errors.New("permission denied"), comm: "cl\x1baude\n"},
		15: {uid: 1000, exe: "/usr/bin/node", cmdErr: errors.New("permission denied"), cwd: holderDir, comm: "node"},
		16: {uid: 1000, exe: "/usr/bin/vim", cwd: holderDir, comm: "vim"},
	})
	hits, err := scanOf(f).HolderHits(context.Background(), holderDir, nil, OwnRun{})
	if err != nil {
		t.Fatal(err)
	}
	want := []HolderHit{
		{PID: 11, Comm: "2.1.333", Reason: HolderReasonFamilyExe},
		{PID: 12, Comm: "node", Reason: HolderReasonNodeClaude},
		{PID: 13, Comm: "claude", Reason: HolderReasonUnreadable},
		{PID: 14, Comm: "cl?aude", Reason: HolderReasonUnreadable},
		{PID: 15, Comm: "node", Reason: HolderReasonUnreadable},
	}
	if !reflect.DeepEqual(hits, want) {
		t.Errorf("hits %+v\nwant %+v", hits, want)
	}
	// the pid list the console and the start check use is the same set
	pids, err := scanOf(f).HolderPIDs(context.Background(), holderDir, nil)
	if err != nil || !reflect.DeepEqual(pids, []int{11, 12, 13, 14, 15}) {
		t.Errorf("pids %v %v", pids, err)
	}
}

// The comm is cut to the kernel's 15 bytes (a fake or a future /proc could hand more) after the surrounding space is dropped.
func TestHolderHitsCutTheCommToFifteenBytes(t *testing.T) {
	f := newFakeProc(map[int]fakeProcess{21: {uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: holderDir, comm: "  abcdefghijklmnopqrstu\n"}})
	hits, err := scanOf(f).HolderHits(context.Background(), holderDir, nil, OwnRun{})
	if err != nil || len(hits) != 1 || hits[0].Comm != "abcdefghijklmno" {
		t.Errorf("hits %+v %v", hits, err)
	}
	f = newFakeProc(map[int]fakeProcess{21: {uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: holderDir, comm: "abcdefghijklmnop"}})
	if hits, _ := scanOf(f).HolderHits(context.Background(), holderDir, nil, OwnRun{}); len(hits) != 1 || hits[0].Comm != "abcdefghijklmno" {
		t.Errorf("a 16-byte comm: %+v", hits)
	}
}

// A comm that cannot be read leaves the name empty; it never changes whether the process counts (behaviour-neutral).
func TestHolderHitsWithoutAReadableCommStillCount(t *testing.T) {
	f := newFakeProc(map[int]fakeProcess{21: {uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: holderDir, commErr: errors.New("denied")}})
	hits, err := scanOf(f).HolderHits(context.Background(), holderDir, nil, OwnRun{})
	if err != nil || len(hits) != 1 || hits[0].Comm != "" || hits[0].Reason != HolderReasonFamilyExe {
		t.Errorf("hits %+v %v", hits, err)
	}
}

const d93UUID = "0a1b2c3d-0000-4000-8000-0000000000d9"

// The run's own child (pid 100) and its tree: 100 -> 200 -> 300 -> 400. Every descendant below would count by itself (family exe, node claude, D82).
func d93Tree() map[int]fakeProcess {
	fam := "/home/u/.local/share/claude/versions/2.1.333"
	return map[int]fakeProcess{
		100: {uid: 1000, exe: fam, cwd: holderDir, ppid: 50, comm: "claude"},
		200: {uid: 1000, exe: "/usr/local/go/bin/go", cwd: holderDir, ppid: 100, comm: "go"},
		300: {uid: 1000, exeErr: syscall.EACCES, cmdline: []string{"/tmp/go-build1/b001/x.test", "-test.v"}, cwd: holderDir, ppid: 200, comm: "claude"},
		400: {uid: 1000, exe: fam, cmdline: []string{fam, "--version"}, cwd: holderDir, ppid: 300, comm: "2.1.333"},
		401: {uid: 1000, exe: "/usr/bin/node", cmdline: []string{"node", "/home/u/.local/lib/claude/cli.js", "mcp"}, cwd: holderDir, ppid: 100, comm: "node"},
	}
}

func ownRun() OwnRun { return OwnRun{PID: 100, UUID: d93UUID} }

// D93 item 2: a descendant of the run's own claude is not a concurrent writer (the go toolchain, a test binary, a helper claude, a node MCP server).
func TestADescendantOfTheOwnRunIsNotAConcurrentWriter(t *testing.T) {
	f := newFakeProc(d93Tree())
	hits, err := scanOf(f).HolderHits(context.Background(), holderDir, map[int]bool{100: true}, ownRun())
	if err != nil || len(hits) != 0 {
		t.Errorf("descendants counted: %+v %v", hits, err)
	}
	// without the run (the start check, the console) nothing is exempt: the same tree counts as before D93
	hits, err = scanOf(f).HolderHits(context.Background(), holderDir, map[int]bool{100: true}, OwnRun{})
	if err != nil || len(hits) != 3 {
		t.Errorf("without the own run: %+v %v, want the three claude-like descendants", hits, err)
	}
	// the run's uuid alone, or the pid alone, exempts nothing
	for _, o := range []OwnRun{{PID: 100}, {UUID: d93UUID}} {
		if hits, _ := scanOf(f).HolderHits(context.Background(), holderDir, map[int]bool{100: true}, o); len(hits) != 3 {
			t.Errorf("%+v exempted: %+v", o, hits)
		}
	}
}

// A descendant whose command line names the session (namesSession, D74) is a writer of it.
func TestADescendantThatResumesTheSessionIsAConcurrentWriter(t *testing.T) {
	fam := "/home/u/.local/share/claude/versions/2.1.333"
	for name, args := range map[string][]string{
		"--resume <uuid>":     {fam, "--resume", d93UUID},
		"-r <uuid>":           {fam, "-p", "-r", d93UUID},
		"--resume=<uuid>":     {fam, "--resume=" + d93UUID},
		"--session-id <uuid>": {fam, "--session-id", d93UUID},
		"node --resume":       {"node", "/home/u/.local/lib/claude/cli.js", "--resume", d93UUID},
	} {
		procs := d93Tree()
		exe := fam
		if args[0] == "node" {
			exe = "/usr/bin/node"
		}
		procs[500] = fakeProcess{uid: 1000, exe: exe, cmdline: args, cwd: holderDir, ppid: 300, comm: "claude"}
		hits, err := scanOf(newFakeProc(procs)).HolderHits(context.Background(), holderDir, map[int]bool{100: true}, ownRun())
		if err != nil || len(hits) != 1 || hits[0].PID != 500 {
			t.Errorf("%s: %+v %v", name, hits, err)
		}
	}
	// another session's uuid does not name this one
	procs := d93Tree()
	procs[500] = fakeProcess{uid: 1000, exe: fam, cmdline: []string{fam, "--resume", "0a1b2c3d-0000-4000-8000-000000000000"}, cwd: holderDir, ppid: 100, comm: "claude"}
	if hits, _ := scanOf(newFakeProc(procs)).HolderHits(context.Background(), holderDir, map[int]bool{100: true}, ownRun()); len(hits) != 0 {
		t.Errorf("another uuid: %+v", hits)
	}
}

// What the scan cannot establish is never exempt: a descendant whose command line cannot be read, a chain broken by an unreadable or vanished
// parent, a cycle, and a chain longer than the walk's bound all count.
func TestTheDescendantExceptionFailsClosed(t *testing.T) {
	fam := "/home/u/.local/share/claude/versions/2.1.333"
	cases := map[string]func(map[int]fakeProcess){
		"descendant command line unreadable": func(p map[int]fakeProcess) {
			p[500] = fakeProcess{uid: 1000, exe: fam, cmdErr: syscall.EACCES, cwd: holderDir, ppid: 100, comm: "claude"}
		},
		"parent unreadable": func(p map[int]fakeProcess) {
			p[500] = fakeProcess{uid: 1000, exe: fam, cmdline: []string{fam}, cwd: holderDir, ppid: 300, comm: "claude"}
			q := p[300]
			q.ppidErr = syscall.EACCES
			p[300] = q
		},
		"parent vanished": func(p map[int]fakeProcess) {
			p[500] = fakeProcess{uid: 1000, exe: fam, cmdline: []string{fam}, cwd: holderDir, ppid: 999, comm: "claude"}
		},
		"own ppid unreadable": func(p map[int]fakeProcess) {
			p[500] = fakeProcess{uid: 1000, exe: fam, cmdline: []string{fam}, cwd: holderDir, ppidErr: syscall.EACCES, comm: "claude"}
		},
		"cycle": func(p map[int]fakeProcess) {
			p[500] = fakeProcess{uid: 1000, exe: fam, cmdline: []string{fam}, cwd: holderDir, ppid: 501, comm: "claude"}
			p[501] = fakeProcess{uid: 1000, exe: "/bin/sh", cwd: "/", ppid: 500, comm: "sh"}
		},
		"past the walk bound": func(p map[int]fakeProcess) {
			prev := 100
			for i := 0; i < MaxDescentDepth; i++ {
				p[1000+i] = fakeProcess{uid: 1000, exe: "/bin/sh", cwd: "/", ppid: prev, comm: "sh"}
				prev = 1000 + i
			}
			p[500] = fakeProcess{uid: 1000, exe: fam, cmdline: []string{fam}, cwd: holderDir, ppid: prev, comm: "claude"}
		},
	}
	for name, mod := range cases {
		procs := d93Tree()
		mod(procs)
		hits, err := scanOf(newFakeProc(procs)).HolderHits(context.Background(), holderDir, map[int]bool{100: true}, ownRun())
		counted := false
		for _, h := range hits {
			counted = counted || h.PID == 500
		}
		if err != nil || !counted {
			t.Errorf("%s: %+v %v, want pid 500 to count", name, hits, err)
		}
	}
	// exactly MaxDescentDepth parents up is still a descendant (MaxDescentDepth-1 processes between it and the run's child)
	procs := d93Tree()
	prev := 100
	for i := 0; i < MaxDescentDepth-1; i++ {
		procs[1000+i] = fakeProcess{uid: 1000, exe: "/bin/sh", cwd: "/", ppid: prev, comm: "sh"}
		prev = 1000 + i
	}
	procs[500] = fakeProcess{uid: 1000, exe: fam, cmdline: []string{fam}, cwd: holderDir, ppid: prev, comm: "claude"}
	if hits, _ := scanOf(newFakeProc(procs)).HolderHits(context.Background(), holderDir, map[int]bool{100: true}, ownRun()); len(hits) != 0 {
		t.Errorf("a descendant at the bound counted: %+v", hits)
	}
}

// A second claude that is not a descendant still counts, whatever it runs (D82 unchanged), and so does a descendant of another of the Bridge's runs.
func TestANonDescendantSecondClaudeStillCounts(t *testing.T) {
	fam := "/home/u/.local/share/claude/versions/2.1.333"
	procs := d93Tree()
	procs[600] = fakeProcess{uid: 1000, exe: fam, cmdline: []string{fam}, cwd: holderDir, ppid: 1, comm: "claude"}                // a terminal claude
	procs[601] = fakeProcess{uid: 1000, exeErr: syscall.EACCES, cmdErr: syscall.EACCES, cwd: holderDir, ppid: 1, comm: "claude"}  // D82 unreadable
	procs[700] = fakeProcess{uid: 1000, exe: fam, cwd: "/srv/w/wb", ppid: 1, comm: "claude"}                                      // another run of the Bridge (own)
	procs[701] = fakeProcess{uid: 1000, exe: fam, cmdline: []string{fam, "--version"}, cwd: holderDir, ppid: 700, comm: "claude"} // its descendant
	hits, err := scanOf(newFakeProc(procs)).HolderHits(context.Background(), holderDir, map[int]bool{100: true, 700: true}, ownRun())
	var pids []int
	for _, h := range hits {
		pids = append(pids, h.PID)
	}
	if err != nil || !reflect.DeepEqual(pids, []int{600, 601, 701}) {
		t.Errorf("hits %v %v, want 600 601 701", pids, err)
	}
}

// D93 item 3: a family may be one file (a binary that sits in a general bin directory, or the command path a node shebang puts in argv): it matches
// that exact path, never a look-alike and never a sibling.
func TestAOneFileFamilyMatchesOnlyThatFile(t *testing.T) {
	fam := []string{"/usr/local/bin/claude"}
	f := newFakeProc(map[int]fakeProcess{
		1: {uid: 1000, exe: "/usr/local/bin/claude", cwd: holderDir, comm: "claude"},
		2: {uid: 1000, exe: "/usr/local/bin/claude (deleted)", cwd: holderDir, comm: "claude"},
		3: {uid: 1000, exe: "/usr/bin/node", cmdline: []string{"node", "/usr/local/bin/claude", "-p"}, cwd: holderDir, comm: "node"},
		4: {uid: 1000, exe: "/usr/local/bin/go", cwd: holderDir, comm: "go"},
		5: {uid: 1000, exe: "/usr/local/bin/claude2", cwd: holderDir, comm: "claude2"},
		6: {uid: 1000, exe: "/usr/bin/node", cmdline: []string{"node", "/usr/local/bin/claudex"}, cwd: holderDir, comm: "node"},
	})
	s := HolderScan{FS: f, UID: 1000, Families: fam}
	pids, err := s.HolderPIDs(context.Background(), holderDir, nil)
	if err != nil || !reflect.DeepEqual(pids, []int{1, 2, 3}) {
		t.Errorf("pids %v %v, want 1 2 3", pids, err)
	}
}
