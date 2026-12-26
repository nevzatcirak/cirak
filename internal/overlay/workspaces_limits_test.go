package overlay

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// LIMITS-1 (ADR-022 A2 section 5.1): workspaces.json records the limits a workspace's container was made with, and only then: a record without them keeps every earlier byte.

func limitedRec(id string) WorkspaceRecord {
	r := wsRec(id)
	r.Limits = WorkspaceLimits{MemoryMiB: 4096, CPUs: 2, PIDs: 1024, DiskGiB: 20}
	return r
}

func TestARecordWithoutLimitsKeepsTheOldBytes(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(context.Background(), wsRec(wsA)); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, WorkspacesFileName))
	if strings.Contains(string(raw), "limits") {
		t.Errorf("a record with no limits writes them:\n%s", raw)
	}
}

func TestTheLimitsOfAWorkspaceRoundTrip(t *testing.T) {
	dir := newDir(t)
	s, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.PutWorkspace(context.Background(), limitedRec(wsA)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2, err := Open(dir, clockAt(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := s2.WorkspaceRecords()
	if err != nil || len(got) != 1 || got[0].Limits != (WorkspaceLimits{MemoryMiB: 4096, CPUs: 2, PIDs: 1024, DiskGiB: 20}) {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestBadLimitsAreRefusedAtWriteAndAtRead(t *testing.T) {
	for name, mod := range map[string]func(*WorkspaceRecord){
		"a negative memory":            func(r *WorkspaceRecord) { r.Limits.MemoryMiB = -1 },
		"memory over 32 GiB":           func(r *WorkspaceRecord) { r.Limits.MemoryMiB = 32<<10 + 1 },
		"cpus over 8":                  func(r *WorkspaceRecord) { r.Limits.CPUs = 9 },
		"pids over 4096":               func(r *WorkspaceRecord) { r.Limits.PIDs = 4097 },
		"disk over 200":                func(r *WorkspaceRecord) { r.Limits.DiskGiB = 201 },
		"only some of the four fields": func(r *WorkspaceRecord) { r.Limits.PIDs = 0 },
	} {
		s, err := Open(newDir(t), clockAt(time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		r := limitedRec(wsA)
		mod(&r)
		if err := s.PutWorkspace(context.Background(), r); err == nil {
			t.Errorf("%s: accepted", name)
		}
		s.Close()
	}
	// a file with a limits object that is not whole is refused at read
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
	if err := os.WriteFile(p, []byte(strings.Replace(string(raw), `"pids":1024`, `"pids":0`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(dir, clockAt(time.Now()))
	if err == nil {
		_, err = s2.WorkspaceRecords()
	}
	if err == nil {
		t.Error("a file with a limits object that lacks a field was read")
	}
}
