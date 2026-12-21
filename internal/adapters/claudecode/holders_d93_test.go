package claudecode

import (
	"context"
	"errors"
	"reflect"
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
	hits, err := scanOf(f).HolderHits(context.Background(), holderDir, "", nil)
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

// A comm that cannot be read leaves the name empty; it never changes whether the process counts (behaviour-neutral).
func TestHolderHitsWithoutAReadableCommStillCount(t *testing.T) {
	f := newFakeProc(map[int]fakeProcess{21: {uid: 1000, exe: "/home/u/.local/share/claude/versions/2.1.333", cwd: holderDir, commErr: errors.New("denied")}})
	hits, err := scanOf(f).HolderHits(context.Background(), holderDir, "", nil)
	if err != nil || len(hits) != 1 || hits[0].Comm != "" || hits[0].Reason != HolderReasonFamilyExe {
		t.Errorf("hits %+v %v", hits, err)
	}
}
