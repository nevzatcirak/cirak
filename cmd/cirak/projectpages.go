package main

import (
	"context"
	"errors"
	"github.com/nevzatcirak/cirak/internal/cleanup"
	"time"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// LIMITS-FORM (task #2030, ADR-022 A2 section 5.1): the reader of the console's project pages. It reads the project registry and the template the limits are checked against; it writes
// nothing (the form's POST goes through the gate to the projects socket, where projectLimitsCheck decides).

type projectPages struct {
	reg interface{ List() []projects.Entry }
	// work (LIMITS-IN-CONSOLE, D228) says how long agents work for the whole Cirak: the common value the console set and what a run has when none is set; nil: the Bridge does not say.
	work     func() *dashboard.WorkPage
	tpls     *workspace.Templates
	template string // workspace.default_template
	hostMiB  int
	formOn   bool
	// archiveOn (AGENT-ARCHIVE-BTN): the page may offer the archive of an agent: the console's workspaces socket is configured with its manager, and the Bridge has an artifact directory
	archiveOn bool
	// removeOn (PROJECT-REMOVE): the page of a project links to the page that removes it: the projects socket is configured and this process writes the registry
	removeOn bool
	// workspaces lists a project's workspaces with their agents for its page (SHARE-2); nil lists none.
	workspaces func(ctx context.Context, project string) []dashboard.ProjectWorkspaceRow
	// held counts what a project holds for the Projects list (CONSOLE-LIVE-28): the workspaces and their agents, read without their rows; nil counts none.
	held func(ctx context.Context, project string) *dashboard.ProjectHeld
	// use reads the use of one project's running workspaces (LIMITS-2); nil: the page shows none
	use func(ctx context.Context, project string) (dashboard.ProjectUse, error)
	// sw is the console's store of the publishing switches and of the token form (PUB-3); nil where publishing is not on. registryDir is where the project's record of publications is read from.
	sw          *publish.Switches
	readKey     func() *dashboard.ReadKeyPage // the state of the key for reading private projects (CLONE-KEY); nil: the page has no row
	registryDir string
	// cleanup is the service of the requests from Chat to clean up (CLEAN-UP-REQUEST); nil: there are none, and the page asks for nothing.
	cleanup *cleanup.Service
	// lines reads one file's changed lines of a waiting request to merge from GitHub (CHANGED-LINES-1); nil where publishing is not on. allow is the remote allow-list of the registry.
	lines *publish.LinesReader
	allow []string
	// own reads one file's lines of an agent's own copy inside its running container (CHANGED-LINES-2, way A); nil without the docker provider. owner says the workspace is the project's.
	own   func(ctx context.Context, id workspace.ID, dir, path string) docker.LinesOut
	owner func(ctx context.Context, id workspace.ID) (string, bool)
	// archived lists a project's archived agents from workspace.artifact_dir (ARCHIVE-PAGES); nil without an artifact directory.
	archived func(ctx context.Context, project string) ([]dashboard.ArchivedAgent, error)
}

// projectPagesSource is nil without a projects registry or a workspace runtime (no docker provider: there is no container to limit, so the pages do not exist).
func projectPagesSource(env func(string) string, pw *projectsWiring, rt *workspaceRuntime) dashboard.ProjectPagesSource {
	if pw == nil || pw.reg == nil || rt == nil || rt.templates == nil {
		return nil
	}
	p := &projectPages{reg: pw.reg, tpls: rt.templates, template: rt.defaultTemplate, hostMiB: rt.hostMemoryMiB,
		formOn: limitsFormOn(env(console.EnvProjectsSocket), pw.reg.Writable(), projectLimitsCheck(rt) != nil)}
	p.sw, p.registryDir = newPublishSwitches(env, pw.cfg), pw.cfg.RegistryDir
	p.readKey = readKeyPage(pw, env(console.EnvProjectsSocket) != "")
	if p.sw != nil { // the same token reader and GitHub client as the merge card's click, for the read of the person's click only
		cfg := publishConfig(env, pw.cfg)
		p.lines, p.allow = publish.NewLinesReader(pw.cfg.RegistryDir, publish.MergeTokenReader(func() publish.Config { return cfg }), publish.NewGitHub()), pw.cfg.RemoteAllow
	}
	p.cleanup = pw.cleanup
	p.work = workPageOf(env, pw.reg)
	p.archiveOn = agentArchiveOn(env, rt)
	if dir, reg := rt.artifactDir, rt.Registry(); dir != "" && reg != nil {
		p.archived = func(ctx context.Context, project string) ([]dashboard.ArchivedAgent, error) {
			return archivedAgents(ctx, dir, reg.List, project)
		}
	}
	p.removeOn = removeOnFor(env(console.EnvProjectsSocket) != "", pw)
	if u := useReaderOf(rt.Provider()); u != nil && rt.Registry() != nil {
		p.use = func(ctx context.Context, project string) (dashboard.ProjectUse, error) {
			return projectUse(ctx, project, rt.templates, rt.Registry().List, u.Usage)
		}
	}
	if lines, reg := agentLinesOf(rt.Provider()), rt.Registry(); lines != nil && reg != nil { // CHANGED-LINES-2: the agent's own copy, read in its container, never started for it
		p.own = lines.AgentLines
		p.owner = func(ctx context.Context, id workspace.ID) (string, bool) {
			rec, err := reg.Get(ctx, id)
			return rec.Binding.Project, err == nil && rec.Binding.Project != ""
		}
	}
	if ens := rt.Ensurer(); ens != nil {
		p.held = ens.projectHeld
	}
	if ens, prov := rt.Ensurer(), agentRunningOf(rt.Provider()); ens != nil && prov != nil { // SHARE-2: the agents of each project's workspaces
		p.workspaces = func(ctx context.Context, project string) []dashboard.ProjectWorkspaceRow {
			return ens.projectWorkspaces(ctx, project, prov.AgentRunning)
		}
	}
	return p
}

// projectUseTimeout bounds the reading of the use for one page: one sample of each running workspace of the project.
const projectUseTimeout = 6 * time.Second

// ProjectUse implements dashboard.ProjectUseSource: the use of the project's running workspaces against the limits their containers were given (the recorded ones).
func (p *projectPages) ProjectUse(ctx context.Context, name string) (dashboard.ProjectUse, error) {
	if p == nil || p.use == nil {
		return dashboard.ProjectUse{}, errors.New("use unreadable")
	}
	ctx, cancel := context.WithTimeout(ctx, projectUseTimeout)
	defer cancel()
	return p.use(ctx, name)
}

// projectUse sums one sample of every running workspace of the project; a workspace that does not run is not counted, and a sample that fails fails the whole reading (the page says so, never
// a partial number as if it were the whole).
func projectUse(ctx context.Context, project string, ts *workspace.Templates, list func(context.Context) ([]workspace.Record, error), usage func(context.Context, workspace.ID) (docker.Usage, bool, error)) (dashboard.ProjectUse, error) {
	var out dashboard.ProjectUse
	recs, err := list(ctx)
	if err != nil {
		return out, err
	}
	for _, r := range recs {
		if r.Binding.Project != project {
			continue
		}
		u, ok, err := usage(ctx, r.ID)
		if err != nil {
			return dashboard.ProjectUse{}, err
		}
		if !ok {
			continue
		}
		lim := r.Limits
		if lim.IsZero() && ts != nil { // a record from before limits were recorded: its template's values are what its container was made with
			if t, found := ts.Lookup(r.Template); found {
				lim = workspace.TemplateLimits(t)
			}
		}
		out.Running++
		out.MemoryMiB += u.MemoryMiB
		out.PIDs += u.PIDs
		out.MemoryLimit += lim.MemoryMiB
		out.PIDsLimit += lim.PIDs
	}
	return out, nil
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
	m := dashboard.ProjectPagesModel{HostMemoryMiB: p.hostMiB, FormOn: p.formOn, ArchiveOn: p.archiveOn, RemoveOn: p.removeOn, Publish: p.publishPage()}
	if p.readKey != nil {
		m.ReadKey = p.readKey()
	}
	if p.work != nil {
		m.Work = p.work()
	}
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
			row.Work = dashboard.ProjectWork{Steps: l.MaxSteps, Hours: l.MaxHours}
			for i, v := range [6]int{l.MemoryMiB, l.CPUs, l.PIDs, l.DiskGiB, l.MaxRuns, l.MaxWorkspaces} {
				if v > 0 {
					vals[i], set[i] = v, true
				}
			}
		}
		memDefault := 0 // MEMORY-GATE (D224 (2)): without a max_runs of the template, agents at once follows the memory in force (the project's, else the template's)
		if tpl.MaxRuns < 1 {
			memDefault = tpl.RunsLimitFor(vals[0])
			if !set[4] {
				vals[4] = memDefault
			}
		}
		for i := range row.Limits {
			row.Limits[i] = dashboard.ProjectLimit{Value: vals[i], FromProject: set[i], Ceiling: ceils[i]}
		}
		row.Limits[4].MemoryDefault = memDefault
		if p.workspaces != nil && withWS && e.Name == only {
			row.Workspaces = p.workspaces(ctx, e.Name)
		}
		if withWS && e.Name == only {
			row.Publish = p.projectPublish(e.Name, e.Remote)
		}
		if p.held != nil && !withWS {
			row.Held = p.held(ctx, e.Name)
		}
		row.PublishOn = p.projectOn(e.Name)
		m.Merges = append(m.Merges, p.pendingMerges(e.Name, e.Remote)...)
		m.Rows = append(m.Rows, row)
	}
	m.Cleanups = cleanupAsks(ctx, p.cleanup) // read afresh each time the page is built: the facts, and the fall of what changed
	return m, nil
}

