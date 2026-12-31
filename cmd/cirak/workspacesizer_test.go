package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// RESOURCES-BY-JOB part 2 (task #2781, D227 item 3): the service behind set_workspace_resources. It finds the project's workspace by name, merges the change into its choice, checks it
// against the ceiling and the disk only upwards, keeps the choice and asks the provider to apply it; a refusal of the provider (the host's room) leaves the choice as it was.

type sizerFx struct {
	recs    []workspace.Record
	puts    int
	applied []workspace.ID
	eff     docker.LimitsEffect
	err     error
	running bool
	quota   bool
	z       *workspaceSizer
	between func(n int)   // FIX-2865: runs before the n-th update reads the record (another writer in between)
	updErr  map[int]error // the n-th update fails so
	updates int
}

func newSizerFx(t *testing.T) *sizerFx {
	t.Helper()
	ts := policyOf(t, 6144, 0).templates
	x := &sizerFx{eff: docker.LimitsApplied}
	lim := workspace.Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 256, DiskGiB: 20}
	x.recs = []workspace.Record{
		{ID: "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa", Template: "go-worker", Status: workspace.StatusRunning, Binding: workspace.Binding{Project: "api"}, Limits: lim},
		{ID: "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb", Template: "go-worker", Status: workspace.StatusStopped, Binding: workspace.Binding{Project: "api", Workspace: "build"}, Limits: lim, Chosen: workspace.Choice{CPUs: 2}},
		{ID: "ws_cccccccccccccccccccccccccc", Template: "go-worker", Status: workspace.StatusDeleted, Binding: workspace.Binding{Project: "api", Workspace: "old"}, Limits: lim},
	}
	x.z = &workspaceSizer{
		list: func(context.Context) ([]workspace.Record, error) {
			return append([]workspace.Record(nil), x.recs...), nil
		},
		update: func(_ context.Context, id workspace.ID, change func(*workspace.Record) error) (workspace.Record, error) {
			x.updates++
			if x.between != nil {
				x.between(x.updates)
			}
			if err := x.updErr[x.updates]; err != nil {
				return workspace.Record{}, err
			}
			for i := range x.recs {
				if x.recs[i].ID == id {
					r := x.recs[i]
					if err := change(&r); err != nil {
						return workspace.Record{}, err
					}
					x.puts++
					x.recs[i] = r
					return r, nil
				}
			}
			return workspace.Record{}, &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonUnknown}
		},
		apply: func(_ context.Context, id workspace.ID) (docker.LimitsEffect, error) {
			x.applied = append(x.applied, id)
			return x.eff, x.err
		},
		sizes:     registrySizes{limitsRegStub{"api": {Name: "api", Limits: &projects.Limits{MemoryMiB: 6144, CPUs: 4, DiskGiB: 40, MaxRuns: 4}}}},
		templates: ts,
		running:   func(workspace.ID) bool { return x.running },
		quota:     func() bool { return x.quota },
	}
	return x
}

func TestAChangeIsKeptInTheChoiceAppliedAndToldWithWhatTheWorkspaceNowHas(t *testing.T) {
	x := newSizerFx(t)
	res, err := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{MemoryMiB: 5120, Agents: 3}})
	if err != nil {
		t.Fatal(err)
	}
	if x.recs[0].Chosen != (workspace.Choice{MemoryMiB: 5120, Agents: 3}) || len(x.applied) != 1 || x.applied[0] != x.recs[0].ID {
		t.Fatalf("choice %+v applied %v", x.recs[0].Chosen, x.applied)
	}
	if res.Resources != (mcp.Resources{MemoryMiB: 5120, CPUs: 4, Agents: 3, DiskGiB: 40}) || res.From != "chosen" || res.Applied != "now" || !has(res.Notes, "agents_next_run") {
		t.Errorf("%+v", res)
	}
	// a further change merges into the choice: the fields not given stay as chosen
	if _, err := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{CPUs: 1}}); err != nil {
		t.Fatal(err)
	}
	if x.recs[0].Chosen != (workspace.Choice{MemoryMiB: 5120, CPUs: 1, Agents: 3}) {
		t.Errorf("merged %+v", x.recs[0].Chosen)
	}
}

