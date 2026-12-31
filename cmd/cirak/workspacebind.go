package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"sort"
	"time"

	"github.com/nevzatcirak/cirak/internal/audit"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/lifecycle"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/security"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/seed"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// ADR-022 A1 WP1 (task #1810, D114, D117): the wiring of the workspace of a cloned project. The rules are internal/wsbind's; the ensurer makes the workspace; this file joins them to
// create_session (mcp.Bindings), to the run-time directory check of the Claude harness, and to the audit.

// projectBindings is mcp.Bindings over the binding rules: create_session asks it, at every call, whether a root that is not a configured lifecycle root is the root of a project's workspace.
type projectBindings struct {
	b   *wsbind.Binder
	tpl string // workspace.default_template: the template of a NEW binding; "" refuses one
}

// Bound answers for a root directly under projects.clone_root. A workspace bound there that is admitted now is returned with its own template; a project that has no workspace yet is
// returned with the operator's default template when it passes the rules of a binding; anything that fails is a closed word and nothing is started.
func (p projectBindings) Bound(ctx context.Context, root string) (lifecycle.Root, bool, string) {
	name, ok := p.b.NameOf(root)
	if !ok {
		return lifecycle.Root{}, false, ""
	}
	r := lifecycle.Root{Path: root, Modes: []string{lifecycle.ModeCreate, lifecycle.ModeArchive}, MaxSessions: lifecycle.DefaultMaxSessions, MaxDepth: lifecycle.BoundRootMaxDepth, Bound: true}
	rec, err := p.b.Lookup(ctx, root)
	switch {
	case err == nil:
		r.Template = rec.Template
		return r, true, ""
	case errors.Is(err, wsbind.ErrNotBound):
		if _, err := p.b.Resolve(name); err != nil {
			return lifecycle.Root{}, true, wsbind.ReasonOf(err)
		}
		if p.tpl == "" {
			return lifecycle.Root{}, true, ReasonNotBound
		}
		r.Template = p.tpl
		return r, true, ""
	case ctx.Err() != nil:
		return lifecycle.Root{}, true, wsbind.ReasonUnavailable
	}
	return lifecycle.Root{}, true, wsbind.ReasonOf(err)
}

// ProjectRoot is the root of a project's workspace: <projects.clone_root>/<name>, built from a valid name.
func (p projectBindings) ProjectRoot(name string) (string, bool) {
	r, err := p.b.RootOf(name)
	return r, err == nil
}

var _ mcp.Bindings = projectBindings{}

// projectLister is the part of the projects registry the catalog list needs.
type projectLister interface {
	List() []projects.Entry
	wsbind.Registry
}

// chatProjects is mcp.ProjectOpenLister (ADR-022 A1 WP3): the projects Chat may name, as a name and `bound` (a workspace is bound and admitted now) or `bindable` (cloned, no workspace
// yet, and workspace.default_template is set so a create can make one). A project whose binding is inert, or that is not cloned, is not listed. It reads the registry and the records at
// each call and returns nothing else.
type chatProjects struct {
	b   *wsbind.Binder
	reg projectLister
	tpl string
	// wired says whether a new bound workspace can be made at all (the ensurer's seederWired); nil is "no": a project is not offered as bindable that the build would refuse
	wired func() bool
	// agentsOf lists the agents of a bound workspace (SHARE-1, ADR-022 A2 section 6): name, container directory, and whether a run holds a slot in it; nil lists none.
	agentsOf func(rec workspace.Record) []mcp.CatalogAgent
	// roomOf is a workspace's memory limit and agents at once (MEMORY-GATE, D224 (4)); nil, or false, tells neither.
	roomOf func(ctx context.Context, id workspace.ID) (memMiB, runs int, ok bool)
	// sizes reads a project's own values and max_runs, templates the templates (RESOURCES-BY-JOB): the project's ceiling and where each workspace's values come from; nil tells neither.
	sizes interface {
		ProjectLimits(string) (workspace.Limits, int)
	}
	templates *workspace.Templates
}

// ceilingOf is a project's ceiling under the template, for list_catalog (RESOURCES-BY-JOB); nil without sizes or a known template.
func (c chatProjects) ceilingOf(project, template string) *mcp.CatalogCeiling {
	if c.sizes == nil || c.templates == nil {
		return nil
	}
	tpl, ok := c.templates.Lookup(template)
	if !ok {
		return nil
	}
	own, runs := c.sizes.ProjectLimits(project)
	l, n := tpl.Ceiling(own, runs)
	return &mcp.CatalogCeiling{MemoryMiB: l.MemoryMiB, CPUs: l.CPUs, Agents: n, DiskGiB: l.DiskGiB}
}