// agentArchiveOn says the archive of an agent can work from the page: the workspaces socket and its manager (the switch of the workspace page's buttons) and an artifact directory the
// provider accepts (the export's home; without it every archive is refused).
func agentArchiveOn(env func(string) string, rt *workspaceRuntime) bool {
	return workspaceClearOn(env, rt) && rt.artifactDir != ""
}

// limitsFormOn: the form is offered only where its POST can work: the projects socket is configured (the gate has the template), this process writes the registry (the socket is opened) and
// the Bridge can check a value (a limits checker exists).
func limitsFormOn(socket string, writer, checker bool) bool { return socket != "" && writer && checker }

// publishPage is what the console tells of publishing on this Bridge (PUB-3): nil where publishing is not on. A state that cannot be read is said so (Problem) and no switch is offered.
func (p *projectPages) publishPage() *dashboard.PublishPage {
	if p == nil || p.sw == nil {
		return nil
	}
	st, err := p.sw.Status()
	if err != nil {
		return &dashboard.PublishPage{Problem: true}
	}
	return &dashboard.PublishPage{OperatorOn: st.OperatorOn, SameUser: p.sw.SameUser, SameUserStated: st.SameUserStated, TokenSet: st.TokenSet, TokenExpires: st.TokenExpires, TokenExpired: st.TokenExpired, TokenUnusable: st.TokenUnusable, TokenNotRegular: st.TokenNotRegular}
}

