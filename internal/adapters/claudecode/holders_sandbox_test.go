package claudecode

import (
	"context"
	"syscall"
	"testing"
)

// Task #1462 (K-CONCURRENT-WRITER), measurement only. S4 probe k: a worker run's `go mod tidy && go test`, inside Claude Code's bwrap sandbox, was
// interrupted with stop_reason concurrent_writer. The suspected cause was that the holder scan counts the go toolchain's children (another PID and mount
// namespace, comm go/compile/link/vet) as a second claude. These cases pin what the scan actually does with a fake /proc: the Bridge's own children are
// only the run's direct child (Executor.ownPIDs), so every descendant of the run's claude is a candidate like any other process of the Bridge's uid.

const sandboxGoroot = "/usr/local/go"

// The go toolchain's processes, seen from the host's /proc, inside a sandbox whose cwd is the session directory (the repository is bound at its own path).
func goChildren(exeErr error) map[int]fakeProcess {
	return map[int]fakeProcess{
		201: {uid: 1000, exe: sandboxGoroot + "/bin/go", exeErr: exeErr, cwd: holderDir, comm: "go"},
		202: {uid: 1000, exe: sandboxGoroot + "/pkg/tool/linux_arm64/compile", exeErr: exeErr, cwd: holderDir, comm: "compile"},
		203: {uid: 1000, exe: sandboxGoroot + "/pkg/tool/linux_arm64/link", exeErr: exeErr, cwd: holderDir, comm: "link"},
		204: {uid: 1000, exe: sandboxGoroot + "/pkg/tool/linux_arm64/vet", exeErr: exeErr, cwd: holderDir, comm: "vet"},
		205: {uid: 1000, exe: "/tmp/go-build4242/b001/cws4-throwaway.test", exeErr: exeErr, cwd: holderDir, comm: "cws4-throwaway."},
		206: {uid: 1000, exe: "/usr/bin/bwrap", exeErr: exeErr, cwd: holderDir, comm: "bwrap"},
		207: {uid: 1000, exe: "/usr/bin/bash", exeErr: exeErr, cwd: holderDir, comm: "bash"},
	}
}

// The suspected cause does not hold: the go children are not claude by exe, and when their exe cannot be read their comm (go, compile, link, vet, the
// test binary, bwrap, bash) is none of claude, node or a version, so D82 does not count them either.
func TestK1462GoChildrenInTheSandboxAreNotHolders(t *testing.T) {
	for name, exeErr := range map[string]error{"exe readable": nil, "exe unreadable (EACCES)": syscall.EACCES} {
		f := newFakeProc(goChildren(exeErr))
		pids, err := scanOf(f).HolderPIDs(context.Background(), holderDir, map[int]bool{100: true})
		if err != nil || len(pids) != 0 {
			t.Errorf("%s: holders %v err %v, want none", name, pids, err)
		}
	}
}

// The one way a go child counts by D82: its exe and its comm both unreadable (comm is world-readable, so this needs a /proc that refuses it).
func TestK1462AGoChildCountsOnlyWhenItsCommCannotBeReadEither(t *testing.T) {
	p := goChildren(syscall.EACCES)[201]
	p.commErr = syscall.EACCES
	f := newFakeProc(map[int]fakeProcess{201: p})
	if pids, err := scanOf(f).HolderPIDs(context.Background(), holderDir, nil); err != nil || len(pids) != 1 {
		t.Errorf("holders %v err %v, want the unreadable one (D82 unchanged)", pids, err)
	}
}

// What DOES count a descendant of the run's own claude:
//   - a family directory that holds more than claude. The families are the directory of harness.claude.command and of its resolved path
//     (cmd/cirak claudeCommandDirs): a command of ~/.local/bin/claude (the native installer's link) or /usr/bin/claude makes ~/.local/bin or /usr/bin
//     a family, and every binary in it whose cwd is the session directory is "claude" (the sandbox's bash, a go installed there);
//   - claude running its own binary again (a helper or a sub-process of the same executable), whose exe is in a family by definition.
func TestK1462DescendantsThatCountToday(t *testing.T) {
	cases := map[string]struct {
		families []string
		proc     fakeProcess
	}{
		"go in ~/.local/bin, the command's directory": {
			[]string{"/home/u/.local/bin", "/home/u/.local/share/claude/versions"},
			fakeProcess{uid: 1000, exe: "/home/u/.local/bin/go", cwd: holderDir, comm: "go"},
		},
		"the sandbox's bash with a command of /usr/bin/claude": {
			[]string{"/usr/bin", "/usr/lib/node_modules/@anthropic-ai/claude-code"},
			fakeProcess{uid: 1000, exe: "/usr/bin/bash", cwd: holderDir, comm: "bash"},
		},
		"claude's own binary run again (comm rg)": {
			holderFamilies,
			fakeProcess{uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: holderDir, comm: "rg"},
		},
	}
	for name, tc := range cases {
		f := newFakeProc(map[int]fakeProcess{300: tc.proc})
		s := scanOf(f)
		s.Families = tc.families
		// 100 is the run's own claude (the direct child, in own); 300 is its descendant: nothing in the scan knows that
		pids, err := s.HolderPIDs(context.Background(), holderDir, map[int]bool{100: true})
		if err != nil || len(pids) != 1 || pids[0] != 300 {
			t.Errorf("%s: holders %v err %v, want [300] (counted today)", name, pids, err)
		}
	}
}
