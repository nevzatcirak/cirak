package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

// LIVE-2 (task #2120, rc.23 live test): list_catalog showed a bound project without its workspaces, also while one ran: the answer rebuilt each project from its name and state
// only, so the workspaces the source gave (SHARE-1, SPLIT-1) never reached Chat. They are kept now, checked by CleanCatalogProject; a bindable project still has none.
func TestTheCatalogKeepsABoundProjectsWorkspacesAndAgents(t *testing.T) {
	e := newCatalogEnv(t, nil)
	e.s.Catalog.Projects = fakeProjectList{[]CatalogProject{
		{Name: "cirak", State: "bound", Workspaces: []CatalogWorkspace{
			{Name: "main", State: "running", Agents: []CatalogAgent{{Name: "main", Directory: "/work", Running: true}}},
			{Name: "b", State: "stopped", Agents: []CatalogAgent{{Name: "bir", Directory: "/work/bir"}, {Name: "iki", Directory: "/work/iki"}}},
			{Name: "Bad Name", State: "running"}, // not a workspace's name: dropped
			{Name: "c", State: "on fire", Agents: []CatalogAgent{{Name: "x", Directory: "/srv/cirak-clones/cirak"}}}, // a state that is no word, a host path: cleaned
		}},
		{Name: "web", State: "bindable", Workspaces: []CatalogWorkspace{{Name: "main", State: "running"}}}, // a bindable project has no workspace to show
	}}
	c := e.mustCall(args{})
	if len(c.Projects) != 2 {
		t.Fatalf("%+v", c.Projects)
	}
	got := c.Projects[0]
	if got.Name != "cirak" || len(got.Workspaces) != 3 {
		t.Fatalf("the bound project's workspaces: %+v", got)
	}
	if w := got.Workspaces[0]; w.Name != "main" || w.State != "running" || len(w.Agents) != 1 || w.Agents[0] != (CatalogAgent{Name: "main", Directory: "/work", Running: true}) {
		t.Errorf("main: %+v", w)
	}
	if w := got.Workspaces[1]; w.Name != "b" || w.State != "stopped" || len(w.Agents) != 2 || w.Agents[1].Directory != "/work/iki" {
		t.Errorf("b: %+v", w)
	}
	if w := got.Workspaces[2]; w.Name != "c" || w.State != "unknown" || len(w.Agents) != 0 {
		t.Errorf("c: %+v", w)
	}
	if c.Projects[1].Name != "web" || c.Projects[1].Workspaces != nil {
		t.Errorf("a bindable project: %+v", c.Projects[1])
	}
	b, _ := json.Marshal(c)
	if strings.Contains(string(b), "/srv/") || strings.Contains(string(b), "Bad Name") || strings.Contains(string(b), "on fire") {
		t.Errorf("the answer carries what the source may not say: %s", b)
	}
}