// projectPublish is one project's switch and its last publishes; nil where publishing is not on.
// projectOn says whether publishing is switched on for the project (CONSOLE-FIT-5: Settings' "On for cirak"); false where publishing is not on or the state cannot be read.
func (p *projectPages) projectOn(name string) bool {
	if p == nil || p.sw == nil {
		return false
	}
	v, err := p.sw.View(name)
	return err == nil && v.ProjectOn
}

func (p *projectPages) projectPublish(name, remote string) *dashboard.ProjectPublish {
	if p == nil || p.sw == nil {
		return nil
	}
	out := &dashboard.ProjectPublish{}
	v, err := p.sw.View(name)
	if err != nil {
		out.Problem = true
		return out
	}
	out.On = v.ProjectOn
	out.PublicOK = v.PublicOK
	out.OwnKey = v.OwnKey                     // PROJECT-KEY: the key this project publishes with
	if st, err := p.sw.Status(); err == nil { // MRG-2: the setting as the card shows it, and the last requests of the project
		out.Merge, out.MergeMethod = st.ProjectMerge[name], st.ProjectMergeMethod[name]
		k := st.ProjectKey[name]
		out.OwnKeyState = dashboard.ProjectKeyState{Set: k.Set, Repo: k.Repo, Expires: k.Expires, Expired: k.Expired, Unusable: k.Unusable}
	}
	if asks, err := publish.Asks(p.registryDir, name, time.Now()); err == nil {
		out.Asks = mergeAsksOf(name, asks)
	}
	rows, err := publish.ListPublished(p.registryDir, name, publish.MaxPublishedListed)
	if err != nil {
		out.Problem = true
		return out
	}
	for _, r := range rows {
		out.Published = append(out.Published, dashboard.PublishedRow{Workspace: r.Workspace, Agent: r.Agent, Commit: r.Commit, At: r.At, Branch: r.Branch, Pending: r.Pending})
	}
	return out
}

