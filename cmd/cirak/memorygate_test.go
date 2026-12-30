package main

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// MEMORY-GATE (D224 (2), task #2774): the Bridge's Docker provider reads the host's free memory at each run's start (source pin: the runtime needs a daemon).
func TestTheRuntimeGivesTheProviderTheHostsFreeMemory(t *testing.T) {
	if !strings.Contains(mustRead(t, "workspaceruntime.go"), "HostMemoryRead:  docker.ReadHostMemory,") {
		t.Error("workspaceruntime.go does not give the provider docker.ReadHostMemory: the memory gate is off in the Bridge")
	}
}

// MEMORY-GATE: the project page's agents at once follows the memory in force (the project's own memory, else the template's) when no max_runs is said; an own value stays.
func TestTheProjectPagesAgentsAtOnceFollowTheMemoryInForce(t *testing.T) {
	p := policyOf(t, 6144, 12288)
	reg := listRegStub{
		{Name: "small", Remote: "acme/small", State: "registered", Limits: &projects.Limits{MemoryMiB: 2048}},
		{Name: "own", Remote: "acme/own", State: "registered", Limits: &projects.Limits{MemoryMiB: 2048, MaxRuns: 3}},
		{Name: "plain", Remote: "acme/plain", State: "registered"},
	}
	pp := &projectPages{reg: reg, tpls: p.templates, template: "go-worker", hostMiB: 12288, formOn: true}
	m, err := pp.ProjectPages(context.Background())
	if err != nil || len(m.Rows) != 3 {
		t.Fatalf("%+v %v", m.Rows, err)
	}
	want := map[string]dashboard.ProjectLimit{
		"small": {Value: 2, Ceiling: projects.MaxLimitRuns, MemoryDefault: 2},
		"own":   {Value: 3, FromProject: true, Ceiling: projects.MaxLimitRuns, MemoryDefault: 2},
		"plain": {Value: 4, Ceiling: projects.MaxLimitRuns, MemoryDefault: 4},
	}
	for _, r := range m.Rows {
		if r.Limits[4] != want[r.Name] {
			t.Errorf("%s: %+v, want %+v", r.Name, r.Limits[4], want[r.Name])
		}
	}
	ts, err := workspace.ParseTemplates([]byte(`{"formatVersion":2,"templates":{"go-worker":{"version":1,"image":"x@sha256:` + strings.Repeat("0", 64) + `","harnesses":["claudecode"],"toolchain":{"source":"image"},"limits":{"cpus":2,"memory_mib":2048,"pids":1024,"disk_gib":20,"max_runs":4}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	pp.tpls = ts // the template says max_runs: its value, and no memory default
	if m, err := pp.ProjectPages(context.Background()); err != nil || m.Rows[0].Limits[4] != (dashboard.ProjectLimit{Value: 4, Ceiling: projects.MaxLimitRuns}) {
		t.Errorf("a template's own max_runs: %+v %v", m.Rows[0].Limits[4], err)
	}
}

// The Docker provider is a roomer: the catalog's memory comes from it in the Bridge.
var _ roomer = (*docker.Provider)(nil)
