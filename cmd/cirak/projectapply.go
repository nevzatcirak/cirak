package main

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// LIMITS-2 (ADR-022 A2 5.2): what the limits of a workspace should be now, and the application of a project's stored limits to the workspaces it already has.

type projectGetter interface {
	Get(name string) (projects.Entry, bool)
}

// wantedLimits says what a workspace's limits should be: the project's own settings under the template of the workspace (the template's values for what the project leaves at 0, its
// ceilings as bounds). A workspace of no project, a project without settings of its own, or a template that is gone or no longer allows the settings, wants nothing: its container keeps what it
// has (clearing a project's settings does not lower or raise a workspace that exists; a new one gets the template's own).
func wantedLimits(reg projectGetter, ts *workspace.Templates) func(context.Context, workspace.Record) (workspace.Limits, bool) {
	return func(_ context.Context, r workspace.Record) (workspace.Limits, bool) {
		if reg == nil || ts == nil || r.Binding.Project == "" {
			return workspace.Limits{}, false
		}
		e, ok := reg.Get(r.Binding.Project)
		if !ok {
			return workspace.Limits{}, false
		}
		var own workspace.Limits // the container's four fields only: how long agents work (MaxSteps, MaxHours) is not a container's limit, so a project with only those changes no
		if e.Limits != nil {     // workspace (main's ContainerZero rule) unless the workspace has a choice of its own
			own = workspace.Limits{MemoryMiB: e.Limits.MemoryMiB, CPUs: e.Limits.CPUs, PIDs: e.Limits.PIDs, DiskGiB: e.Limits.DiskGiB}
		}
		chosen := r.Chosen
		chosen.Agents = 0 // the agents are no limit of the container (the runs read them at each run)
		if own.IsZero() && chosen.IsZero() {
			return workspace.Limits{}, false
		}
		tpl, ok := ts.Lookup(r.Template)
		if !ok {
			return workspace.Limits{}, false
		}
		if !chosen.IsZero() { // RESOURCES-BY-JOB (task #2781): the choice under the ceiling as it is now; a ceiling the console lowered brings the workspace down to it
			ceil, _ := tpl.Ceiling(own, 0)
			chosen.MemoryMiB, chosen.CPUs, chosen.DiskGiB = min(chosen.MemoryMiB, ceil.MemoryMiB), min(chosen.CPUs, ceil.CPUs), min(chosen.DiskGiB, ceil.DiskGiB)
			out, _, err := chosen.Within(ceil, 0)
			return out, err == nil
		}
		eff, err := tpl.Effective(own)
		if err != nil {
			return workspace.Limits{}, false
		}
		return eff, true
	}
}

// limitsApplier brings every workspace of a project to its stored limits, one after the other, and counts what happened; nil without a Docker runtime (nothing to change).
func limitsApplier(rt *workspaceRuntime) projects.LimitsApplier {
	if rt == nil || rt.Registry() == nil {
		return nil
	}
	w := wantedOf(rt.Provider())
	if w == nil {
		return nil
	}
	return func(ctx context.Context, project string) projects.LimitsEffect {
		return applyProjectLimits(ctx, project, rt.Registry().List, w.ApplyWanted)
	}
}

// applyProjectLimits is the loop of limitsApplier over the records of the project: a workspace of another project is never touched, and an error is counted, never hidden.
func applyProjectLimits(ctx context.Context, project string, list func(context.Context) ([]workspace.Record, error), apply func(context.Context, workspace.ID) (docker.LimitsEffect, error)) projects.LimitsEffect {
	var eff projects.LimitsEffect
	recs, err := list(ctx)
	if err != nil {
		eff.Failed++
		return eff
	}
	for _, r := range recs {
		if r.Binding.Project != project {
			continue
		}
		switch e, err := apply(ctx, r.ID); {
		case err != nil:
			eff.Failed++
		case e == docker.LimitsApplied:
			eff.Now++
		case e == docker.LimitsWaits:
			eff.Waiting++
		}
	}
	return eff
}

// workspacesOfProject names the workspaces whose binding is the project (not the tombstones of removed ones), in the order the registry lists them; a registry that cannot be read is an error, never "none".
func workspacesOfProject(list func(context.Context) ([]workspace.Record, error)) func(context.Context, string) ([]string, error) {
	return func(ctx context.Context, project string) ([]string, error) {
		recs, err := list(ctx)
		if err != nil {
			return nil, err
		}
		var names []string
		for _, r := range recs {
			if r.Binding.Project == project && r.Status != workspace.StatusDeleted { // a removed workspace's tombstone is no workspace; a failed record may hold a folder and stays
				names = append(names, string(r.ID))
			}
		}
		return names, nil
	}
}
