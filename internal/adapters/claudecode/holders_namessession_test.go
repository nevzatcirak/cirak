package claudecode

import (
	"context"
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