// sizeWords are a workspace's CPUs, disk and where its values come from (chosen, project, template), from its record; nothing for a record without limits.
func (c chatProjects) sizeWords(cw *mcp.CatalogWorkspace, rec workspace.Record) {
	if c.sizes == nil || rec.Limits.IsZero() {
		return
	}
	cw.CPUs, cw.DiskGiB, cw.ResourcesFrom = rec.Limits.CPUs, rec.Limits.DiskGiB, "template"
	if own, runs := c.sizes.ProjectLimits(rec.Binding.Project); !own.IsZero() || runs > 0 {
		cw.ResourcesFrom = "project"
	}
	if !rec.Chosen.IsZero() {
		cw.ResourcesFrom = "chosen"
	}
}

func (c chatProjects) ChatProjects(ctx context.Context) []mcp.CatalogProject {
	var out []mcp.CatalogProject
	for _, e := range c.reg.List() {
		if projects.ValidName(e.Name) != nil || ctx.Err() != nil {
			continue
		}
		root, err := c.b.RootOf(e.Name)
		if err != nil {
			continue
		}
		switch _, err := c.b.Lookup(ctx, root); {
		case err == nil:
			p := mcp.CatalogProject{Name: e.Name, State: "bound"}
			if c.agentsOf != nil {
				// every workspace of the project by its name (SPLIT-1, A2 section 6): `main` first, then the other names in order; a name whose record is not admitted is not listed
				all, _ := c.b.LookupAll(ctx, root)
				sort.SliceStable(all, func(i, j int) bool {
					if (all[i].Binding.Workspace == "") != (all[j].Binding.Workspace == "") {
						return all[i].Binding.Workspace == ""
					}
					return all[i].Binding.Workspace < all[j].Binding.Workspace
				})
				for _, rec := range all {
					if c.b.Admit(rec) == nil {
						cw := mcp.CatalogWorkspace{Name: rec.Binding.Name(), State: string(rec.Status), Agents: c.agentsOf(rec)}
						if c.roomOf != nil {
							if m, n, ok := c.roomOf(ctx, rec.ID); ok {
								cw.MemoryMiB, cw.AgentsAtOnce = m, n
							}
						}
						c.sizeWords(&cw, rec)
						p.Workspaces = append(p.Workspaces, cw)
					}
				}
				if len(all) > 0 {
					p.Ceiling = c.ceilingOf(e.Name, all[0].Template) // main's template: a further workspace is made of the same (A2 3.1)
				}
			}
			out = append(out, mcp.CleanCatalogProject(p))
		case errors.Is(err, wsbind.ErrNotBound):
			// bindable means a create would make the workspace: a default template, and a seeder wired (review #1870 P3-1), else the list would offer what the build refuses
			if _, err := c.b.Resolve(e.Name); err == nil && c.tpl != "" && c.wired != nil && c.wired() {
				out = append(out, mcp.CleanCatalogProject(mcp.CatalogProject{Name: e.Name, State: "bindable", Ceiling: c.ceilingOf(e.Name, c.tpl)}))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// setBindings turns the workspaces of cloned projects on, for create_session and for the ensurer. It is called once, after the projects registry is open. A nil binder, runtime or
// create tool changes nothing: a root that is not configured stays refused.
func (w *lifecycleWiring) setBindings(rt *workspaceRuntime, b *wsbind.Binder, maxProjects int, sd *workspaceSeeder) {
	if w == nil || w.create == nil || rt == nil || rt.Ensurer() == nil || b == nil {
		return
	}
	rt.Ensurer().useBindings(b, rt.defaultTemplate, maxProjects, "chat", bindAuditLine) // create_session is the only caller today: Chat
	rt.Ensurer().setSeeder(sd)
	w.create.SetBindings(projectBindings{b: b, tpl: rt.defaultTemplate})
	w.archive.SetBindings(projectBindings{b: b, tpl: rt.defaultTemplate}) // WP4
}

// projectSeeder is the seeder of the process (ADR-022 A1 WP2, JOIN-SEED): the real git run directly (no shell), the Bridge's own private git homes under the registry directory, the
// clone size bound of projects.clone_max_bytes, the Docker provider's proof that a container never ran. nil when a part is missing (no provider, no git): then nothing can be seeded and
// seederWired is false. The source of a seed is never set here: it is the admitted binding.
func projectSeeder(rt *workspaceRuntime, cfg *projects.Config, gitPath string, uid int) *workspaceSeeder {
	if rt != nil && cfg != nil && gitPath != "" && uid >= 0 && rt.store != nil {
		if kp, ok := rt.Provider().(*kubeProvider); ok { // K8S-6 (D197): the clone streams into the pod, the marker is the registry's
			rf := projects.NewRefresher(cfg, &projects.ExecRunner{Path: gitPath})
			return kubeSeeder(rt.store, kp, cfg.CloneMaxBytes, rt.state, func(ctx context.Context, name string, rem projects.Remote) (time.Duration, error) {
				age, err := rf.Refresh(ctx, name, rem)
				if err != nil {
					return age, err
				}
				return 0, nil
			})
		}
	}
	if rt == nil || seedProbeOf(rt.Provider()) == nil || cfg == nil || gitPath == "" || uid < 0 {
		return nil
	}
	s := &seed.Seeder{Git: &seed.ExecGit{ExecRunner: projects.ExecRunner{Path: gitPath}}, HomeDir: cfg.RegistryDir, MaxBytes: cfg.CloneMaxBytes, BridgeUID: uint32(uid)}
	// WP5 (ADR-033 A1): the refresh of the Bridge's clone before the first seed, by the same git, in the same private environment as the clone, bound by the same timeout and size.
	rf := projects.NewRefresher(cfg, &projects.ExecRunner{Path: gitPath})
	refresh := func(ctx context.Context, name string, rem projects.Remote) (time.Duration, error) {
		age, err := rf.Refresh(ctx, name, rem)
		if err != nil {
			return age, err // a *projects.Error: its Reason is a closed word
		}
		return 0, nil
	}
	// SHARE-1 (ADR-022 A2 slice 3, D139): a workspace made now has the layout 2, and more agents are copied into it; one made before keeps the layout 1 (no layout file).
	prov := seedProbeOf(rt.Provider())
	return &workspaceSeeder{seed: s.Seed, neverStarted: prov.NeverStarted, seeded: seed.Seeded, refresh: refresh,
		layout2: true, layout: seed.Layout, agents: seed.Agents, workNames: seed.WorkNames, addAgent: s.AddAgent, space: prov.CheckSpaceOf}
}

// bindAuditLine is the `workspace_bind` line: the project's registry name, the template and who asked. Never a path, a URL or a value.
func bindAuditLine(ctx context.Context, project, template, origin string) error {
	return audit.Default().Write(ctx, audit.Fields{"tool": "workspace_bind", "project": project, "template": template, "origin": origin})
}

// boundWorkspaceCheck wraps the Policy's run-time directory check of a workspace session (D101 item 1) for the root of a project's workspace. The Policy knows only the approved roots;
// the clone root is under none of them, so a bound workspace's sessions would be refused at every run. The Policy answers first; a root it does not allow is allowed only when the
// session gate and the relative path pass and the binding rules admit the root right now (the record, the registry, the remote, the directory identity).
func boundWorkspaceCheck(policy *security.Policy, admit func(ctx context.Context, root string) bool) claudewire.WorkspaceRootCheckFunc {
	return func(ctx context.Context, id, root, rel string) (bool, error) {
		ok, err := policy.AllowsWorkspace(ctx, id, root, rel)
		if ok || err != nil {
			return ok, err
		}
		return policy.AllowsBoundWorkspace(ctx, id, root, rel, admit), nil
	}
}

// admitsBound is the admission of the run-time check: a record bound at root, admitted now.
func admitsBound(b *wsbind.Binder) func(ctx context.Context, root string) bool {
	return func(ctx context.Context, root string) bool {
		rec, err := b.Lookup(ctx, root)
		return err == nil && rec.Binding.Bound() && rec.Status != workspace.StatusDeleted && rec.Status != workspace.StatusFailed
	}
}

// wireProjectBindings joins the workspaces of cloned projects to the process (ADR-022 A1 WP1): the binding rules over the projects registry and the workspace records, the
// create_session admission, the ensurer, and the run-time directory check of the Claude harness. It does nothing without projects, a workspace runtime or the create tool, and in
// the two-user mode the harness keeps refusing a workspace root it does not know.
func wireProjectBindings(lc *lifecycleWiring, rt *workspaceRuntime, pw *projectsWiring, claude *claudewire.Harness, policy *security.Policy) {
	if lc == nil || rt == nil || pw == nil || pw.cfg == nil || pw.reg == nil || rt.Registry() == nil {
		return
	}
	b := wsbind.New(pw.cfg.CloneRoot, pw.cfg.RemoteAllow, pw.reg, rt.Registry(), nil)
	git, _ := exec.LookPath("git") // an absent git leaves no seeder: a project's workspace is then refused `seeder_not_wired`, never made empty
	lc.setBindings(rt, b, pw.cfg.MaxProjects, projectSeeder(rt, pw.cfg, git, os.Getuid()))
	rt.Ensurer().setProjectLimits(registryLimits(pw.reg))                      // LIMITS-1: a project's console limits go into the Create of its workspace
	rt.Ensurer().setSizes(workspaceSizes(registrySizes{pw.reg}, rt.templates)) // RESOURCES-BY-JOB: Chat's choice for a new workspace, under the project's ceiling
	if t := tunerOf(rt.Provider()); t != nil {
		t.SetWantedLimits(wantedLimits(pw.reg, rt.templates)) // LIMITS-2: and into a start of one that exists (a lower memory), the console's change reaches a running one through limitsApplier
		t.SetProjectRuns(registryRuns(pw.reg))                // its max_runs is read at each run (task #2044): a change counts at the next run, in the same container
	}
	rt.Ensurer().setProjectMaxWorkspaces(registryMaxWorkspaces(pw.reg)) // D136 (SPLIT-1): the number of workspaces is read at each create of a new name
	pw.room = newBridgeRoom(rt, b)                                      // ROOM (D222): list_projects, onboard_repository and list_catalog say the room before a session is opened
	if lc.catalog != nil {
		var running func(workspace.ID, string) bool // a provider without the agents' slots tells none running
		if ar := agentRunningOf(rt.Provider()); ar != nil {
			running = ar.AgentRunning
		}
		var room func(context.Context, workspace.ID) (int, int, bool) // a provider without a room tells no memory (MEMORY-GATE)
		if ro, ok := rt.Provider().(roomer); ok {
			room = ro.RoomOf
		}
		lc.catalog.Projects = chatProjects{b: b, reg: pw.reg, tpl: rt.defaultTemplate, wired: rt.Ensurer().seederWired, agentsOf: rt.Ensurer().catalogAgents(running), roomOf: room,
			sizes: registrySizes{pw.reg}, templates: rt.templates}
	}
	if claude != nil && claude.RootAdmission() && policy != nil {
		claude.SetWorkspaceRootCheck(boundWorkspaceCheck(policy, admitsBound(b)))
	}
}

// registryRuns reads a project's max_runs from the registry at each call: 0 is "not set", and the template's value then counts.
func registryRuns(reg interface {
	Get(name string) (projects.Entry, bool)
}) func(string) int {
	return func(name string) int {
		if e, ok := reg.Get(name); ok && e.Limits != nil {
			return e.Limits.MaxRuns
		}
		return 0
	}
}

// registryMaxWorkspaces reads a project's number of workspaces from the registry at each call (D136): 0 is "not set", which the ensurer takes as 1.
func registryMaxWorkspaces(reg interface {
	Get(name string) (projects.Entry, bool)
}) func(string) int {
	return func(name string) int {
		if e, ok := reg.Get(name); ok && e.Limits != nil {
			return e.Limits.MaxWorkspaces
		}
		return 0
	}
}

// registryLimits reads a project's limits from the registry at each call; a project without any gives the zero value, which a Create takes as "the template's own".
func registryLimits(reg interface {
	Get(name string) (projects.Entry, bool)
}) func(string) workspace.Limits {
	return func(name string) workspace.Limits {
		e, ok := reg.Get(name)
		if !ok || e.Limits == nil {
			return workspace.Limits{}
		}
		return workspace.Limits{MemoryMiB: e.Limits.MemoryMiB, CPUs: e.Limits.CPUs, PIDs: e.Limits.PIDs, DiskGiB: e.Limits.DiskGiB}
	}
}
