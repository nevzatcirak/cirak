package claudecode

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

// D74: the session-id single-writer scan of the single_user mode, behind a fake /proc. Nothing here reads a real process.

const (
	scanUUID = "4e59c1bd-6a3f-4b2e-9c1d-0a1b2c3d4e5f"
	suClaude = "/home/u/.local/share/claude/versions/2.1.339"
)

func suScan(f *fakeProc) SessionScan {
	return SessionScan{FS: f, UID: 1000, Families: holderFamilies}
}

func resumes(pid int, args ...string) fakeProcess {
	return fakeProcess{uid: 1000, exe: suClaude, cwd: "/home/u/src/" + fmt.Sprint(pid), cmdline: append([]string{"claude"}, args...)}
}

func TestSessionScanNamesTheHoldersOfThisSessionOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		procs map[int]fakeProcess
		want  []int
	}{
		"no holder": {map[int]fakeProcess{
			10: resumes(10),                                                     // an interactive claude of another session (no id)
			11: resumes(11, "--resume", "00000000-0000-4000-8000-000000000001"), // another session
			12: {uid: 1000, exe: "/usr/bin/vim", cmdline: []string{"vim", scanUUID}},
		}, nil},
		"one holder (--resume <uuid>)":  {map[int]fakeProcess{20: resumes(20, "--resume", scanUUID), 21: resumes(21)}, []int{20}},
		"one holder (--resume=<uuid>)":  {map[int]fakeProcess{22: resumes(22, "--resume="+scanUUID)}, []int{22}},
		"one holder (-r <uuid>)":        {map[int]fakeProcess{23: resumes(23, "-r", scanUUID)}, []int{23}},
		"one holder (--session-id=)":    {map[int]fakeProcess{24: resumes(24, "--session-id="+scanUUID)}, []int{24}},
		"a replaced binary still holds": {map[int]fakeProcess{25: {uid: 1000, exe: suClaude + " (deleted)", cmdline: []string{"claude", "--resume", scanUUID}}}, []int{25}},
		"a node launcher holds": {map[int]fakeProcess{26: {uid: 1000, exe: "/usr/bin/node",
			cmdline: []string{"node", "/home/u/.local/lib/claude/cli.js", "--resume", scanUUID}}}, []int{26}},
		"several holders, sorted": {map[int]fakeProcess{
			40: resumes(40, "--resume", scanUUID), 31: resumes(31, "--resume="+scanUUID), 35: resumes(35, "-r", scanUUID), 36: resumes(36),
		}, []int{31, 35, 40}},
		"other-uid processes are ignored": {map[int]fakeProcess{
			50: {uid: 1001, exe: suClaude, cmdline: []string{"claude", "--resume", scanUUID}},
			51: {uid: 0, exe: suClaude, cmdline: []string{"claude", "--resume", scanUUID}},
		}, nil},
	} {
		f := newFakeProc(tc.procs)
		got, err := suScan(f).Holders(context.Background(), scanUUID, nil)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: pids=%v err=%v, want %v", name, got, err, tc.want)
		}
	}
}

// Another uid's process is never read past its owner: no exe, no command line.
func TestSessionScanReadsNothingOfAnotherUsersProcess(t *testing.T) {
	f := newFakeProc(map[int]fakeProcess{7: {uid: 1001, exe: suClaude, cmdline: []string{"claude", "--resume", scanUUID}}})
	if _, err := suScan(f).Holders(context.Background(), scanUUID, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.calls, []string{"owner"}) {
		t.Fatalf("calls %v, want the owner only", f.calls)
	}
	// and the command line of a non-claude process of the same uid is never read either
	f = newFakeProc(map[int]fakeProcess{8: {uid: 1000, exe: "/usr/bin/vim", cmdline: []string{"vim", scanUUID}}})
	if _, err := suScan(f).Holders(context.Background(), scanUUID, nil); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.calls, []string{"owner", "exe"}) {
		t.Fatalf("calls %v, want owner and exe only", f.calls)
	}
}

