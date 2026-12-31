package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// SPLIT-1 (task #2047, ADR-022 A2 slice 2, D128, D136): named workspaces of a project. `main` keeps the v1 id and an empty Binding.Workspace; a further name is the v2 id; the project
// may have as many as the person set in the console (1 by default); projects.max_projects counts projects, not names; several names share one root's lock and seed each on its own.

// The id of `main` is the v1 id of today, so every existing record is its project's main; a further name is the v2 digest of the Bridge, the root and the name, and its generations differ.
func TestTheIDOfMainIsTheV1IDAndAFurtherNameHasTheV2ID(t *testing.T) {
	root := seedProject
	if namedWorkspaceIDForGen("b1", root, "", 1) != workspaceIDFor("b1", root) || namedWorkspaceIDForGen("b1", root, "main", 1) != workspaceIDFor("b1", root) ||
		namedWorkspaceIDForGen("b1", root, "main", 3) != workspaceIDForGen("b1", root, 3) {
		t.Fatal("main is not the v1 id")
	}
	sum := sha256.Sum256([]byte("cirak-workspace-v2\x00b1\x00" + root + "\x00b"))
	want := workspace.ID("ws_" + strings.ToLower(idEnc.EncodeToString(sum[:16])))
	if got := namedWorkspaceIDForGen("b1", root, "b", 1); got != want {
		t.Fatalf("the id of b is %s, want the v2 digest %s", got, want)
	}
	seen := map[workspace.ID]bool{}
	for _, id := range []workspace.ID{workspaceIDFor("b1", root), want, namedWorkspaceIDForGen("b1", root, "b", 2), namedWorkspaceIDForGen("b1", root, "c", 1),
		namedWorkspaceIDForGen("b2", root, "b", 1), namedWorkspaceIDForGen("b1", root+"x", "b", 1)} {
		if seen[id] || !wsIDShape(id) {
			t.Errorf("id %s repeats or is not an id", id)
		}
		seen[id] = true
	}
}

func wsIDShape(id workspace.ID) bool {
	s := string(id)
	if len(s) != 29 || !strings.HasPrefix(s, "ws_") {
		return false
	}
	for _, c := range s[3:] {
		if !(c >= 'a' && c <= 'z' || c >= '2' && c <= '7') {
			return false
		}
	}
	return true
}

// D136: a project has one workspace until the person raises the number in the console; at the number a new name is refused with the number and where it is set; a name that exists is
// always served; a further name is its own workspace (its own id, record name, seed and directory).
func TestAFurtherWorkspaceIsMadeOnlyUpToTheProjectsNumberFromTheConsole(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	if _, id, _, err := r.e.workDirNamed(ctx, seedProject, "", "", ""); err != nil || id != workspaceIDFor("b1", seedProject) {
		t.Fatalf("main: %s %v", id, err)
	}
	_, _, _, err := r.e.workDirNamed(ctx, seedProject, "b", "", "")
	var full *workspacesFull
	if !errors.As(err, &full) || full.limit != 1 {
		t.Fatalf("a second name with no setting: %v, want workspace_names_full with 1", err)
	}
	we := (createWorkspaces{e: r.e}).refusal(err)
	var mwe *mcp.WorkspaceError
	if !errors.As(we, &mwe) || mwe.Reason != "workspace_names_full" || mwe.Limit != 1 {
		t.Fatalf("the Chat refusal: %#v", we)
	}
	if n := len(r.ws.byID); n != 1 {
		t.Fatalf("%d workspaces after a refusal, want 1", n)
	}
	// `main` by its name is the same workspace, never a new one
	if _, id, _, err := r.e.workDirNamed(ctx, seedProject, "main", "main", ""); err != nil || id != workspaceIDFor("b1", seedProject) {
		t.Fatalf("main by name: %s %v", id, err)
	}
	asked := ""
	r.e.setProjectMaxWorkspaces(func(p string) int { asked = p; return 2 })
	dir, id, got, err := r.e.workDirNamed(ctx, seedProject, "b", "", "")
	if err != nil || asked != "api" {
		t.Fatalf("b with 2 allowed: %v (asked %q)", err, asked)
	}
	if id != namedWorkspaceIDForGen("b1", seedProject, "b", 1) || dir != ensureState+"/"+string(id)+"/work/main" || got.agent != "main" || !got.created {
		t.Fatalf("b: %s %q %+v", id, dir, got)
	}
	if w := r.ws.byID[id]; w.Binding.Workspace != "b" || w.Binding.Project != "api" || w.Root != seedProject {
		t.Fatalf("b's record: %+v", w)
	}
	if q := r.reqs[len(r.reqs)-1]; q.Dir != ensureState+"/"+string(id) || q.Source != seedProject {
		t.Fatalf("b's seed: %+v", q)
	}
	_, _, _, err = r.e.workDirNamed(ctx, seedProject, "c", "", "")
	if !errors.As(err, &full) || full.limit != 2 {
		t.Fatalf("a third name with 2 allowed: %v", err)
	}
	// a lower number later never takes a workspace away: both names stay served
	r.e.setProjectMaxWorkspaces(func(string) int { return 1 })
	for _, n := range []string{"", "b"} {
		if _, _, _, err := r.e.workDirNamed(ctx, seedProject, n, "", ""); err != nil {
			t.Errorf("name %q after the number was lowered: %v", n, err)
		}
	}
}

