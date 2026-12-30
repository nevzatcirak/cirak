package main

import (
	"context"
	"testing"

	"github.com/nevzatcirak/cirak/internal/dashboard"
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