// pendingMerges are the requests of one project that wait for a person: only while merging is still set to ask for this repository and this token (the setting is read as a merge would read it).
func (p *projectPages) pendingMerges(name, remote string) []dashboard.ProjectMergeAsk {
	if p == nil || p.sw == nil || !p.formOn {
		return nil
	}
	if level, _, err := p.sw.MergeSetting(name, remote); err != nil || level != "ask" {
		return nil
	}
	asks, err := publish.Asks(p.registryDir, name, time.Now())
	if err != nil {
		return nil
	}
	var out []dashboard.ProjectMergeAsk
	for _, a := range mergeAsksOf(name, asks) {
		if a.State == "pending" {
			out = append(out, a)
		}
	}
	return out
}

func mergeAsksOf(project string, asks []publish.AskRecord) []dashboard.ProjectMergeAsk {
	out := make([]dashboard.ProjectMergeAsk, 0, len(asks))
	for _, a := range asks {
		out = append(out, dashboard.ProjectMergeAsk{Project: project, Request: a.ID, Workspace: a.Name, Agent: a.Agent, Title: a.Title, Head: a.Head, Org: a.Org, Repo: a.Repo, State: a.State,
			Word: a.Word, By: a.By, At: a.At, Expires: a.Expires, PR: a.PR, Files: a.Files})
	}
	return out
}

// ChangedLines is the dashboard's ChangedLinesSource (CHANGED-LINES-1): the project's remote as the registry has it now, and the reader's answer in the dashboard's shape. Nothing is logged.
func (p *projectPages) ChangedLines(ctx context.Context, q dashboard.ChangedLinesQuery) dashboard.ChangedLinesAnswer {
	if p == nil || p.lines == nil || p.reg == nil {
		return dashboard.ChangedLinesAnswer{Word: publish.LinesNoRequest}
	}
	var rem projects.Remote
	found := false
	for _, e := range p.reg.List() {
		if e.Name == q.Project {
			r, err := projects.ParseRemote(e.Remote, p.allow)
			rem, found = r, err == nil
			break
		}
	}
	if !found {
		return dashboard.ChangedLinesAnswer{Word: publish.LinesNoRequest}
	}
	r := p.lines.Lines(ctx, publish.LinesQuery{Project: q.Project, WorkspaceID: q.WorkspaceID, Agent: q.Agent, Request: q.Request, Path: q.Path, Remote: rem})
	return dashboard.ChangedLinesAnswer{Word: r.Word, Head: r.Head, Status: r.Status, Additions: r.Additions, Deletions: r.Deletions, Patch: r.Patch, Cut: r.Cut, Size: r.Size}
}