// The planner's 2+2: two workspaces of one project, two agents in each, four directories, each agent in its own copy.
func TestTwoWorkspacesOfOneProjectWithTwoAgentsEach(t *testing.T) {
	r := newAgentRig(t)
	r.e.setProjectMaxWorkspaces(func(string) int { return 2 })
	ctx := context.Background()
	dirs := map[string]bool{}
	for _, name := range []string{"main", "main", "b", "b"} {
		dir, _, got, err := r.e.workDirNamed(ctx, seedProject, name, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if dirs[dir] {
			t.Fatalf("%s: the directory %s twice", name, dir)
		}
		dirs[dir] = true
		if got.layout != 2 {
			t.Fatalf("%s: layout %d", name, got.layout)
		}
	}
	m, b := ensureState+"/"+string(workspaceIDFor("b1", seedProject)), ensureState+"/"+string(namedWorkspaceIDForGen("b1", seedProject, "b", 1))
	for _, want := range []string{m + "/work/main", m + "/work/nightingale", b + "/work/main", b + "/work/nightingale"} {
		if !dirs[want] {
			t.Errorf("no session in %s (have %v)", want, dirs)
		}
	}
	if len(r.ws.byID) != 2 || len(r.reqs) != 2 || len(r.added) != 2 {
		t.Errorf("%d workspaces, %d seeds, %d copies; want 2, 2, 2", len(r.ws.byID), len(r.reqs), len(r.added))
	}
}

// A record found under a name's id must carry that name (and `main`'s none): another is a spec conflict, never used.
func TestARecordUnderANamesIDThatCarriesAnotherNameIsAConflict(t *testing.T) {
	r := newAgentRig(t)
	r.e.setProjectMaxWorkspaces(func(string) int { return 4 })
	id := namedWorkspaceIDForGen("b1", seedProject, "b", 1)
	r.ws.byID[id] = workspace.Workspace{ID: id, Root: seedProject, Template: "untrusted", Status: workspace.StatusStopped,
		Binding: workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 99, Workspace: "c"}}
	_, _, _, err := r.e.workDirNamed(context.Background(), seedProject, "b", "", "")
	var we *workspace.Error
	if !errors.As(err, &we) || we.Reason != workspace.ReasonSpecConflict {
		t.Fatalf("got %v, want spec_conflict", err)
	}
}

// A name is only a project's, and only a name: a configured templated root has its one workspace; a name that is not one is refused before anything is listed.
func TestANameIsRefusedForATemplatedRootAndWhenItIsNotAName(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	for _, c := range []struct{ root, name string }{{"/srv/py", "b"}, {seedProject, "B"}, {seedProject, "-b"}, {seedProject, "b/c"}, {seedProject, strings.Repeat("b", 17)}} {
		_, _, _, err := r.e.workDirNamed(ctx, c.root, c.name, "", "")
		if wsbind.ReasonOf(err) != ReasonWorkspaceName {
			t.Errorf("%q on %s: %v, want %s", c.name, c.root, err, ReasonWorkspaceName)
		}
	}
	if len(r.ws.byID) != 0 {
		t.Fatalf("a refused name made %d workspaces", len(r.ws.byID))
	}
	if _, id, _, err := r.e.workDirNamed(ctx, "/srv/py", "main", "", ""); err != nil || id != workspaceIDFor("b1", "/srv/py") {
		t.Fatalf("main of a templated root: %s %v", id, err)
	}
}

