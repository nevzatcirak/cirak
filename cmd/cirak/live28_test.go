package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// CONSOLE-LIVE-28 item 1: the list of projects counts what each holds without reading a workspace's rows (no running state, no transcript).
func TestTheListCountsWorkspacesAndAgentsWithoutReadingThem(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ { // main, nightingale
		if _, _, _, err := r.e.workDirAgent(ctx, seedProject, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	p := policyOf(t, 6144, 12288)
	var asked []string
	pp := &projectPages{reg: listRegStub{{Name: "api", Remote: "acme/api", State: "cloned"}, {Name: "db", Remote: "acme/db", State: "cloned"}}, tpls: p.templates, template: "go-worker",
		workspaces: func(_ context.Context, name string) []dashboard.ProjectWorkspaceRow {
			asked = append(asked, name)
			return nil
		},
		held: r.e.projectHeld}
	m, err := pp.ProjectPages(ctx)
	if err != nil || len(asked) != 0 || len(m.Rows[0].Workspaces) != 0 {
		t.Fatalf("the list read rows: %v %v", asked, err)
	}
	if h := m.Rows[0].Held; h == nil || h.Workspaces != 1 || h.Agents != 2 {
		t.Errorf("api holds %+v, want 1 workspace and 2 agents", h)
	}
	if h := m.Rows[1].Held; h != nil && (h.Workspaces != 0 || h.Agents != 0) { // a project with no root is not told (nil) or none
		t.Errorf("db holds %+v, want none", h)
	}
}

// The page of one project reads its rows; counting them again for the list's sake would be a second read.
func TestThePageOfOneProjectDoesNotCountForTheList(t *testing.T) {
	p := policyOf(t, 6144, 12288)
	counted := 0
	pp := &projectPages{reg: listRegStub{{Name: "api", Remote: "acme/api", State: "cloned"}}, tpls: p.templates, template: "go-worker",
		held: func(context.Context, string) *dashboard.ProjectHeld { counted++; return &dashboard.ProjectHeld{} }}
	if _, err := pp.ProjectPagesOf(context.Background(), "api"); err != nil || counted != 0 {
		t.Errorf("counted %d times for a project page (%v)", counted, err)
	}
	if _, err := pp.ProjectPages(context.Background()); err != nil || counted != 1 {
		t.Errorf("counted %d times for the list, want once per project (%v)", counted, err)
	}
}

// FIX-2859 (P2-1 of review #2862): the workspaces of many projects in one call, with no model built per project: the registry is listed once, the publishing and merge readers are not touched,
// a name that is not in the registry is not read.
type listCounting struct {
	listRegStub
	lists *int
}

func (l listCounting) List() []projects.Entry { *l.lists++; return l.listRegStub }

func TestTheWorkspacesOfManyProjectsAreReadInOneCallWithoutBuildingTheModel(t *testing.T) {
	p := policyOf(t, 6144, 12288)
	lists := 0
	var asked []string
	pp := &projectPages{reg: listCounting{listRegStub{{Name: "api", Remote: "acme/api", State: "cloned"}, {Name: "db", Remote: "acme/db", State: "cloned"}}, &lists}, tpls: p.templates, template: "go-worker",
		workspaces: func(_ context.Context, name string) []dashboard.ProjectWorkspaceRow {
			asked = append(asked, name)
			return []dashboard.ProjectWorkspaceRow{{Name: "main"}}
		}}
	got := pp.ProjectWorkspacesOf(context.Background(), []string{"api", "db", "ghost"})
	if lists != 1 {
		t.Errorf("the registry was listed %d times, want once", lists)
	}
	if strings.Join(asked, ",") != "api,db" || len(got) != 2 || len(got["api"]) != 1 || got["ghost"] != nil {
		t.Errorf("asked %v, got %v", asked, got)
	}
	if (&projectPages{}).ProjectWorkspacesOf(context.Background(), []string{"api"}) != nil {
		t.Error("a page source with nothing to read answered")
	}
}

// the figure of the review: 24 projects against the REAL builder (projectPages.build), the way Home asked before (one whole-model build per project) and the way it asks now
func TestTwentyFourProjectsCostOneRegistryWalkNotTwentyFive(t *testing.T) {
	p := policyOf(t, 6144, 12288)
	var es listRegStub
	var names []string
	for i := 0; i < 24; i++ {
		n := "proj" + string(rune('a'+i))
		es = append(es, projects.Entry{Name: n, Remote: "acme/" + n, State: "cloned"})
		names = append(names, n)
	}
	lists := 0
	pp := &projectPages{reg: listCounting{es, &lists}, tpls: p.templates, template: "go-worker",
		workspaces: func(context.Context, string) []dashboard.ProjectWorkspaceRow { return nil }}
	ctx := context.Background()
	start := time.Now()
	for _, n := range names { // before: what withHomeRows did
		if _, err := pp.ProjectPagesOf(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	before, walksBefore := time.Since(start), lists
	lists = 0
	start = time.Now()
	pp.ProjectWorkspacesOf(ctx, names)
	after, walksAfter := time.Since(start), lists
	t.Logf("24 projects: %d registry walks in %v before, %d in %v now (fake workspaces: the walk's own cost only)", walksBefore, before, walksAfter, after)
	if walksBefore != 24 || walksAfter != 1 {
		t.Errorf("walks: %d before, %d now; want 24 and 1", walksBefore, walksAfter)
	}
}