// AgentLines is the dashboard's AgentLinesSource (CHANGED-LINES-2): the workspace must be one of this project's, then the provider reads the copy in its container. Nothing is logged.
func (p *projectPages) AgentLines(ctx context.Context, q dashboard.AgentLinesQuery) dashboard.ChangedLinesAnswer {
	if p == nil || p.own == nil || p.owner == nil || !workspace.ValidID(q.WorkspaceID) {
		return dashboard.ChangedLinesAnswer{Word: docker.LinesFailed}
	}
	id := workspace.ID(q.WorkspaceID)
	if project, ok := p.owner(ctx, id); !ok || project != q.Project {
		return dashboard.ChangedLinesAnswer{Word: docker.LinesFailed}
	}
	r := p.own(ctx, id, q.Directory, q.Path)
	return dashboard.ChangedLinesAnswer{Word: r.Word, Head: r.Base, Patch: string(r.Patch), Cut: r.Cut}
}

// removeOnFor: the link to the removal of a project is offered only where its POST can work: the projects socket is configured and this process holds the registry for writing (it is the one that
// answers).
func removeOnFor(socket bool, pw *projectsWiring) bool {
	return socket && pw != nil && pw.reg != nil && pw.reg.Writable()
}

// readKeyPage is the state of the key for reading private projects for the page (CLONE-KEY); the value is never read. The form is offered only where its POST can work: the projects socket is
// configured and this process writes the registry (it holds the store).
func readKeyPage(pw *projectsWiring, socket bool) func() *dashboard.ReadKeyPage {
	if pw == nil || pw.cloneKeyView == nil {
		return nil
	}
	return func() *dashboard.ReadKeyPage {
		st := pw.cloneKeyView.Status()
		return &dashboard.ReadKeyPage{Set: st.Set, Expires: st.Expires, Expired: st.Expired, Unusable: st.Unusable, FormOn: socket && pw.cloneKey != nil}
	}
}

// workPageOf is the read of how long agents work (LIMITS-IN-CONSOLE): the registry's common value, and the value a run has when none is set (the configured limits, else 300 steps and 3 hours).
func workPageOf(env func(string) string, reg interface{ Common() projects.WorkLimits }) func() *dashboard.WorkPage {
	if reg == nil {
		return nil
	}
	steps, hours := builtWork(env)
	return func() *dashboard.WorkPage {
		c := reg.Common()
		return &dashboard.WorkPage{Steps: c.Steps, Hours: c.Hours, BuiltSteps: steps, BuiltHours: hours}
	}
}

// builtWork is how long a run that works has when the console set nothing: the same resolution the runner is configured with (setWorkLimits), hours rounded up for the page.
func builtWork(env func(string) string) (steps, hours int) {
	turns, runMax, _ := claudeLimits(env)
	wTurns, wRun, _, _, _ := claudeWorkerLimits(env)
	t, r, _ := containerWorkLimits(turns, runMax, wTurns, wRun, "")
	return t, int((r + time.Hour - 1) / time.Hour)
}

// ProjectWorkspacesOf implements dashboard.ProjectRowsSource (FIX-2859): the workspaces and agents of the named projects in one call. The registry is listed once, only to know which names are
// projects; nothing else of the model (publishing, merges, limits) is built, so a Home with many projects costs one read of each project's workspaces and no more.
func (p *projectPages) ProjectWorkspacesOf(ctx context.Context, names []string) map[string][]dashboard.ProjectWorkspaceRow {
	if p == nil || p.reg == nil || p.workspaces == nil {
		return nil
	}
	known := map[string]bool{}
	for _, e := range p.reg.List() {
		known[e.Name] = true
	}
	out := make(map[string][]dashboard.ProjectWorkspaceRow, len(names))
	for _, n := range names {
		if known[n] {
			out[n] = p.workspaces(ctx, n)
		}
	}
	return out
}
