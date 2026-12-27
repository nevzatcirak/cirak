package main

import (
	"context"
	"errors"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// LIMITS-FORM (task #2030, ADR-022 A2 section 5.1): the reader of the console's project pages. It reads the project registry and the template the limits are checked against; it writes
// nothing (the form's POST goes through the gate to the projects socket, where projectLimitsCheck decides).

type projectPages struct {
	reg      interface{ List() []projects.Entry }
	tpls     *workspace.Templates
	template string // workspace.default_template
	hostMiB  int
	formOn   bool
	// workspaces lists a project's workspaces with their agents for its page (SHARE-2); nil lists none.
	workspaces func(ctx context.Context, project string) []dashboard.ProjectWorkspaceRow
}

// projectPagesSource is nil without a projects registry or a workspace runtime (no docker provider: there is no container to limit, so the pages do not exist).
func projectPagesSource(env func(string) string, pw *projectsWiring, rt *workspaceRuntime) dashboard.ProjectPagesSource {
	if pw == nil || pw.reg == nil || rt == nil || rt.templates == nil {
		return nil
	}
	pp := &projectPages{reg: pw.reg, tpls: rt.templates, template: rt.defaultTemplate, hostMiB: rt.hostMemoryMiB,
		formOn: limitsFormOn(env(console.EnvProjectsSocket), pw.reg.Writable(), projectLimitsCheck(rt) != nil)}
	if ens, prov := rt.Ensurer(), rt.Provider(); ens != nil && prov != nil { // SHARE-2: the agents of each project's workspaces
		pp.workspaces = func(ctx context.Context, project string) []dashboard.ProjectWorkspaceRow {
			return ens.projectWorkspaces(ctx, project, prov.AgentRunning)
		}
	}
	return pp
}

// ProjectPages implements dashboard.ProjectPagesSource.
func (p *projectPages) ProjectPages(ctx context.Context) (dashboard.ProjectPagesModel, error) {
	return p.build(ctx, "", false)
}

// ProjectPagesOf implements dashboard.ProjectOneSource: the model with the workspaces and agents of the one project asked for, and of no other (the list page asks for none).
func (p *projectPages) ProjectPagesOf(ctx context.Context, name string) (dashboard.ProjectPagesModel, error) {
	return p.build(ctx, name, true)
}

// build is the model; the workspaces of a project are read only when withWS and the project is `only`.
func (p *projectPages) build(ctx context.Context, only string, withWS bool) (dashboard.ProjectPagesModel, error) {
	if p == nil || p.reg == nil || p.tpls == nil {
		return dashboard.ProjectPagesModel{}, errors.New("projects unreadable")
	}
	var tpl workspace.Template
	m := dashboard.ProjectPagesModel{HostMemoryMiB: p.hostMiB, FormOn: p.formOn}
	if t, ok := p.tpls.Lookup(p.template); ok && p.template != "" {
		tpl, m.Template = t, p.template
	}
	own, ceil := workspace.TemplateLimits(tpl), tpl.Ceilings()
	for _, e := range p.reg.List() {
		row := dashboard.ProjectPageRow{Name: e.Name, Remote: e.Remote, State: e.State}
		vals := [6]int{own.MemoryMiB, own.CPUs, own.PIDs, own.DiskGiB, tpl.RunsLimit(), 1} // agents at once: the template's value (its max_runs or the default) unless the project sets one; workspaces: 1 (D136)
		ceils := [6]int{ceil.MemoryMiB, ceil.CPUs, ceil.PIDs, ceil.DiskGiB, projects.MaxLimitRuns, projects.MaxLimitWorkspaces}
		set := [6]bool{}
		if l := e.Limits; l != nil {
			for i, v := range [6]int{l.MemoryMiB, l.CPUs, l.PIDs, l.DiskGiB, l.MaxRuns, l.MaxWorkspaces} {
				if v > 0 {
					vals[i], set[i] = v, true
				}
			}
		}
		for i := range row.Limits {
			row.Limits[i] = dashboard.ProjectLimit{Value: vals[i], FromProject: set[i], Ceiling: ceils[i]}
		}
		if p.workspaces != nil && withWS && e.Name == only {
			row.Workspaces = p.workspaces(ctx, e.Name)
		}
		m.Rows = append(m.Rows, row)
	}
	return m, nil
}

// limitsFormOn: the form is offered only where its POST can work: the projects socket is configured (the gate has the template), this process writes the registry (the socket is opened) and
// the Bridge can check a value (a limits checker exists).
func limitsFormOn(socket string, writer, checker bool) bool { return socket != "" && writer && checker }
