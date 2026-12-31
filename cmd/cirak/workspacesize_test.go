package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/overlay"
	"github.com/nevzatcirak/cirak/internal/owner"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// RESOURCES-BY-JOB (task #2781, D227): the ensurer sizes a workspace it makes by Chat's choice under the project's ceiling, refuses a choice over it before anything is made, keeps an
// existing workspace as it is, and says what the workspace got.

func TestTheEnsurerMakesAWorkspaceOfTheChoiceAndSaysWhatItGot(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	var specs []workspace.Spec
	x.ws.createHook = func(s workspace.Spec) { specs = append(specs, s) }
	var asked []workspace.Choice
	x.e.setSizes(func(project, tpl string, c workspace.Choice) (workspace.Limits, int, string, error) {
		asked = append(asked, c)
		if c.MemoryMiB > 4096 {
			return workspace.Limits{}, 0, "", &workspace.OverCeiling{Field: "memory_mib", Want: c.MemoryMiB, Ceiling: 4096}
		}
		return workspace.Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 256, DiskGiB: 5}, 2, "chosen", nil
	})
	ctx := mcp.WithResources(context.Background(), mcp.Resources{MemoryMiB: 4096, Agents: 2})
	_, _, got, err := x.e.workDirNamed(ctx, bindClone+"/api", "", "", "pkg")
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 || specs[0].Chosen != (workspace.Choice{MemoryMiB: 4096, Agents: 2}) || specs[0].Limits != (workspace.Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 256, DiskGiB: 5}) {
		t.Fatalf("the create: %+v", specs)
	}
	if got.size.MemoryMiB != 4096 || got.sizeRuns != 2 || got.sizeFrom != "chosen" || got.sizeKept {
		t.Errorf("what it got: %+v", got)
	}
	// the workspace exists: a choice is not applied, nothing is asked, and the answer says it kept its own
	_, _, got, err = x.e.workDirNamed(mcp.WithResources(context.Background(), mcp.Resources{CPUs: 1}), bindClone+"/api", "", "", "pkg")
	if err != nil || len(specs) != 1 || len(asked) != 1 || !got.sizeKept || got.sizeFrom != "" {
		t.Fatalf("an existing workspace: %v %d specs %d asked %+v", err, len(specs), len(asked), got)
	}
}

func TestAChoiceOverTheCeilingMakesNothingAndIsToldAsSuch(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	var specs []workspace.Spec
	x.ws.createHook = func(s workspace.Spec) { specs = append(specs, s) }
	x.e.setSizes(func(string, string, workspace.Choice) (workspace.Limits, int, string, error) {
		return workspace.Limits{}, 0, "", &workspace.OverCeiling{Field: "cpus", Want: 6, Ceiling: 2}
	})
	_, _, _, err := x.e.workDirNamed(mcp.WithResources(context.Background(), mcp.Resources{CPUs: 6}), bindClone+"/api", "", "", "pkg")
	var we *mcp.WorkspaceError
	if !errors.As(createWorkspaces{e: x.e}.refusal(err), &we) || we.Reason != mcp.ReasonOverCeiling || we.Over == nil || *we.Over != (mcp.Over{Field: "cpus", Want: 6, Ceiling: 2}) {
		t.Fatalf("%v", err)
	}
	if len(specs) != 0 {
		t.Errorf("a workspace was made: %+v", specs)
	}
	// a Bridge that cannot size refuses a choice, and makes nothing
	y := newBindFx(t, "untrusted", 4)
	y.ws.createHook = func(s workspace.Spec) { specs = append(specs, s) }
	if _, _, _, err := y.e.workDirNamed(mcp.WithResources(context.Background(), mcp.Resources{CPUs: 1}), bindClone+"/api", "", "", "pkg"); err == nil || len(specs) != 0 {
		t.Errorf("no sizes: %v %+v", err, specs)
	}
	if _, _, _, err := y.e.workDirNamed(context.Background(), bindClone+"/api", "", "", "pkg"); err != nil { // and without a choice it makes the workspace as before
		t.Errorf("no sizes, no choice: %v", err)
	}
}

