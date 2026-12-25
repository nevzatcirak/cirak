package main

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// ADR-022 A1 WP3 (task #1835): the source of the Chat answer and of the catalog's project list, over the same fakes as the binding tests.

func TestTheProjectWorkspaceViewSaysTheTruthBeforeAnySeedExists(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	w := createWorkspaces{x.e}
	dir, id, v, err := w.ProjectWorkDir(context.Background(), bindClone+"/api", "pkg")
	if err != nil {
		t.Fatal(err)
	}
	if id != string(workspaceIDFor("b1", bindClone+"/api")) || !strings.HasSuffix(dir, "/work/pkg") {
		t.Errorf("%s %s", id, dir)
	}
	if v != (mcp.WorkspaceView{State: "running", Created: true, Seeded: false, Reason: "untrusted_template", CanPush: false}) {
		t.Errorf("%+v", v)
	}
	// the second call finds it: created is false, the state is the running one
	_, _, v, err = w.ProjectWorkDir(context.Background(), bindClone+"/api", "")
	if err != nil || v.Created || v.State != "running" || v.Seeded || v.CanPush {
		t.Errorf("%+v %v", v, err)
	}
	// a template that is not untrusted: the reason is that nothing is seeded
	x2 := newBindFx(t, "go-worker", 4)
	_, _, v, err = (createWorkspaces{x2.e}).ProjectWorkDir(context.Background(), bindClone+"/db", "")
	if err != nil || v.Reason != "not_seeded" || v.Seeded || v.CanPush {
		t.Errorf("%+v %v", v, err)
	}
}

func TestAProjectViewRefusalIsAClosedReasonAndNeverAPath(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	_, _, _, err := (createWorkspaces{x.e}).ProjectWorkDir(context.Background(), bindClone+"/nope", "")
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Reason != wsbind.ReasonUnknown || strings.Contains(err.Error(), bindClone) {
		t.Errorf("%v", err)
	}
	x = newBindFx(t, "untrusted", 0)
	_, _, _, err = (createWorkspaces{x.e}).ProjectWorkDir(context.Background(), bindClone+"/api", "")
	if !errors.As(err, &we) || we.Reason != workspace.ReasonQuota {
		t.Errorf("%v", err)
	}
}

func TestProjectRootIsBuiltFromAValidNameOnly(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	p := projectBindings{b: x.b, tpl: "untrusted"}
	if r, ok := p.ProjectRoot("api"); !ok || r != bindClone+"/api" {
		t.Errorf("%q %v", r, ok)
	}
	for _, n := range []string{"", "..", "a/b", "../x", "A", "x\n", strings.Repeat("a", 65)} {
		if r, ok := p.ProjectRoot(n); ok || r != "" {
			t.Errorf("%q gave %q", n, r)
		}
	}
}

type listReg struct{ bindReg }

func (l listReg) List() []projects.Entry {
	var out []projects.Entry
	for _, e := range l.bindReg {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out
}

func TestTheCatalogListsBoundAndBindableProjectsOnly(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	x.reg["old"] = projects.Entry{Name: "old", Remote: "acme/old", State: projects.StatePaused}
	x.reg["bad"] = projects.Entry{Name: "bad", Remote: "evil/bad", State: projects.StateCloned}
	x.reg["Up"] = projects.Entry{Name: "Up", Remote: "acme/up", State: projects.StateCloned}
	ctx := context.Background()
	lister := func(tpl string) chatProjects { return chatProjects{b: x.b, reg: listReg{x.reg}, tpl: tpl} }
	got := lister("untrusted").ChatProjects(ctx)
	if len(got) != 2 || got[0] != (mcp.CatalogProject{Name: "api", State: "bindable"}) || got[1] != (mcp.CatalogProject{Name: "db", State: "bindable"}) {
		t.Fatalf("%+v", got)
	}
	// with no default template Chat can open only what is already bound: nothing yet
	if got := lister("").ChatProjects(ctx); len(got) != 0 {
		t.Errorf("a bindable project listed without a default template: %+v", got)
	}
	// api gets its workspace: it is bound; and still listed without a default template
	if _, _, err := x.e.WorkDir(ctx, bindClone+"/api", ""); err != nil {
		t.Fatal(err)
	}
	got = lister("untrusted").ChatProjects(ctx)
	if len(got) != 2 || got[0] != (mcp.CatalogProject{Name: "api", State: "bound"}) || got[1].State != "bindable" {
		t.Errorf("%+v", got)
	}
	if got := lister("").ChatProjects(ctx); len(got) != 1 || got[0] != (mcp.CatalogProject{Name: "api", State: "bound"}) {
		t.Errorf("%+v", got)
	}
	// the directory is replaced: the binding is inert and is not offered
	x.ino = 5
	for _, p := range lister("untrusted").ChatProjects(ctx) {
		if p.Name == "api" {
			t.Errorf("an inert binding is listed: %+v", p)
		}
	}
	// a cancelled context lists nothing
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if got := lister("untrusted").ChatProjects(cctx); len(got) != 0 {
		t.Errorf("%+v", got)
	}
}

// Task #1844: create_session{project} on a NEW bound workspace is refused `seeder_not_wired` while no seeder is wired (FIX-1825); nothing is created or started, and an existing one is served.
func TestCreateSessionProjectIsRefusedSeederNotWiredWhileNoSeederIsWired(t *testing.T) {
	x := newBindFx(t, "untrusted", 4)
	x.e.seederReady = false
	creates, starts, lines := x.ws.creates, x.ws.starts, len(x.lines)
	_, _, _, err := (createWorkspaces{x.e}).ProjectWorkDir(context.Background(), bindClone+"/api", "")
	var we *mcp.WorkspaceError
	if !errors.As(err, &we) || we.Reason != ReasonSeederNotWired || x.ws.creates != creates || x.ws.starts != starts || len(x.lines) != lines {
		t.Fatalf("%v creates %d starts %d lines %d", err, x.ws.creates, x.ws.starts, len(x.lines))
	}
	x.e.useSeeder()
	if _, _, _, err := (createWorkspaces{x.e}).ProjectWorkDir(context.Background(), bindClone+"/api", ""); err != nil {
		t.Fatalf("with a seeder: %v", err)
	}
}