// The match is one whole command-line element: a prefix, a suffix, a case variant or the uuid inside another element does not hold the session.
func TestSessionScanNeedsTheWholeSessionID(t *testing.T) {
	for name, arg := range map[string]string{
		"a prefix of the uuid":       scanUUID[:35],
		"the uuid with a suffix":     scanUUID + "0",
		"the uuid as a prefix":       scanUUID + "-copy",
		"a case variant":             strings.ToUpper(scanUUID),
		"inside a path":              "/home/u/.claude/projects/x/" + scanUUID + ".jsonl",
		"inside another flag":        "--fork=" + scanUUID,
		"a resume flag with a tail":  "--resume=" + scanUUID + "x",
		"an empty element":           "",
		"the uuid with a NUL inside": scanUUID[:8] + "\x00" + scanUUID[9:],
	} {
		f := newFakeProc(map[int]fakeProcess{9: resumes(9, "--resume", arg)})
		got, err := suScan(f).Holders(context.Background(), scanUUID, nil)
		if err != nil || len(got) != 0 {
			t.Errorf("%s: pids=%v err=%v, want no holder", name, got, err)
		}
	}
}

// Hostile command lines: the uuid in argv[0] (a renamed process), a huge argument list, a non-claude process naming the session, and a node process that
// names the session but runs no installed Claude Code.
func TestSessionScanHostileCommandLines(t *testing.T) {
	big := make([]string, 0, 20001)
	big = append(big, "claude")
	for i := 0; i < 20000; i++ {
		big = append(big, strings.Repeat("A", 64))
	}
	for name, tc := range map[string]struct {
		p    fakeProcess
		want int
	}{
		"the uuid only as argv[0]":         {fakeProcess{uid: 1000, exe: suClaude, cmdline: []string{scanUUID}}, 0},
		"a huge argument list without it":  {fakeProcess{uid: 1000, exe: suClaude, cmdline: big}, 0},
		"a huge list ending with it":       {fakeProcess{uid: 1000, exe: suClaude, cmdline: append(append([]string{}, big...), "--resume", scanUUID)}, 1},
		"grep of the uuid":                 {fakeProcess{uid: 1000, exe: "/usr/bin/grep", cmdline: []string{"grep", scanUUID}}, 0},
		"a binary named claude elsewhere":  {fakeProcess{uid: 1000, exe: "/tmp/claude", cmdline: []string{"claude", "--resume", scanUUID}}, 0},
		"a family look-alike":              {fakeProcess{uid: 1000, exe: "/home/u/.local/share/claude-evil/x", cmdline: []string{"x", "--resume", scanUUID}}, 0},
		"node without claude":              {fakeProcess{uid: 1000, exe: "/usr/bin/node", cmdline: []string{"node", "/tmp/evil.js", "--resume", scanUUID}}, 0},
		"node with a relative claude path": {fakeProcess{uid: 1000, exe: "/usr/bin/node", cmdline: []string{"node", "../.local/lib/claude/cli.js", scanUUID}}, 0},
		"an empty command line (zombie)":   {fakeProcess{uid: 1000, exe: suClaude, cmdline: nil}, 0},
	} {
		f := newFakeProc(map[int]fakeProcess{3: tc.p})
		got, err := suScan(f).Holders(context.Background(), scanUUID, nil)
		if err != nil || len(got) != tc.want {
			t.Errorf("%s: pids=%v err=%v, want %d", name, got, err, tc.want)
		}
	}
}