func TestWorkspaceSizesAreTheChoiceUnderTheProjectsCeilingElseTheTemplates(t *testing.T) {
	ts := policyOf(t, 6144, 0).templates
	tpl, _ := ts.Lookup("go-worker")
	f := workspaceSizes(registrySizes{limitsRegStub{"set": {Name: "set", Limits: &projects.Limits{MemoryMiB: 4096, CPUs: 2, MaxRuns: 3}}, "none": {Name: "none"}, "runs": {Name: "runs", Limits: &projects.Limits{MaxRuns: 2}}}}, ts)
	if _, runs, from, err := f("runs", "go-worker", workspace.Choice{}); err != nil || runs != 2 || from != "project" { // only max_runs set is the project's too
		t.Errorf("only max_runs: %d %q %v", runs, from, err)
	}
	if lim, runs, from, err := f("set", "go-worker", workspace.Choice{MemoryMiB: 2048, Agents: 2}); err != nil || lim.MemoryMiB != 2048 || lim.CPUs != 2 || runs != 2 || from != "chosen" {
		t.Errorf("a choice: %+v %d %q %v", lim, runs, from, err)
	}
	if lim, runs, from, err := f("set", "go-worker", workspace.Choice{}); err != nil || lim.MemoryMiB != 4096 || runs != 3 || from != "project" {
		t.Errorf("no choice in a project with values: %+v %d %q %v", lim, runs, from, err)
	}
	if lim, runs, from, err := f("none", "go-worker", workspace.Choice{}); err != nil || lim != workspace.TemplateLimits(tpl) || runs != tpl.RunsLimit() || from != "template" {
		t.Errorf("no values: %+v %d %q %v", lim, runs, from, err)
	}
	var oc *workspace.OverCeiling
	if _, _, _, err := f("set", "go-worker", workspace.Choice{Agents: 4}); !errors.As(err, &oc) || oc.Ceiling != 3 {
		t.Errorf("agents over the project's max_runs: %v", err)
	}
	if _, _, _, err := f("none", "go-worker", workspace.Choice{MemoryMiB: tpl.MemoryMiB + 1}); !errors.As(err, &oc) || oc.Ceiling != tpl.MemoryMiB {
		t.Errorf("over the template's own where the project has none: %v", err)
	}
	if _, _, _, err := f("set", "gone", workspace.Choice{}); err == nil {
		t.Error("a template that is gone")
	}
}

// The choice is kept in workspaces.json through the Bridge's store and read back as it was.
func TestTheChoiceOfAWorkspaceIsKeptThroughTheStore(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := overlay.Open(dir, overlay.Options{Writer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg := workspace.NewRegistry(wsStateStore{st})
	now := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC)
	rec := workspace.Record{ID: workspaceIDFor("o1", "/srv/clones/api"), Template: "untrusted", Root: "/srv/clones/api", Status: workspace.StatusStopped, CreatedAt: now, UpdatedAt: now,
		Limits: workspace.Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 256, DiskGiB: 5}, Chosen: workspace.Choice{MemoryMiB: 4096, CPUs: 2, DiskGiB: 5, Agents: 2}}
	if err := reg.Put(context.Background(), rec); err != nil {
		t.Fatal(err)
	}
	if got, err := reg.List(context.Background()); err != nil || len(got) != 1 || got[0].Chosen != rec.Chosen {
		t.Fatalf("%+v %v", got, err)
	}
}

// list_catalog tells a project's ceiling under its template, and of each workspace its CPUs, disk and where its values come from (RESOURCES-BY-JOB item 5).
func TestTheCatalogTellsTheCeilingAndWhereAWorkspacesValuesComeFrom(t *testing.T) {
	ts := policyOf(t, 6144, 0).templates
	tpl, _ := ts.Lookup("go-worker")
	c := chatProjects{sizes: registrySizes{limitsRegStub{"set": {Name: "set", Limits: &projects.Limits{MemoryMiB: 4096, CPUs: 2, MaxRuns: 3}}, "none": {Name: "none"}}}, templates: ts}
	if got := c.ceilingOf("set", "go-worker"); got == nil || *got != (mcp.CatalogCeiling{MemoryMiB: 4096, CPUs: 2, Agents: 3, DiskGiB: tpl.DiskGiB}) {
		t.Errorf("set: %+v", got)
	}
	if got := c.ceilingOf("none", "go-worker"); got == nil || *got != (mcp.CatalogCeiling{MemoryMiB: tpl.MemoryMiB, CPUs: tpl.CPUs, Agents: tpl.RunsLimit(), DiskGiB: tpl.DiskGiB}) {
		t.Errorf("none: %+v", got)
	}
	if c.ceilingOf("set", "gone") != nil || (chatProjects{}).ceilingOf("set", "go-worker") != nil {
		t.Error("a ceiling without a template or without sizes")
	}
	lim := workspace.Limits{MemoryMiB: 2048, CPUs: 1, PIDs: 256, DiskGiB: 10}
	for want, rec := range map[string]workspace.Record{
		"chosen":   {Binding: workspace.Binding{Project: "set"}, Limits: lim, Chosen: workspace.Choice{CPUs: 1}},
		"project":  {Binding: workspace.Binding{Project: "set"}, Limits: lim},
		"template": {Binding: workspace.Binding{Project: "none"}, Limits: lim},
		"":         {Binding: workspace.Binding{Project: "set"}}, // made before limits were recorded: nothing is told
	} {
		var cw mcp.CatalogWorkspace
		c.sizeWords(&cw, rec)
		if cw.ResourcesFrom != want || (want != "" && (cw.CPUs != 1 || cw.DiskGiB != 10)) {
			t.Errorf("%q: %+v", want, cw)
		}
	}
}

