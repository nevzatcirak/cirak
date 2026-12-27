package mcp

import (
	"context"
	"strings"
	"testing"
)

// SHOW-PROJ (D138): get_session and list_sessions of a project's session carry the project, the workspace, the agent and the path below the project (additive: `directory` is as before).
// A session that is no project's has no `project`.
type placeWsClaude struct {
	*fakeWsClaude
	place map[string][4]string // dir -> project, workspace, agent, path
}

func (p *placeWsClaude) ClientPlace(_ context.Context, dir string) (project, workspace, agent, path string, ok bool) {
	v, ok := p.place[dir]
	return v[0], v[1], v[2], v[3], ok
}

func TestAProjectSessionShowsItsProjectWorkspaceAgentAndPath(t *testing.T) {
	e := newDiscoveryEnv(t, true)
	f, id := enableWsClaude(t, e.s, "builder/cmd")
	p := &placeWsClaude{fakeWsClaude: f, place: map[string][4]string{f.work() + "/builder/cmd": {"api", "second", "builder", "cmd"}}}
	e.s.Claude = p
	want := map[string]any{"name": "api", "workspace": "second", "agent": "builder", "path": "cmd"}
	check := func(where string, m map[string]any) {
		t.Helper()
		got, _ := m["project"].(map[string]any)
		if len(got) != len(want) {
			t.Errorf("%s: project = %v, want %v", where, m["project"], want)
			return
		}
		for k, v := range want {
			if got[k] != v {
				t.Errorf("%s: project.%s = %v, want %v", where, k, got[k], v)
			}
		}
		if d, _ := m["directory"].(string); d != f.root+"/builder/cmd" {
			t.Errorf("%s: the directory changed: %q", where, d)
		}
	}
	check("get_session", structured(t, invoke(t, e.client, "get_session", map[string]any{"session_id": id}, false)))
	for _, tool := range []string{"list_sessions", "find_sessions"} {
		found := false
		for _, s := range structured(t, invoke(t, e.client, tool, map[string]any{}, false))["sessions"].([]any) {
			m := s.(map[string]any)
			if m["session_id"] == id {
				found = true
				check(tool, m)
			} else if _, has := m["project"]; has {
				t.Errorf("%s: %v is no project's and has a project", tool, m["session_id"])
			}
		}
		if !found {
			t.Errorf("%s does not list the session", tool)
		}
	}
	// the agent is left out when it is not known; the path is always there ("" at the project's root)
	p.place[f.work()+"/builder/cmd"] = [4]string{"api", "main", "", ""}
	got := structured(t, invoke(t, e.client, "get_session", map[string]any{"session_id": id}, false))["project"].(map[string]any)
	if _, has := got["agent"]; has || got["path"] != "" || got["workspace"] != "main" {
		t.Errorf("an unknown agent: %v", got)
	}
	// no place: no project
	delete(p.place, f.work()+"/builder/cmd")
	if _, has := structured(t, invoke(t, e.client, "get_session", map[string]any{"session_id": id}, false))["project"]; has {
		t.Error("a session that is no project's has a project")
	}
	// an adapter without the seam: as before
	e.s.Claude = f
	if v := structured(t, invoke(t, e.client, "get_session", map[string]any{"session_id": id}, false)); v["project"] != nil || !strings.HasSuffix(v["directory"].(string), "/builder/cmd") {
		t.Errorf("an adapter without ClientPlace: %v", v)
	}
}