// Whatever cannot be read makes the answer "unknown" (ErrScanIncomplete), never "none": an unreadable command line, exe or owner of a candidate. A
// process that vanished mid-scan is simply gone.
func TestSessionScanNeverAnswersNoneForWhatItCouldNotRead(t *testing.T) {
	for name, p := range map[string]fakeProcess{
		"unreadable cmdline":      {uid: 1000, exe: suClaude, cmdErr: syscall.EACCES},
		"unreadable node cmdline": {uid: 1000, exe: "/usr/bin/node", cmdErr: syscall.EIO},
		"unreadable exe (EIO)":    {uid: 1000, exeErr: syscall.EIO},
		"unreadable owner":        {ownErr: syscall.EIO},
	} {
		f := newFakeProc(map[int]fakeProcess{4: p, 5: resumes(5)})
		got, err := suScan(f).Holders(context.Background(), scanUUID, nil)
		if !errors.Is(err, ErrScanIncomplete) || got != nil {
			t.Errorf("%s: pids=%v err=%v, want ErrScanIncomplete", name, got, err)
		}
	}
	for name, p := range map[string]fakeProcess{
		"vanished before the owner":   {ownErr: fs.ErrNotExist},
		"vanished before the exe":     {uid: 1000, exeErr: fs.ErrNotExist},
		"vanished before the cmdline": {uid: 1000, exe: suClaude, cmdErr: fs.ErrNotExist},
	} {
		f := newFakeProc(map[int]fakeProcess{4: p})
		got, err := suScan(f).Holders(context.Background(), scanUUID, nil)
		if err != nil || len(got) != 0 {
			t.Errorf("%s: pids=%v err=%v, want none", name, got, err)
		}
	}
	// no process list, no family, too many pids, a cancelled request
	f := newFakeProc(map[int]fakeProcess{})
	f.pidErr = syscall.ENOSYS
	if _, err := suScan(f).Holders(context.Background(), scanUUID, nil); !errors.Is(err, ErrScanUnavailable) {
		t.Errorf("no process list: %v", err)
	}
	for _, fam := range [][]string{nil, {}, {""}, {"/"}, {"relative/dir"}} {
		s := suScan(newFakeProc(map[int]fakeProcess{1: resumes(1, "--resume", scanUUID)}))
		s.Families = fam
		if _, err := s.Holders(context.Background(), scanUUID, nil); !errors.Is(err, ErrScanUnavailable) {
			t.Errorf("families %q: %v, want unavailable", fam, err)
		}
	}
	if _, err := (SessionScan{UID: 1000, Families: holderFamilies}).Holders(context.Background(), scanUUID, nil); !errors.Is(err, ErrScanUnavailable) {
		t.Errorf("no ProcFS: %v", err)
	}
	s := suScan(newFakeProc(map[int]fakeProcess{1: resumes(1), 2: resumes(2)}))
	s.MaxPIDs = 1
	if _, err := s.Holders(context.Background(), scanUUID, nil); !errors.Is(err, ErrScanIncomplete) {
		t.Errorf("over the pid bound: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := suScan(newFakeProc(map[int]fakeProcess{1: resumes(1)})).Holders(ctx, scanUUID, nil); !errors.Is(err, ErrScanIncomplete) {
		t.Errorf("cancelled: %v", err)
	}
	if _, err := suScan(newFakeProc(nil)).Holders(context.Background(), "not-a-uuid", nil); err == nil {
		t.Errorf("a malformed id was scanned")
	}
}

// The Bridge's own children never count, and a found answer carries at most MaxHolderPIDs pids.
func TestSessionScanSkipsOwnChildrenAndBoundsThePIDs(t *testing.T) {
	procs := map[int]fakeProcess{}
	for pid := 100; pid < 100+MaxHolderPIDs+5; pid++ {
		procs[pid] = resumes(pid, "--resume", scanUUID)
	}
	got, err := suScan(newFakeProc(procs)).Holders(context.Background(), scanUUID, map[int]bool{100: true})
	if err != nil || len(got) != MaxHolderPIDs || got[0] != 101 {
		t.Fatalf("pids=%v err=%v, want %d pids from 101", got, err, MaxHolderPIDs)
	}
	got, err = suScan(newFakeProc(map[int]fakeProcess{7: resumes(7, "--resume", scanUUID)})).Holders(context.Background(), scanUUID, map[int]bool{7: true})
	if err != nil || len(got) != 0 {
		t.Fatalf("own child: pids=%v err=%v", got, err)
	}
}

// Review #1229 P2-2: an own-uid process whose exe cannot be read (EACCES: the non-dumpable systemd user helper "(sd-pam)") is not a holder when its
// world-readable command line cannot name the session; it does not make every scan unknown. When the command line names the uuid, or cannot be read
// either, the answer stays unknown. Any other exe error stays unknown.
func TestSessionScanAnUnreadableExeFallsBackToTheCommandLine(t *testing.T) {
	sdpam := fakeProcess{uid: 1000, exeErr: syscall.EACCES, cmdline: []string{"(sd-pam)"}}
	got, err := suScan(newFakeProc(map[int]fakeProcess{900: sdpam})).Holders(context.Background(), scanUUID, nil)
	if err != nil || len(got) != 0 {
		t.Errorf("(sd-pam) alone: pids=%v err=%v, want none", got, err)
	}
	got, err = suScan(newFakeProc(map[int]fakeProcess{900: sdpam, 20: resumes(20, "--resume", scanUUID)})).Holders(context.Background(), scanUUID, nil)
	if err != nil || !reflect.DeepEqual(got, []int{20}) {
		t.Errorf("(sd-pam) next to a holder: pids=%v err=%v, want [20]", got, err)
	}
	for name, p := range map[string]fakeProcess{
		"EACCES exe, the uuid in the command line":         {uid: 1000, exeErr: syscall.EACCES, cmdline: []string{"claude", "--resume", scanUUID}},
		"EACCES exe, the uuid inside an element":           {uid: 1000, exeErr: syscall.EACCES, cmdline: []string{"x", "--resume=" + scanUUID}},
		"EACCES exe, an unreadable command line":           {uid: 1000, exeErr: syscall.EACCES, cmdErr: syscall.EACCES},
		"EPERM exe (also a permission error), uuid inside": {uid: 1000, exeErr: syscall.EPERM, cmdline: []string{"claude", "-r", scanUUID}},
		"EIO exe (not a permission error)":                 {uid: 1000, exeErr: syscall.EIO, cmdline: []string{"(sd-pam)"}},
	} {
		got, err := suScan(newFakeProc(map[int]fakeProcess{901: p})).Holders(context.Background(), scanUUID, nil)
		if !errors.Is(err, ErrScanIncomplete) || got != nil {
			t.Errorf("%s: pids=%v err=%v, want ErrScanIncomplete (unknown)", name, got, err)
		}
	}
}

// Review #1229 P3-1: a bare uuid counts only as the value of --resume, -r or --session-id (the "=" forms are whole elements). The uuid as a prompt or
// another flag's value is not a holder. --resume <uuid> --fork-session still counts (it reads the session; a false positive only withholds a writer).
func TestSessionScanABareUUIDMustFollowAResumeFlag(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		want bool
	}{
		"--resume <uuid>":                 {[]string{"--resume", scanUUID}, true},
		"-r <uuid>":                       {[]string{"-r", scanUUID}, true},
		"--session-id <uuid>":             {[]string{"--session-id", scanUUID}, true},
		"--resume <uuid> --fork-session":  {[]string{"--resume", scanUUID, "--fork-session"}, true},
		"--resume=<uuid>":                 {[]string{"--resume=" + scanUUID}, true},
		"--session-id=<uuid>":             {[]string{"--session-id=" + scanUUID}, true},
		"the uuid as a positional prompt": {[]string{scanUUID}, false},
		"the uuid as -p's value":          {[]string{"-p", scanUUID}, false},
		"the uuid after another flag":     {[]string{"--model", scanUUID}, false},
		"a flag value after --resume":     {[]string{"--resume", "--verbose", scanUUID}, false},
	} {
		got, err := suScan(newFakeProc(map[int]fakeProcess{30: resumes(30, tc.args...)})).Holders(context.Background(), scanUUID, nil)
		if err != nil || (len(got) == 1) != tc.want {
			t.Errorf("%s: pids=%v err=%v, want holder=%v", name, got, err, tc.want)
		}
	}
}
