package opencode

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The three documented permission shapes must never fail the agent list: the SDK object with a
// record-valued bash, the runtime PermissionV1 ruleset array, and the flat string object some
// fixtures use. An unknown shape degrades to an empty summary, never an error.
func TestAgentInfosDecodesPermissionShapes(t *testing.T) {
	body := `[
 {"name":"flat","mode":"primary","permission":{"edit":"allow","bash":"deny"}},
 {"name":"sdk","mode":"primary","permission":{"edit":"ask","bash":{"*":"allow","git *":"deny"},"webfetch":"allow"}},
 {"name":"rules","mode":"subagent","permission":[{"permission":"edit","pattern":"*","action":"deny"},{"permission":"bash","pattern":"*","action":"ask"}]},
 {"name":"unknown","mode":"primary","permission":{"edit":{"nested":true},"bash":42}}
]`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/agent" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer ts.Close()
	c, err := New(ts.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	infos, err := c.AgentInfos(context.Background())
	if err != nil {
		t.Fatalf("AgentInfos: %v", err)
	}
	if len(infos) != 4 {
		t.Fatalf("agents = %d", len(infos))
	}
	want := map[string]map[string]string{
		"flat":    {"edit": "allow", "bash": "deny"},
		"sdk":     {"edit": "ask", "bash": "allow"},
		"rules":   {"edit": "deny", "bash": "ask"},
		"unknown": {},
	}
	for _, a := range infos {
		got := a.PermissionSummary()
		w, ok := want[a.Name]
		if !ok {
			t.Fatalf("unexpected agent %q", a.Name)
		}
		for k, v := range w {
			if got[k] != v {
				t.Errorf("%s %s = %q, want %q (summary %v)", a.Name, k, got[k], v, got)
			}
		}
		if a.Name == "unknown" && len(got) != 0 {
			t.Errorf("unknown shape must give an empty summary, got %v", got)
		}
	}
	// The existing discovery decoder keeps its exact shape and must also tolerate every shape.
	agents, err := c.Agents(context.Background())
	if err != nil {
		t.Fatalf("Agents must still decode every shape: %v", err)
	}
	if len(agents) != 4 {
		t.Fatalf("Agents returned %d", len(agents))
	}
}
