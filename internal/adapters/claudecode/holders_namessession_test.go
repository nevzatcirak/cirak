package claudecode

import (
	"context"
	"errors"
	"io/fs"
	"testing"
)

// D126 (HARDEN-1909): the workspace agent's scan (NamesSession) also counts a same-uid process whose command line resumes ANY session and whose cwd is related to the directory,
// whatever its binary: a copied or renamed Claude is found. The host scan (the field off) is unchanged.
func TestACopiedClaudeThatResumesASessionIsFoundByTheAgentScanOnly(t *testing.T) {
	for name, c := range map[string]struct {
		args  []string
		cwd   string
		found bool
	}{
		"copied binary, --resume <uuid>":     {[]string{"/tmp/c", "-p", "--resume", d93UUID}, holderDir, true},
		"copied binary, -r <uuid>":           {[]string{"/tmp/c", "-r", d93UUID}, holderDir, true},
		"copied binary, --resume=<uuid>":     {[]string{"/tmp/c", "--resume=" + d93UUID}, holderDir, true},
		"copied binary, --session-id=<uuid>": {[]string{"/tmp/c", "--session-id=" + d93UUID}, holderDir, true},
		"copied binary, below the directory": {[]string{"/tmp/c", "--resume", d93UUID}, holderDir + "/sub", true},
		"copied binary, another directory":   {[]string{"/tmp/c", "--resume", d93UUID}, "/srv/elsewhere", false},
		"no session in the command line":     {[]string{"/tmp/c", "-p", "hello"}, holderDir, false},
		"a uuid that is only a prompt":       {[]string{"/tmp/c", "-p", d93UUID}, holderDir, false},
		"--resume with something not a uuid": {[]string{"/tmp/c", "--resume", "latest"}, holderDir, false},
		"copied binary, --session-id <uuid>": {[]string{"/tmp/c", "--session-id", d93UUID}, holderDir, true}, // the separated form (FIX-1925 P3-3)
		"argv[0] is not a flag":              {[]string{"--resume", d93UUID}, holderDir, false},              // P3-4
		"--continue names no uuid":           {[]string{"/tmp/c", "--continue"}, holderDir, false},           // P3-1: resume with no uuid is not found, a limit stated in A8 6a
		"-c names no uuid":                   {[]string{"/tmp/c", "-c", "-p", "x"}, holderDir, false},
		"uuid inside a longer element":       {[]string{"/tmp/c", "--resume=" + d93UUID + "x"}, holderDir, false},
	} {
		procs := map[int]fakeProcess{500: {uid: 1000, exe: "/tmp/c", cmdline: c.args, cwd: c.cwd, ppid: 1, comm: "c"}}
		agent := HolderScan{FS: newFakeProc(procs), UID: 1000, Families: []string{"/home/u/.local/share/claude/versions"}, NamesSession: true}
		hits, err := agent.HolderHits(context.Background(), holderDir, nil, OwnRun{})
		if err != nil || (len(hits) == 1) != c.found || (c.found && hits[0].Reason != HolderReasonNamesSession) {
			t.Errorf("%s: agent scan %+v %v, want found=%v", name, hits, err, c.found)
		}
		host := agent
		host.NamesSession = false
		if hits, _ := host.HolderHits(context.Background(), holderDir, nil, OwnRun{}); len(hits) != 0 {
			t.Errorf("%s: the host scan counts a binary that is not an installed Claude: %+v", name, hits)
		}
	}
	// another user's process never counts, and the agent's own pid is exempt as before
	procs := map[int]fakeProcess{500: {uid: 1001, exe: "/tmp/c", cmdline: []string{"/tmp/c", "--resume", d93UUID}, cwd: holderDir, ppid: 1, comm: "c"}}
	if hits, _ := (HolderScan{FS: newFakeProc(procs), UID: 1000, NamesSession: true}).HolderHits(context.Background(), holderDir, nil, OwnRun{}); len(hits) != 0 {
		t.Errorf("another uid: %+v", hits)
	}
	procs = map[int]fakeProcess{500: {uid: 1000, exe: "/tmp/c", cmdline: []string{"/tmp/c", "--resume", d93UUID}, cwd: holderDir, ppid: 1, comm: "c"}}
	if hits, _ := (HolderScan{FS: newFakeProc(procs), UID: 1000, NamesSession: true}).HolderHits(context.Background(), holderDir, map[int]bool{500: true}, OwnRun{}); len(hits) != 0 {
		t.Errorf("an own pid: %+v", hits)
	}
}