// projects.max_projects counts projects: a further name of a project that has a workspace is not a new project; a new project at the bound is refused as before.
func TestMaxProjectsCountsProjectsNotTheirNames(t *testing.T) {
	r := newAgentRig(t)
	r.e.maxProjects = 1
	r.e.setProjectMaxWorkspaces(func(string) int { return 3 })
	ctx := context.Background()
	for _, n := range []string{"", "b", "c"} {
		if _, _, _, err := r.e.workDirNamed(ctx, seedProject, n, "", ""); err != nil {
			t.Fatalf("name %q of the one project: %v", n, err)
		}
	}
	other := workspace.ID("ws_" + strings.Repeat("a", 26))
	delete(r.ws.byID, workspaceIDFor("b1", seedProject))
	r.ws.byID[other] = workspace.Workspace{ID: other, Root: bindClone + "/web", Status: workspace.StatusStopped, Binding: workspace.Binding{Project: "web", Remote: "acme/web", Ino: 5}}
	_, _, _, err := r.e.workDirNamed(ctx, seedProject, "", "", "") // api still has b and c: not a new project
	if err != nil {
		t.Fatalf("main again while b and c live: %v", err)
	}
}

// A deleted name is a tombstone: the next workspace of that name has the next generation's id, and a tombstone takes no place in the project's number.
func TestADeletedNameIsATombstoneAndTheNextOneHasTheNextGeneration(t *testing.T) {
	r := newAgentRig(t)
	r.e.setProjectMaxWorkspaces(func(string) int { return 2 })
	ctx := context.Background()
	for _, n := range []string{"", "b"} {
		if _, _, _, err := r.e.workDirNamed(ctx, seedProject, n, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	g1 := namedWorkspaceIDForGen("b1", seedProject, "b", 1)
	w := r.ws.byID[g1]
	w.Status = workspace.StatusDeleted
	r.ws.byID[g1] = w
	_, id, _, err := r.e.workDirNamed(ctx, seedProject, "b", "", "")
	if err != nil || id != namedWorkspaceIDForGen("b1", seedProject, "b", 2) {
		t.Fatalf("b after its delete: %s %v", id, err)
	}
}

// The Chat view names the workspace: `main` for the first, the name for a further one.
func TestTheProjectViewNamesTheWorkspace(t *testing.T) {
	r := newAgentRig(t)
	r.e.setProjectMaxWorkspaces(func(string) int { return 2 })
	c := createWorkspaces{e: r.e}
	_, _, v, err := c.ProjectNamedWorkDir(context.Background(), seedProject, "", "", "")
	if err != nil || v.Name != "main" {
		t.Fatalf("main: %+v %v", v, err)
	}
	_, id, v, err := c.ProjectNamedWorkDir(context.Background(), seedProject, "b", "", "")
	if err != nil || v.Name != "b" || v.Dir != "/work/main" || id != string(namedWorkspaceIDForGen("b1", seedProject, "b", 1)) {
		t.Fatalf("b: %s %+v %v", id, v, err)
	}
}

// list_catalog names every workspace of a project, `main` first, each with its own agents.
func TestTheCatalogListsEveryWorkspaceOfAProjectByName(t *testing.T) {
	r := newAgentRig(t)
	r.e.setProjectMaxWorkspaces(func(string) int { return 3 })
	ctx := context.Background()
	for _, n := range []string{"", "zeta", "b", "b"} { // main first (FIX-2054)
		if _, _, _, err := r.e.workDirNamed(ctx, seedProject, n, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	b, ok := r.e.binder.(*wsbind.Binder)
	if !ok {
		t.Fatal("the rig's binder is not a wsbind.Binder")
	}
	reg := bindReg{"api": {Name: "api", Remote: "acme/api", State: "cloned"}}
	got := chatProjects{b: b, reg: listReg{reg}, tpl: "untrusted", wired: r.e.seederWired, agentsOf: r.e.catalogAgents(nil)}.ChatProjects(ctx)
	if len(got) != 1 || len(got[0].Workspaces) != 3 {
		t.Fatalf("%+v", got)
	}
	ws := got[0].Workspaces
	if ws[0].Name != "main" || ws[1].Name != "b" || ws[2].Name != "zeta" {
		t.Fatalf("names %+v", ws)
	}
	if len(ws[0].Agents) != 1 || len(ws[1].Agents) != 2 || ws[1].Agents[0].Name != "main" || ws[1].Agents[1].Name != "nightingale" || len(ws[2].Agents) != 1 {
		t.Errorf("agents %+v", ws)
	}
}

// MEMORY-GATE (D224 (4)): each workspace of the catalog carries its memory and agents at once from the provider's room; a workspace the provider cannot say has neither.
func TestTheCatalogCarriesEachWorkspacesMemoryAndAgentsAtOnce(t *testing.T) {
	r := newAgentRig(t)
	r.e.setProjectMaxWorkspaces(func(string) int { return 3 })
	ctx := context.Background()
	for _, n := range []string{"", "b"} {
		if _, _, _, err := r.e.workDirNamed(ctx, seedProject, n, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	b := r.e.binder.(*wsbind.Binder)
	reg := bindReg{"api": {Name: "api", Remote: "acme/api", State: "cloned"}}
	var asked []workspace.ID
	room := func(_ context.Context, id workspace.ID) (int, int, bool) {
		asked = append(asked, id)
		if len(asked) == 1 {
			return 2048, 2, true
		}
		return 0, 0, false
	}
	got := chatProjects{b: b, reg: listReg{reg}, tpl: "untrusted", wired: r.e.seederWired, agentsOf: r.e.catalogAgents(nil), roomOf: room}.ChatProjects(ctx)
	if len(got) != 1 || len(got[0].Workspaces) != 2 || len(asked) != 2 {
		t.Fatalf("%+v asked %v", got, asked)
	}
	if w := got[0].Workspaces; w[0].MemoryMiB != 2048 || w[0].AgentsAtOnce != 2 || w[1].MemoryMiB != 0 || w[1].AgentsAtOnce != 0 {
		t.Errorf("%+v", w)
	}
}

// The console's number of workspaces is the registry's, read at each call; 0 or no project is "not set".
func TestTheNumberOfWorkspacesIsReadFromTheRegistry(t *testing.T) {
	reg := bindReg{"api": {Name: "api", Limits: &projects.Limits{MaxWorkspaces: 3}}, "db": {Name: "db"}}
	f := registryMaxWorkspaces(reg)
	if f("api") != 3 || f("db") != 0 || f("none") != 0 {
		t.Errorf("%d %d %d", f("api"), f("db"), f("none"))
	}
	e := &workspaceEnsurer{}
	if e.maxWorkspacesOf("api") != 1 {
		t.Error("no source is not 1")
	}
	e.setProjectMaxWorkspaces(f)
	if e.maxWorkspacesOf("api") != 3 || e.maxWorkspacesOf("db") != 1 {
		t.Errorf("%d %d", e.maxWorkspacesOf("api"), e.maxWorkspacesOf("db"))
	}
}

// workspace.host_disk_gib: the key when set, else the state directory's file system less 10 GiB; a size that cannot be read is the smallest bound, never "no limit".
func TestTheHostDiskBoundIsTheKeyOrTheFileSystemLessTenGiB(t *testing.T) {
	asked := ""
	total := func(dir string) (uint64, error) { asked = dir; return 100 << 30, nil }
	if got := hostDiskBound(workspace.Settings{HostDiskGiB: 55, StateDir: "/s"}, total); got != 55 || asked != "" {
		t.Errorf("the key: %d (asked %q)", got, asked)
	}
	if got := hostDiskBound(workspace.Settings{StateDir: "/s"}, total); got != 90 || asked != "/s" {
		t.Errorf("the default: %d (asked %q)", got, asked)
	}
	if got := hostDiskBound(workspace.Settings{StateDir: "/s"}, func(string) (uint64, error) { return 5 << 30, nil }); got != workspace.MinHostDiskGiB {
		t.Errorf("a small file system: %d", got)
	}
	if got := hostDiskBound(workspace.Settings{StateDir: "/s"}, func(string) (uint64, error) { return 0, errors.New("no statfs") }); got != workspace.MinHostDiskGiB {
		t.Errorf("unreadable: %d", got)
	}
}

// The console's disk_gib of a project is checked against the sum: every workspace that is not deleted counts, the project's own (each of its names) at the new value.
func TestTheConsolesDiskRaiseIsCheckedAgainstTheHostsDiskSum(t *testing.T) {
	recs := []workspace.Record{
		{ID: "ws_1", Template: "go-worker", Status: workspace.StatusStopped, Binding: workspace.Binding{Project: "api"}, Limits: workspace.Limits{DiskGiB: 20}},
		{ID: "ws_2", Template: "go-worker", Status: workspace.StatusRunning, Binding: workspace.Binding{Project: "api", Workspace: "b"}, Limits: workspace.Limits{DiskGiB: 20}},
		{ID: "ws_3", Template: "go-worker", Status: workspace.StatusStopped, Binding: workspace.Binding{Project: "db"}}, // the template's 20
		{ID: "ws_4", Template: "go-worker", Status: workspace.StatusDeleted, Binding: workspace.Binding{Project: "db", Workspace: "x"}, Limits: workspace.Limits{DiskGiB: 200}},
	}
	p := policyOf(t, 6144, 0, recs...)
	p.hostGiB = 100
	if r := p.check("api", projects.Limits{DiskGiB: 40}); r != nil { // 20 + 2 x 40 = 100
		t.Fatalf("at the bound: %+v", r)
	}
	r := p.check("api", projects.Limits{DiskGiB: 41})
	if r == nil || r.Reason != "disk_full" || r.Field != "disk_gib" || r.Limit != 100 || r.Need != 102 {
		t.Fatalf("over: %+v", r)
	}
	// a project with no workspace counts one, the one a create will make: 60 + 40 fits, 60 + 41 does not
	if r := p.check("web", projects.Limits{DiskGiB: 40}); r != nil {
		t.Fatalf("a new project at the bound: %+v", r)
	}
	if r := p.check("web", projects.Limits{DiskGiB: 41}); r == nil || r.Need != 101 {
		t.Fatalf("a new project over: %+v", r)
	}
	// a sum already over is not refused for a change that does not raise it; under a quota nothing is summed
	p.hostGiB = 50
	if r := p.check("api", projects.Limits{DiskGiB: 10}); r != nil {
		t.Errorf("a lowering: %+v", r)
	}
	p.quota = func() bool { return true }
	if r := p.check("api", projects.Limits{DiskGiB: 100}); r != nil {
		t.Errorf("under a quota: %+v", r)
	}
}

// The project page shows the number of workspaces: 1 by default, the project's own when set, bounded by 16.
func TestTheProjectPageShowsTheNumberOfWorkspaces(t *testing.T) {
	p := policyOf(t, 6144, 12288)
	pp := &projectPages{reg: listRegStub{{Name: "api", Limits: &projects.Limits{MaxWorkspaces: 2}}, {Name: "db"}}, tpls: p.templates, template: "go-worker"}
	m, err := pp.ProjectPages(context.Background())
	if err != nil || len(m.Rows) != 2 {
		t.Fatal(m, err)
	}
	if got := m.Rows[0].Limits[5]; got.Value != 2 || !got.FromProject || got.Ceiling != projects.MaxLimitWorkspaces {
		t.Errorf("api: %+v", got)
	}
	if got := m.Rows[1].Limits[5]; got.Value != 1 || got.FromProject || got.Ceiling != 16 {
		t.Errorf("db: %+v", got)
	}
}

// FIX-2054 (P2-1 of review #2055): a further name needs the project's `main` first. A first create under another name is refused with a closed word naming the names that exist, so no
// Chat call can take the project's only slot away from the default; `main` is then made as usual.
func TestAFurtherNameBeforeMainIsRefusedAndTheDefaultStillWorks(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	_, _, _, err := r.e.workDirNamed(ctx, seedProject, "b", "", "")
	var mf *mainFirst
	if !errors.As(err, &mf) || len(mf.names) != 0 {
		t.Fatalf("b on a project with no workspace: %v, want workspace_main_first with no names", err)
	}
	if len(r.ws.byID) != 0 {
		t.Fatalf("a refused first name made %d workspaces", len(r.ws.byID))
	}
	we := (createWorkspaces{e: r.e}).refusal(err)
	var mwe *mcp.WorkspaceError
	if !errors.As(we, &mwe) || mwe.Reason != "workspace_main_first" || len(mwe.Names) != 0 {
		t.Fatalf("the Chat refusal: %#v", we)
	}
	// the default is not locked out (the reviewer's probe 3)
	if _, id, _, err := r.e.workDirNamed(ctx, seedProject, "", "", ""); err != nil || id != workspaceIDFor("b1", seedProject) {
		t.Fatalf("the default after a refused b: %s %v", id, err)
	}
	// with room for two, b follows main
	r.e.setProjectMaxWorkspaces(func(string) int { return 3 })
	if _, _, _, err := r.e.workDirNamed(ctx, seedProject, "b", "", ""); err != nil {
		t.Fatalf("b after main: %v", err)
	}
	// main deleted: an existing b is still served, a new name is refused and the answer names b
	m := r.ws.byID[workspaceIDFor("b1", seedProject)]
	m.Status = workspace.StatusDeleted
	r.ws.byID[m.ID] = m
	if _, _, _, err := r.e.workDirNamed(ctx, seedProject, "b", "", ""); err != nil {
		t.Fatalf("b without main: %v", err)
	}
	_, _, _, err = r.e.workDirNamed(ctx, seedProject, "c", "", "")
	if !errors.As(err, &mf) || len(mf.names) != 1 || mf.names[0] != "b" {
		t.Fatalf("c without main: %v", err)
	}
	// main by its own name is made again (the next generation)
	if _, id, _, err := r.e.workDirNamed(ctx, seedProject, "main", "", ""); err != nil || id != workspaceIDForGen("b1", seedProject, 2) {
		t.Fatalf("main again: %s %v", id, err)
	}
}
