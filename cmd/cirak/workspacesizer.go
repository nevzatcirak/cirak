package main

import (
	"context"
	"errors"
	"sync"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// RESOURCES-BY-JOB part 2 (task #2781, D227 item 3): the service of set_workspace_resources over the workspace runtime. The change is merged into the workspace's choice (a field not given
// stays as chosen), checked against the project's ceiling as it is now and the disk only upwards, kept, and applied by the provider (LIMITS-2's ApplyWanted: a memory raise asks the
// host's room first, a lowering of a running workspace's memory waits for its next start, a disk raise asks the host's disk sum). A refusal of the provider puts the choice back.
type workspaceSizer struct {
	list  func(ctx context.Context) ([]workspace.Record, error)
	put   func(ctx context.Context, r workspace.Record) error
	apply func(ctx context.Context, id workspace.ID) (docker.LimitsEffect, error)
	sizes interface {
		ProjectLimits(string) (workspace.Limits, int)
	}
	templates *workspace.Templates
	running   func(id workspace.ID) bool // a run holds a slot in the workspace now
	quota     func() bool                // each workspace's disk is bounded by its own quota, set outside Cirak
	mu        sync.Mutex                 // one change at a time: the choice and its apply are one step
}

func (z *workspaceSizer) SetResources(ctx context.Context, req mcp.SetResourcesRequest) (mcp.SetResourcesResult, error) {
	z.mu.Lock()
	defer z.mu.Unlock()
	recs, err := z.list(ctx)
	if err != nil {
		return mcp.SetResourcesResult{}, err
	}
	var rec *workspace.Record
	for i := range recs {
		if r := recs[i]; r.Binding.Project == req.Project && r.Binding.Name() == req.Workspace && r.Status != workspace.StatusDeleted {
			rec = &recs[i]
		}
	}
	if rec == nil {
		return mcp.SetResourcesResult{}, &mcp.WorkspaceError{Reason: mcp.ReasonNoWorkspace}
	}
	tpl, ok := z.templates.Lookup(rec.Template)
	if !ok {
		return mcp.SetResourcesResult{}, &mcp.WorkspaceError{Reason: workspace.ReasonLimits}
	}
	own, runs := z.sizes.ProjectLimits(req.Project)
	ceil, ceilRuns := tpl.Ceiling(own, runs)
	now := rec.Limits
	if now.IsZero() {
		now = workspace.TemplateLimits(tpl) // a workspace made before limits were recorded carries its template's
	}
	c := req.Resources
	if c.DiskGiB > 0 && c.DiskGiB < now.DiskGiB {
		return mcp.SetResourcesResult{}, &mcp.WorkspaceError{Reason: mcp.ReasonDiskDown}
	}
	merged := rec.Chosen
	for _, f := range []struct{ from, to *int }{{&c.MemoryMiB, &merged.MemoryMiB}, {&c.CPUs, &merged.CPUs}, {&c.DiskGiB, &merged.DiskGiB}, {&c.Agents, &merged.Agents}} {
		if *f.from > 0 {
			*f.to = *f.from
		}
	}
	target, targetRuns, err := merged.Within(ceil, ceilRuns)
	if err != nil {
		var oc *workspace.OverCeiling
		if errors.As(err, &oc) {
			return mcp.SetResourcesResult{}, &mcp.WorkspaceError{Reason: mcp.ReasonOverCeiling, Over: &mcp.Over{Field: oc.Field, Want: oc.Want, Ceiling: oc.Ceiling}, Err: err}
		}
		return mcp.SetResourcesResult{}, err
	}
	if targetRuns == 0 {
		targetRuns = ceilRuns
	}
	old := rec.Chosen
	next := *rec
	next.Chosen = merged
	if err := z.put(ctx, next); err != nil {
		return mcp.SetResourcesResult{}, err
	}
	eff, err := z.apply(ctx, rec.ID)
	if err != nil {
		next.Chosen = old // the provider refused before anything was sent: the workspace is as it was, and so is its choice
		_ = z.put(ctx, next)
		var we *workspace.Error
		if errors.As(err, &we) {
			return mcp.SetResourcesResult{}, &mcp.WorkspaceError{Reason: we.Reason, Detail: we.Detail, Err: err}
		}
		return mcp.SetResourcesResult{}, err
	}
	res := mcp.SetResourcesResult{Resources: mcp.Resources{MemoryMiB: target.MemoryMiB, CPUs: target.CPUs, Agents: targetRuns, DiskGiB: target.DiskGiB}, From: "chosen"}
	agentsChanged := merged.Agents != old.Agents
	switch {
	case eff == docker.LimitsWaits:
		res.Applied = "at_next_start"
		res.Notes = append(res.Notes, "memory_waits")
	case eff == docker.LimitsApplied || agentsChanged:
		res.Applied = "now"
	default:
		res.Applied = "unchanged"
	}
	if target.CPUs < now.CPUs && z.running != nil && z.running(rec.ID) {
		res.Notes = append(res.Notes, "agent_slowed")
	}
	if agentsChanged {
		res.Notes = append(res.Notes, "agents_next_run")
	}
	if c.DiskGiB > now.DiskGiB && z.quota != nil && z.quota() { // this change raises the disk
		res.Notes = append(res.Notes, "disk_quota")
	}
	return res, nil
}

// wireSizer gives the MCP server set_workspace_resources: only a writer with a projects registry and a Docker runtime that applies limits in place (LIMITS-2); else the tool does not exist.
func wireSizer(s *mcp.Server, pw *projectsWiring, rt *workspaceRuntime, readOnly bool) {
	if readOnly || s == nil || pw == nil || pw.reg == nil || rt == nil || rt.Registry() == nil || rt.templates == nil {
		return
	}
	w, ar := wantedOf(rt.Provider()), agentRunningOf(rt.Provider())
	if w == nil {
		return
	}
	z := &workspaceSizer{list: rt.Registry().List, put: rt.Registry().Put, apply: w.ApplyWanted, sizes: registrySizes{pw.reg}, templates: rt.templates, quota: rt.diskQuota}
	if ar != nil {
		z.running = func(id workspace.ID) bool { return ar.AgentRunning(id, "/work") }
	}
	s.Sizer = z
}