// FIX-2865 (D's P2-2 and P2-1): the ensurer's sizes count the agents as the runtime will for the memory chosen, and keep the person's lower CPUs when another own value is invalid;
// the refusal reaches Chat with the memory named.
func TestTheSizesTellTheAgentsTheMemoryLetsWork(t *testing.T) {
	ts := policyOf(t, 4096, 0).templates // go-worker: 4096 MiB, 2 CPUs, max 4096 MiB and 4 CPUs, no max_runs
	f := workspaceSizes(registrySizes{limitsRegStub{"none": {Name: "none"}, "mixed": {Name: "mixed", Limits: &projects.Limits{CPUs: 1, MemoryMiB: 8192}}}}, ts)
	if lim, n, from, err := f("none", "go-worker", workspace.Choice{MemoryMiB: 1024}); err != nil || lim.MemoryMiB != 1024 || n != 1 || from != "chosen" {
		t.Errorf("memory 1024: %+v %d %s %v", lim, n, from, err)
	}
	_, _, _, err := f("none", "go-worker", workspace.Choice{MemoryMiB: 1024, Agents: 4})
	var we *mcp.WorkspaceError
	if !errors.As(createWorkspaces{}.refusal(err), &we) || we.Over == nil || *we.Over != (mcp.Over{Field: "agents", Want: 4, Ceiling: 1, MemoryMiB: 1024}) {
		t.Errorf("memory 1024 and four agents: %v %+v", err, we)
	}
	if mcp.RunMemoryMiB != workspace.RunMemoryMiB {
		t.Errorf("the sentence's memory per agent %d is not the runtime's %d", mcp.RunMemoryMiB, workspace.RunMemoryMiB)
	}
	var oc *workspace.OverCeiling
	if _, _, _, err := f("mixed", "go-worker", workspace.Choice{CPUs: 2}); !errors.As(err, &oc) || oc.Field != "cpus" || oc.Ceiling != 1 {
		t.Errorf("two CPUs under the person's one, with an own memory over the template's max: %v", err)
	}
}