func TestTheAnswerSaysWhenTheChangeCountsAndWhatElseToKnow(t *testing.T) {
	x := newSizerFx(t)
	x.eff, x.running, x.quota = docker.LimitsWaits, true, true
	res, err := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{MemoryMiB: 2048, CPUs: 1, DiskGiB: 30}})
	if err != nil {
		t.Fatal(err)
	}
	if res.Applied != "at_next_start" || !has(res.Notes, "memory_waits") || !has(res.Notes, "agent_slowed") || !has(res.Notes, "disk_quota") || has(res.Notes, "agents_next_run") {
		t.Errorf("%+v", res)
	}
	x.eff, x.running, x.quota = docker.LimitsSame, false, false
	if res, _ := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{MemoryMiB: 2048}}); res.Applied != "unchanged" || len(res.Notes) != 0 {
		t.Errorf("the same again: %+v", res)
	}
	// more CPUs, or as many, under a working agent slow nothing; a quota with no disk raise is not told
	x.eff, x.running, x.quota = docker.LimitsApplied, true, true
	for _, n := range []int{3, 2} {
		if res, _ := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{CPUs: n}}); has(res.Notes, "agent_slowed") || has(res.Notes, "disk_quota") {
			t.Errorf("cpus %d: %+v", n, res)
		}
	}
	// only the agents: no container change, yet it counts (from the next run)
	x.eff = docker.LimitsSame
	if res, _ := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{Agents: 2}}); res.Applied != "now" || !has(res.Notes, "agents_next_run") {
		t.Errorf("agents only: %+v", res)
	}
	// agents never chosen are the ceiling's
	if res, _ := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "build", Resources: mcp.Resources{CPUs: 3}}); res.Resources.Agents != 4 {
		t.Errorf("agents not chosen: %+v", res)
	}
}

func TestAChangeThatCannotBeMadeChangesNothing(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct {
		req  mcp.SetResourcesRequest
		want string
	}{
		"over the ceiling":  {mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{CPUs: 5}}, mcp.ReasonOverCeiling},
		"the disk lowered":  {mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{DiskGiB: 19}}, mcp.ReasonDiskDown},
		"no such workspace": {mcp.SetResourcesRequest{Project: "api", Workspace: "nope", Resources: mcp.Resources{CPUs: 1}}, mcp.ReasonNoWorkspace},
		"a deleted one":     {mcp.SetResourcesRequest{Project: "api", Workspace: "old", Resources: mcp.Resources{CPUs: 1}}, mcp.ReasonNoWorkspace},
		"another project's": {mcp.SetResourcesRequest{Project: "web", Workspace: "main", Resources: mcp.Resources{CPUs: 1}}, mcp.ReasonNoWorkspace},
	} {
		x := newSizerFx(t)
		_, err := x.z.SetResources(ctx, c.req)
		var we *mcp.WorkspaceError
		if !errors.As(err, &we) || we.Reason != c.want || x.puts != 0 || len(x.applied) != 0 {
			t.Errorf("%s: %v (%d puts, %v applied)", name, err, x.puts, x.applied)
		}
	}
	// the host has no room: the choice goes back to what it was, and the refusal is the provider's
	x := newSizerFx(t)
	x.err = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonHostFull}
	_, err := x.z.SetResources(ctx, mcp.SetResourcesRequest{Project: "api", Workspace: "build", Resources: mcp.Resources{MemoryMiB: 6144}})
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Reason != workspace.ReasonHostFull || x.recs[1].Chosen != (workspace.Choice{CPUs: 2}) {
		t.Errorf("%v, choice %+v", err, x.recs[1].Chosen)
	}
}

func has(l []string, w string) bool {
	for _, s := range l {
		if s == w {
			return true
		}
	}
	return false
}

// The tool exists only on a writer with a projects registry and a runtime that applies limits in place (source pin for main; the parts on their own).
func TestTheSizerIsWiredOnlyOnAWriterWithARuntime(t *testing.T) {
	s := &mcp.Server{}
	wireSizer(s, nil, nil, false)
	wireSizer(s, &projectsWiring{}, &workspaceRuntime{}, false)
	if s.Sizer != nil {
		t.Error("a sizer without a registry or a runtime")
	}
	if src := mustRead(t, "main.go"); !strings.Contains(src, "wireSizer(mcpServer, pw, wsrt, cfg.readOnly)") {
		t.Error("main.go does not wire set_workspace_resources")
	}
	if src := mustRead(t, "workspacesizer.go"); !strings.Contains(src, "if readOnly || s == nil") {
		t.Error("a read-only process would get the tool")
	}
}

