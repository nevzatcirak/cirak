package main

import (
	"context"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// LIMITS-1 (ADR-022 A2 sections 5.1 and 5.4, D139 DQ-9 and DQ-10): what the Bridge checks before the console's limits of a project are stored. They are checked together, as a whole, before
// any is kept: each against the ceiling of the template the project's workspaces are made from (workspace.default_template, the code's bound when the template names none), and the
// memory against workspace.host_memory_mib with every running workspace of every project counted, the project's own at the new value.

type limitsPolicy struct {
	templates *workspace.Templates
	template  string // workspace.default_template
	hostMiB   int    // workspace.host_memory_mib, or the default read at start-up; 0 = not checked
	records   func(context.Context) ([]workspace.Record, error)
}

func (p limitsPolicy) check(project string, l projects.Limits) *projects.LimitsRefusal {
	if p.templates == nil || p.template == "" || p.records == nil {
		return &projects.LimitsRefusal{Reason: "no_template"}
	}
	tpl, ok := p.templates.Lookup(p.template)
	if !ok {
		return &projects.LimitsRefusal{Reason: "no_template"}
	}
	for _, f := range []struct {
		name       string
		got, bound int
	}{{"memory_mib", l.MemoryMiB, projects.MinLimitMemoryMiB}, {"pids", l.PIDs, projects.MinLimitPIDs}} {
		if f.got != 0 && f.got < f.bound { // 0 is "the template's own"; anything else under the floor is a workspace that cannot work (FIX-2022-2)
			return &projects.LimitsRefusal{Reason: "below_floor", Field: f.name, Limit: f.bound}
		}
	}
	ceil := tpl.Ceilings()
	for _, f := range []struct {
		name        string
		want, bound int
	}{{"memory_mib", l.MemoryMiB, ceil.MemoryMiB}, {"cpus", l.CPUs, ceil.CPUs}, {"pids", l.PIDs, ceil.PIDs}, {"disk_gib", l.DiskGiB, ceil.DiskGiB}} {
		if f.want > f.bound {
			return &projects.LimitsRefusal{Reason: "over_ceiling", Field: f.name, Limit: f.bound}
		}
	}
	eff, err := tpl.Effective(workspace.Limits{MemoryMiB: l.MemoryMiB, CPUs: l.CPUs, PIDs: l.PIDs, DiskGiB: l.DiskGiB})
	if err != nil {
		return &projects.LimitsRefusal{Reason: "bad_value"}
	}
	if p.hostMiB <= 0 {
		return nil
	}
	recs, err := p.records(context.Background())
	if err != nil {
		return &projects.LimitsRefusal{Reason: "bad_value"}
	}
	// the sum after the change: every other running workspace as it is, the project's running ones at the new value (one, when none of them runs: the workspace that will start)
	other, cur, mine := 0, 0, 0
	for _, r := range recs {
		if r.Status != workspace.StatusRunning {
			continue
		}
		m := r.Limits.MemoryMiB
		if m == 0 {
			if t, ok := p.templates.Lookup(r.Template); ok {
				m = t.MemoryMiB
			}
		}
		cur += m
		if r.Binding.Project == project {
			mine++
		} else {
			other += m
		}
	}
	if mine == 0 {
		mine = 1
	}
	need := other + mine*eff.MemoryMiB
	if need > p.hostMiB && need > cur { // a change that raises the sum past the bound; one that lowers it is never refused for a sum it already had
		return &projects.LimitsRefusal{Reason: "host_full", Limit: p.hostMiB, Need: need}
	}
	return nil
}

// projectLimitsCheck is the check the projects socket's limits route is given: nil without a workspace runtime (no docker provider: there is no container to limit, so the route is
// `limits_disabled`, never a value stored that nothing would apply).
func projectLimitsCheck(rt *workspaceRuntime) projects.LimitsChecker {
	if rt == nil || rt.templates == nil || rt.registry == nil {
		return nil
	}
	p := limitsPolicy{templates: rt.templates, template: rt.defaultTemplate, hostMiB: rt.hostMemoryMiB, records: rt.registry.List}
	return p.check
}
