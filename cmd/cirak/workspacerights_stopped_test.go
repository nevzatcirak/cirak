package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode/runner"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// FIX-2767 (A's P2 in #2777): the rights of a STOPPED workspace's session. Its provider refuses a spawner until it runs, so the router has no view; the word then comes from the
// template of the workspace's record, never "read" for a work workspace, and "unknown" when the record or template cannot be read.

type noSpawnerProvider struct {
	workspace.Provider
	spawner runner.Spawner
	err     error
}

func (p noSpawnerProvider) ClaudeSpawner(workspace.ID) (runner.Spawner, error) {
	return p.spawner, p.err
}

type rightsOnly struct{ runner.Spawner }

func (rightsOnly) Rights() string { return workspace.RightsWork }

func rightsRuntime(t *testing.T, p workspace.Provider, tplRights string, recs ...workspace.Record) (*workspaceRuntime, string) {
	t.Helper()
	extra := ""
	if tplRights != "" {
		extra = `,"rights":"` + tplRights + `"`
	}
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"t":{"version":1,"image":"registry.example/x@sha256:` + strings.Repeat("a", 64) + `","harnesses":["claudecode"],` +
		`"limits":{"cpus":1,"memory_mib":512,"pids":64,"disk_gib":1}` + extra + `}}}`))
	if err != nil {
		t.Fatal(err)
	}
	state, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &workspaceRuntime{provider: p, registry: workspace.NewRegistry(&memStateStore{recs: recs}), templates: ts, state: state, configured: state}, state
}

func stoppedRecord(id workspace.ID) workspace.Record {
	now := time.Now()
	return workspace.Record{ID: id, Template: "t", Root: "/srv/p", Status: workspace.StatusStopped, CreatedAt: now, UpdatedAt: now}
}

const rightsWs workspace.ID = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"

func TestAStoppedWorkspaceIsToldTheRightsOfItsTemplate(t *testing.T) {
	refused := noSpawnerProvider{err: errors.New("forbidden: the workspace is not running")}
	for tpl, want := range map[string]string{"work": "work", "read": "read", "": "read"} {
		r, state := rightsRuntime(t, refused, tpl, stoppedRecord(rightsWs))
		if got := r.sessionRightsOf(filepath.Join(state, string(rightsWs), "work")); got != want {
			t.Errorf("a stopped %q-template workspace: %q, want %q", tpl, got, want)
		}
	}
}

func TestARunningWorkspaceKeepsTheSpawnersOwnWord(t *testing.T) {
	// the container's word wins over the template's: a work template whose container is read (or the other way) is told as the spawner says
	r, state := rightsRuntime(t, noSpawnerProvider{spawner: rightsOnly{}}, "read", stoppedRecord(rightsWs))
	if got := r.sessionRightsOf(filepath.Join(state, string(rightsWs), "work")); got != "work" {
		t.Errorf("a running work spawner: %q", got)
	}
}

func TestAStoppedWorkspaceWhoseRecordOrTemplateIsGoneIsToldUnknownAndAHostDirectoryNothing(t *testing.T) {
	refused := noSpawnerProvider{err: errors.New("forbidden")}
	r, state := rightsRuntime(t, refused, "work") // no record
	dir := filepath.Join(state, string(rightsWs), "work")
	if got := r.sessionRightsOf(dir); got != mcp.RightsUnknown {
		t.Errorf("no record: %q", got)
	}
	rec := stoppedRecord(rightsWs)
	rec.Template = "gone"
	r, state = rightsRuntime(t, refused, "work", rec)
	if got := r.sessionRightsOf(filepath.Join(state, string(rightsWs), "work")); got != mcp.RightsUnknown {
		t.Errorf("no template: %q", got)
	}
	if got := r.sessionRightsOf("/srv/not-a-workspace"); got != "" {
		t.Errorf("a host directory: %q", got)
	}
}