// FIX-2865 (D's P2-3 in #2880): the sizer changes only the choice, on the record as the store has it when it writes: a status another writer set between the read and the write is kept,
// a record removed in between is not written back (workspace_not_found, nothing applied), the rollback leaves a choice someone else changed, and a rollback that fails is told.
func TestTheSizerChangesOnlyTheChoiceOfTheRecordAsItIsNow(t *testing.T) {
	x := newSizerFx(t)
	x.between = func(n int) {
		if n == 1 {
			x.recs[0].Status = workspace.StatusStopped // the provider stopped it after the sizer read the list
		}
	}
	if _, err := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{CPUs: 3}}); err != nil {
		t.Fatal(err)
	}
	if x.recs[0].Status != workspace.StatusStopped || x.recs[0].Chosen != (workspace.Choice{CPUs: 3}) {
		t.Errorf("the status set in between was lost: %+v", x.recs[0])
	}

	x = newSizerFx(t)
	x.between = func(n int) {
		if n == 1 {
			x.recs = x.recs[1:] // removed after the read
		}
	}
	_, err := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{CPUs: 3}})
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Reason != mcp.ReasonNoWorkspace || len(x.recs) != 2 || len(x.applied) != 0 {
		t.Errorf("a record removed in between: %v, %d records, applied %v", err, len(x.recs), x.applied)
	}

	x = newSizerFx(t) // a record marked deleted in between is not chosen for either
	x.between = func(n int) {
		if n == 1 {
			x.recs[0].Status = workspace.StatusDeleted
		}
	}
	if _, err := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{CPUs: 3}}); !errors.As(err, &we) || we.Reason != mcp.ReasonNoWorkspace || x.recs[0].Chosen != (workspace.Choice{}) || len(x.applied) != 0 {
		t.Errorf("a record deleted in between: %v %+v", err, x.recs[0])
	}

	x = newSizerFx(t) // the provider refuses; meanwhile another change took the choice: the rollback leaves it
	x.err = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonHostFull}
	x.between = func(n int) {
		if n == 2 {
			x.recs[1].Chosen = workspace.Choice{CPUs: 4}
		}
	}
	if _, err := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "build", Resources: mcp.Resources{CPUs: 1}}); !errors.As(err, &we) || we.Reason != workspace.ReasonHostFull || x.recs[1].Chosen != (workspace.Choice{CPUs: 4}) {
		t.Errorf("the rollback over another change: %v %+v", err, x.recs[1].Chosen)
	}

	x = newSizerFx(t) // the provider refuses and the rollback cannot be written: told, with the provider's word
	x.err = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonHostFull}
	x.updErr = map[int]error{2: errors.New("store down")}
	_, err = x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "build", Resources: mcp.Resources{CPUs: 1}})
	if !errors.As(err, &we) || we.Reason != mcp.ReasonChoiceKept || x.recs[1].Chosen != (workspace.Choice{CPUs: 1}) {
		t.Fatalf("a rollback that failed: %v %+v", err, x.recs[1].Chosen)
	}
	var inner *mcp.WorkspaceError
	if !errors.As(we.Err, &inner) || inner.Reason != workspace.ReasonHostFull {
		t.Errorf("the provider's word is lost: %v", we.Err)
	}
}

// FIX-2865 (D's P2-2) in set_workspace_resources too: the agents are bounded by what the memory chosen lets work, and the answer tells the number the runtime will use.
func TestTheSizerTellsTheAgentsTheMemoryLetsWork(t *testing.T) {
	x := newSizerFx(t)
	x.z.sizes = registrySizes{limitsRegStub{"api": {Name: "api"}}} // no values of the project: the template's ceiling, no max_runs
	_, err := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{MemoryMiB: 1024, Agents: 4}})
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Over == nil || *we.Over != (mcp.Over{Field: "agents", Want: 4, Ceiling: 1, MemoryMiB: 1024}) || x.puts != 0 {
		t.Errorf("memory 1024 and four agents: %v %+v", err, we)
	}
	res, err := x.z.SetResources(context.Background(), mcp.SetResourcesRequest{Project: "api", Workspace: "main", Resources: mcp.Resources{MemoryMiB: 1024}})
	if err != nil || res.Resources.Agents != 1 || res.Resources.MemoryMiB != 1024 {
		t.Errorf("memory 1024: %+v %v", res, err)
	}
}
