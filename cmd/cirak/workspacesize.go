package main

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// RESOURCES-BY-JOB (task #2781, D227): Chat chooses a new workspace's memory, CPUs, agents and disk by the job, inside the project's ceiling (its console values, else what the template
// gives today). The host's room is asked by the Create itself (the memory and disk sums), before anything is made.

// ReasonNoSizes is the refusal of a choice on a Bridge that cannot size a workspace (no projects registry or no templates wired to the ensurer).
const ReasonNoSizes = "workspace_sizes_unavailable"

// choiceOf is create_session's choice carried by the context (mcp.WithResources); the zero value when there is none.
func choiceOf(ctx context.Context) workspace.Choice {
	r, ok := mcp.ResourcesOf(ctx)
	if !ok {
		return workspace.Choice{}
	}
	return workspace.Choice{MemoryMiB: r.MemoryMiB, CPUs: r.CPUs, DiskGiB: r.DiskGiB, Agents: r.Agents}
}

// workspaceSizes is the ensurer's sizeOf over the registry and the templates: the ceiling of the project under the template, the choice within it, the agents at once (the choice's,
// else the ceiling's) and where the values come from.
func workspaceSizes(reg interface {
	ProjectLimits(string) (workspace.Limits, int)
}, ts *workspace.Templates) func(project, template string, c workspace.Choice) (workspace.Limits, int, string, error) {
	return func(project, template string, c workspace.Choice) (workspace.Limits, int, string, error) {
		tpl, ok := ts.Lookup(template)
		if !ok {
			return workspace.Limits{}, 0, "", &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonLimits}
		}
		own, runs := reg.ProjectLimits(project)
		ceil, ceilRuns := tpl.Ceiling(own, runs)
		lim, chosenRuns, err := c.Within(ceil, ceilRuns)
		if err != nil {
			return workspace.Limits{}, 0, "", err
		}
		from := "template"
		switch {
		case !c.IsZero():
			from = "chosen"
		case !own.IsZero() || runs > 0:
			from = "project"
		}
		if chosenRuns == 0 {
			chosenRuns = ceilRuns
		}
		return lim, chosenRuns, from, nil
	}
}

// registrySizes reads a project's own values and max_runs from the registry at each call (0: not set).
type registrySizes struct{ reg projectGetter }

func (r registrySizes) ProjectLimits(name string) (workspace.Limits, int) {
	if r.reg == nil {
		return workspace.Limits{}, 0
	}
	e, ok := r.reg.Get(name)
	if !ok || e.Limits == nil {
		return workspace.Limits{}, 0
	}
	return workspace.Limits{MemoryMiB: e.Limits.MemoryMiB, CPUs: e.Limits.CPUs, PIDs: e.Limits.PIDs, DiskGiB: e.Limits.DiskGiB}, e.Limits.MaxRuns
}
