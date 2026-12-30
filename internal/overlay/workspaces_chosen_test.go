package overlay

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// RESOURCES-BY-JOB (task #2781, D227): a workspace record keeps what Chat chose for it (memory, CPUs, disk, agents), each optional; a record without a choice keeps every earlier byte.

func TestARecordWithoutAChoiceKeepsTheOldBytes(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(context.Background(), limitedRec(wsA)); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if strings.Contains(string(raw), "chosen") {
		t.Errorf("a record with no choice writes one:\n%s", raw)
	}
}

func TestTheChoiceOfAWorkspaceRoundTripsAndOnlyItsSetFieldsAreWritten(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	r := limitedRec(wsA)
	r.Chosen = WorkspaceChoice{MemoryMiB: 8192, Agents: 3}
	if err := s.PutWorkspace(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if !strings.Contains(string(raw), `"chosen":{"memory_mib":8192,"agents":3}`) {
		t.Errorf("the choice is not written as its two fields:\n%s", raw)
	}
	s.Close()
	s2, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s2.WorkspaceRecords()
	if err != nil || len(got) != 1 || got[0].Chosen != (WorkspaceChoice{MemoryMiB: 8192, Agents: 3}) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestABadChoiceIsRefusedAtWriteAndAtRead(t *testing.T) {
	for name, c := range map[string]WorkspaceChoice{
		"a negative memory": {MemoryMiB: -1}, "memory over 32 GiB": {MemoryMiB: 32<<10 + 1}, "cpus over 8": {CPUs: 9}, "disk over 200": {DiskGiB: 201}, "agents over 16": {Agents: 17}, "negative agents": {Agents: -1},
	} {
		s, err := Open(newDir(t), clockAt(time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		r := limitedRec(wsA)
		r.Chosen = c
		if err := s.PutWorkspace(context.Background(), r); err == nil {
			t.Errorf("%s: accepted", name)
		}
		s.Close()
	}
	for name, entry := range map[string]string{"an empty choice": `"chosen":{}`, "a zero": `"chosen":{"cpus":0}`, "cpus over 8": `"chosen":{"cpus":9}`, "an unknown field": `"chosen":{"pids":5}`} {
		dir := newDir(t)
		s, err := Open(dir, clockAt(time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.PutWorkspace(context.Background(), limitedRec(wsA)); err != nil {
			t.Fatal(err)
		}
		s.Close()
		p := filepath.Join(dir, WorkspacesFileName)
		raw, _ := os.ReadFile(p)
		bad := strings.Replace(string(raw), `"limits":{`, entry+`,"limits":{`, 1)
		if bad == string(raw) {
			t.Fatal("no limits to put the choice beside")
		}
		if err := os.WriteFile(p, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		s2, err := Open(dir, clockAt(time.Now()))
		if err == nil {
			if _, err = s2.WorkspaceRecords(); err == nil {
				t.Errorf("%s: read", name)
			}
			s2.Close()
		}
	}
}