// FIX-1925 P2-1 (review #1929): a command line that cannot be read of a same-uid candidate that is not a Claude (any comm) and whose cwd is related is COUNTED as unreadable, in the agent
// scan: it might resume any session. A process that vanished is not, another directory is not, another uid is not, and the host scan (NamesSession off) is unchanged.
func TestAnUnreadableCommandLineOfACandidateIsCountedByTheAgentScan(t *testing.T) {
	tooLong := errors.New("procfs: command line over the bound")
	for name, c := range map[string]struct {
		p     fakeProcess
		found bool
	}{
		"too long, bash, in the directory":    {fakeProcess{uid: 1000, exe: "/usr/bin/bash", cmdErr: tooLong, cwd: holderDir, comm: "bash"}, true},
		"denied, below the directory":         {fakeProcess{uid: 1000, exe: "/usr/bin/python3", cmdErr: fs.ErrPermission, cwd: holderDir + "/sub", comm: "python3"}, true},
		"too long and no comm":                {fakeProcess{uid: 1000, exe: "/usr/bin/x", cmdErr: tooLong, cwd: holderDir, commErr: fs.ErrPermission}, true},
		"too long and cwd unreadable":         {fakeProcess{uid: 1000, exe: "/usr/bin/bash", cmdErr: tooLong, cwdErr: fs.ErrPermission, comm: "bash"}, true},
		"vanished (command line gone)":        {fakeProcess{uid: 1000, exe: "/usr/bin/bash", cmdErr: fs.ErrNotExist, cwd: holderDir, comm: "bash"}, false},
		"too long, another directory":         {fakeProcess{uid: 1000, exe: "/usr/bin/bash", cmdErr: tooLong, cwd: "/srv/elsewhere", comm: "bash"}, false},
		"too long, another uid":               {fakeProcess{uid: 1001, exe: "/usr/bin/bash", cmdErr: tooLong, cwd: holderDir, comm: "bash"}, false},
		"readable line that names no session": {fakeProcess{uid: 1000, exe: "/usr/bin/bash", cmdline: []string{"bash"}, cwd: holderDir, comm: "bash"}, false},
	} {
		agent := HolderScan{FS: newFakeProc(map[int]fakeProcess{500: c.p}), UID: 1000, Families: []string{"/home/u/.local/share/claude/versions"}, NamesSession: true}
		hits, err := agent.HolderHits(context.Background(), holderDir, nil, OwnRun{})
		if err != nil || (len(hits) == 1) != c.found || (c.found && hits[0].Reason != HolderReasonUnreadable) {
			t.Errorf("%s: agent scan %+v %v, want found=%v", name, hits, err, c.found)
		}
		host := agent
		host.NamesSession = false
		if hits, _ := host.HolderHits(context.Background(), holderDir, nil, OwnRun{}); len(hits) != 0 {
			t.Errorf("%s: the host scan counts it: %+v", name, hits)
		}
	}
}

// FIX-1925-2 (review #1961 P2-1): a same-uid copy the kernel makes non-dumpable (mode 0111) has exe and cwd denied but a readable command line and comm. The agent scan reads the command
// line on an exe error too: a line that names a session is a hit (an unreadable cwd counts), one that cannot be read counts, one that names none keeps the comm rule; a vanished one,
// another uid and another directory do not count; the host scan is unchanged.
func TestANonDumpableCopyThatNamesASessionIsFoundByTheAgentScan(t *testing.T) {
	const sid = "11111111-2222-4333-8444-555555555555"
	named := []string{"/tmp/c", "-p", "--resume", sid}
	for name, c := range map[string]struct {
		p      fakeProcess
		found  bool
		reason string
	}{
		"exe and cwd denied, comm c, names a session":     {fakeProcess{uid: 1000, exeErr: fs.ErrPermission, cwdErr: fs.ErrPermission, comm: "c", cmdline: named}, true, HolderReasonUnreadable},
		"exe denied, cwd readable and related":            {fakeProcess{uid: 1000, exeErr: fs.ErrPermission, cwd: holderDir, comm: "c", cmdline: named}, true, HolderReasonNamesSession},
		"exe denied, cwd readable in another directory":   {fakeProcess{uid: 1000, exeErr: fs.ErrPermission, cwd: "/srv/elsewhere", comm: "c", cmdline: named}, false, ""},
		"exe denied, command line unreadable":             {fakeProcess{uid: 1000, exeErr: fs.ErrPermission, cwdErr: fs.ErrPermission, comm: "c", cmdErr: fs.ErrPermission}, true, HolderReasonUnreadable},
		"exe denied, command line vanished":               {fakeProcess{uid: 1000, exeErr: fs.ErrPermission, comm: "c", cmdErr: fs.ErrNotExist}, false, ""},
		"exe denied, names no session, comm c":            {fakeProcess{uid: 1000, exeErr: fs.ErrPermission, cwdErr: fs.ErrPermission, comm: "c", cmdline: []string{"/tmp/c", "-p"}}, false, ""},
		"exe denied, names no session, comm claude (D82)": {fakeProcess{uid: 1000, exeErr: fs.ErrPermission, cwdErr: fs.ErrPermission, comm: "claude", cmdline: []string{"/tmp/c", "-p"}}, true, HolderReasonUnreadable},
		"another uid": {fakeProcess{uid: 1001, exeErr: fs.ErrPermission, cwdErr: fs.ErrPermission, comm: "c", cmdline: named}, false, ""},
	} {
		agent := HolderScan{FS: newFakeProc(map[int]fakeProcess{500: c.p}), UID: 1000, Families: []string{"/home/u/.local/share/claude/versions"}, NamesSession: true}
		hits, err := agent.HolderHits(context.Background(), holderDir, nil, OwnRun{})
		if err != nil || (len(hits) == 1) != c.found || (c.found && hits[0].Reason != c.reason) {
			t.Errorf("%s: agent scan %+v %v, want found=%v reason %q", name, hits, err, c.found, c.reason)
		}
		host := agent
		host.NamesSession = false
		hostWant := c.found && c.reason == HolderReasonUnreadable && c.p.comm == "claude" // the host scan keeps the D82 comm rule only
		if hits, _ := host.HolderHits(context.Background(), holderDir, nil, OwnRun{}); (len(hits) == 1) != hostWant {
			t.Errorf("%s: the host scan says %+v, want found=%v", name, hits, hostWant)
		}
	}
}