// FIX-2865 (D's P2-3): through the real store, an update changes the record as the file has it (a status another writer put before is kept), keeps the store's own state of the record
// (the template version and options a Put of the provider never knew), and a record removed before is not written back.
func TestAnUpdateThroughTheStoreKeepsWhatOthersWrote(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := overlay.Open(dir, overlay.Options{Writer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg := workspace.NewRegistry(wsStateStore{st})
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	rec := workspace.Record{ID: workspaceIDFor("o1", "/srv/clones/api"), Template: "untrusted", Root: "/srv/clones/api", Status: workspace.StatusRunning, CreatedAt: now, UpdatedAt: now,
		Limits: workspace.Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 256, DiskGiB: 5}}
	if err := reg.Put(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if err := st.AcceptTemplateUpdate(ctx, string(rec.ID), 3, nil); err != nil { // the store's own state, which the provider's Record does not carry
		t.Fatal(err)
	}
	stopped := rec
	stopped.Status = workspace.StatusStopped
	if err := reg.Put(ctx, stopped); err != nil { // another writer, after the sizer read the running record
		t.Fatal(err)
	}
	got, err := reg.Update(ctx, rec.ID, func(r *workspace.Record) error { r.Chosen = workspace.Choice{CPUs: 1}; return nil })
	if err != nil || got.Status != workspace.StatusStopped || got.Chosen != (workspace.Choice{CPUs: 1}) {
		t.Fatalf("%+v %v", got, err)
	}
	rs, err := st.WorkspaceRecords()
	if err != nil || len(rs) != 1 || rs[0].State != string(workspace.StatusStopped) || rs[0].Chosen.CPUs != 1 || rs[0].TemplateVersion != 3 {
		t.Fatalf("stored %+v %v", rs, err)
	}
	if _, err := reg.Update(ctx, rec.ID, func(r *workspace.Record) error { r.Status = "nonsense"; return nil }); err == nil {
		t.Error("an invalid result was accepted")
	}
	no := errors.New("no")
	if _, err := reg.Update(ctx, rec.ID, func(r *workspace.Record) error { r.Chosen = workspace.Choice{CPUs: 2}; return no }); err != no {
		t.Errorf("a refusal of the change: %v", err)
	}
	if _, err := st.UpdateWorkspace(ctx, string(rec.ID), func(o *overlay.WorkspaceRecord) error { o.State = "nonsense"; return nil }); err == nil { // the store checks the result itself too
		t.Error("the store wrote an invalid record")
	}
	if rs, _ := st.WorkspaceRecords(); rs[0].Chosen.CPUs != 1 || rs[0].State != string(workspace.StatusStopped) {
		t.Errorf("a refused change was written: %+v", rs[0])
	}
	if err := reg.Remove(ctx, rec.ID); err != nil {
		t.Fatal(err)
	}
	var we *workspace.Error
	if _, err := reg.Update(ctx, rec.ID, func(r *workspace.Record) error { return nil }); !errors.As(err, &we) || we.Reason != workspace.ReasonUnknown {
		t.Errorf("a removed record: %v", err)
	}
	if rs, _ := st.WorkspaceRecords(); len(rs) != 0 {
		t.Errorf("a removed record was written back: %+v", rs)
	}
}

// MERGE-2865 (#2954, D's surviving mutant P3 (a) of #2943): a bound record's seed state (the marker, the layout, the agents), which only SetWorkspaceSeed writes, is kept when the choice
// changes through UpdateRecord; so is the machine the record names (D's P3-2 in #2983).
func TestAChoiceChangedThroughTheStoreKeepsTheSeedStateLayoutAndAgents(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := overlay.Open(dir, overlay.Options{Writer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	reg := workspace.NewRegistry(wsStateStore{st})
	ctx := context.Background()
	now := time.Date(2026, 12, 31, 9, 0, 0, 0, time.UTC)
	rec := workspace.Record{ID: workspaceIDFor("o1", "/srv/clones/api"), Template: "untrusted", Root: "/srv/clones/api", Status: workspace.StatusStopped, CreatedAt: now, UpdatedAt: now,
		Limits: workspace.Limits{MemoryMiB: 4096, CPUs: 2, PIDs: 256, DiskGiB: 5}, Binding: workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 99}}
	if err := reg.Put(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if err := st.SetWorkspaceSeed(ctx, string(rec.ID), "done", 2, []string{"kindi", "popper"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpdateWorkspace(ctx, string(rec.ID), func(o *overlay.WorkspaceRecord) error { o.Machine = owner.Machine; return nil }); err != nil { // MERGE-2865 (#2991, D's P3-2 in #2983): the machine written, as ADR-042 M0 allows. Today it cannot tell the copy kept from the copy dropped (M5): the one machine, "server", is stored as "" (owner.StoredMachine) and "" is read as "server"; the check bites once a second machine can join
		t.Fatal(err)
	}
	if _, err := reg.Update(ctx, rec.ID, func(r *workspace.Record) error { r.Chosen = workspace.Choice{CPUs: 1}; return nil }); err != nil {
		t.Fatal(err)
	}
	rs, err := st.WorkspaceRecords()
	if err != nil || len(rs) != 1 || rs[0].Chosen.CPUs != 1 || rs[0].Seed != "done" || rs[0].Layout != 2 || strings.Join(rs[0].Agents, ",") != "kindi,popper" || rs[0].Machine != owner.Machine {
		t.Fatalf("stored %+v %v", rs, err)
	}
}
