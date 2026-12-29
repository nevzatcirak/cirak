package main

import (
	"context"
	"encoding/json"
	"github.com/nevzatcirak/cirak/internal/access"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
	"github.com/nevzatcirak/cirak/internal/dashboard"
	"github.com/nevzatcirak/cirak/internal/execution"
	"github.com/nevzatcirak/cirak/internal/mcpclient"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/wsbind"
)

// Task #1882 (the P2-1 of #1876 and #1878): ADR-022 A1 says the Bridge's clone root is operator configuration and is never shown. A bound workspace's lifecycle root IS
// `<projects.clone_root>/<name>`, and the sessions of a configured templated root are told as `<root>[/<rel>]` (#1842), so a project's sessions were told under the clone root by
// get_session, list_sessions, find_sessions, list_catalog and the dashboard. This test runs all five against the real harness, the real workspace runtime and the real binding rules
// with a bound workspace whose root is a fake clone root, and asserts that neither the clone root nor the state directory appears in any answer.

// boundRootBridge is rehearsalBridge with the binding's admission of a run-time directory (what wireProjectBindings adds): a project's workspace is admitted by the binding rules, the
// clone root being under no approved root. It also returns the dashboard's source.
func boundRootBridge(t *testing.T, r *e2eRig, b func(*workspaceRuntime) *wsbind.Binder) (*sdk.ClientSession, dashboard.Source) {
	t.Helper()
	c := newCSCheck(t)
	c.roots = []string{r.root}
	locks := filepath.Join(realDir(t), "locks")
	if err := os.Mkdir(locks, 0o700); err != nil {
		t.Fatal(err)
	}
	c.env["CIRAK_WRITER_LOCK_DIR"] = locks
	old := claudeSpawnerOverride
	claudeSpawnerOverride = r.spawner()
	t.Cleanup(func() { claudeSpawnerOverride = old })
	oldUID, oldHome := claudeCallerUID, claudeCallerHome
	claudeCallerUID = func() int { return fakeUID }
	claudeCallerHome = func() (string, error) { return c.f.home, nil }
	t.Cleanup(func() { claudeCallerUID, claudeCallerHome = oldUID, oldHome })
	c.env["CIRAK_CLAUDE_HOME"] = c.f.home
	envf := func(k string) string { return c.env[k] }
	harness, err := openClaudeAtFS(envf, claudeGetenv, c.roots, nil, false, c.cfg, csTrustingFS{cmd: c.env["CIRAK_CLAUDE_COMMAND"], uid: fakeUID})
	if err != nil || harness == nil {
		t.Fatalf("the single-user harness: %v", err)
	}
	t.Cleanup(func() { harness.Close() })
	rt := &workspaceRuntime{provider: r.p, registry: workspace.NewRegistry(r.store), state: r.state, configured: r.state + "/.", ensurer: r.ens}
	rt.installInto(harness)
	policy, err := newPolicy(func(k string) string {
		if k == "CIRAK_ALLOWED_ROOTS" {
			return r.root
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	wireClaudeRootAdmission(harness, policy)
	harness.SetWorkspaceRootCheck(boundWorkspaceCheck(policy, admitsBound(b(rt)))) // as wireProjectBindings does

	cfgPath := filepath.Join(realDir(t), "lifecycle.json")
	if err := os.WriteFile(cfgPath, []byte(`{"roots":[{"path":"`+r.root+`","modes":["create"],"template":"go-worker","max_depth":2}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	lc, err := openLifecycle(func(k string) string {
		if k == "CIRAK_LIFECYCLE_CONFIG" {
			return cfgPath
		}
		return ""
	}, os.Geteuid(), false)
	if err != nil {
		t.Fatalf("the lifecycle configuration: %v", err)
	}
	t.Cleanup(lc.Close)
	lc.setWorkspaces(rt)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { // an OpenCode with no session: the catalog asks it too
		w.Header().Set("Content-Type", "application/json")
		if q.URL.Path == "/session" || q.URL.Path == "/project" {
			_, _ = w.Write([]byte("[]"))
			return
		}
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(up.Close)
	oc, err := opencode.New(up.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	runs := execution.NewWithTiming(&relayRunner{directory: r.root}, 30*time.Second, 50*time.Millisecond)
	t.Cleanup(runs.Close)
	srv := newMCPServer(oc, runs, strings.Repeat("t", 32), policy, nil, false, harness)
	lc.apply(srv, runs)
	front := httptest.NewServer(srv)
	t.Cleanup(front.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cs, err := mcpclient.Connect(ctx, front.URL, srv.Token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, srv.DashboardSource(nil)
}

func TestAProjectsSessionsNeverTellTheCloneRootInAnyToolOrTheDashboard(t *testing.T) {
	r := newE2ERig(t)
	cloneRoot := filepath.Join(realDir(t), "fake-clone-root-7f3a")
	project := filepath.Join(cloneRoot, "api")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id := workspaceIDFor(e2eBridge, project)
	if _, err := r.p.Create(ctx, workspace.Spec{ID: id, Root: project, Template: "go-worker", Binding: workspace.Binding{Project: "api", Remote: "acme/api", Dev: 7, Ino: 99}}); err != nil {
		t.Fatalf("the bound workspace: %v", err)
	}
	// a session of that workspace, as the container's CLI leaves it: its directory is /work/pkg and its transcript is named by the uuid
	const uuid = "0b7d6c1e-4f5a-4b8c-9d2e-1a2b3c4d5e6f"
	if err := os.MkdirAll(filepath.Join(r.state, string(id), "work", "pkg"), 0o700); err != nil {
		t.Fatal(err)
	}
	tr := filepath.Join(r.state, string(id), "claude", "projects", e2eEncode("/work/pkg"), uuid+".jsonl")
	if err := os.MkdirAll(filepath.Dir(tr), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tr, []byte(`{"type":"user","sessionId":"`+uuid+`","cwd":"/work/pkg","message":{"role":"user","content":"hello"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	sid := "claudecode:" + uuid
	reg := bindReg{"api": {Name: "api", Remote: "acme/api", State: projects.StateCloned}}
	cs, src := boundRootBridge(t, r, func(rt *workspaceRuntime) *wsbind.Binder {
		return wsbind.New(cloneRoot, []string{"acme"}, reg, rt.Registry(), func(string, string) (uint64, uint64, error) { return 7, 99, nil })
	})

	clean := func(what string, v any) {
		t.Helper()
		b, _ := json.Marshal(v)
		for _, bad := range []string{cloneRoot, "fake-clone-root-7f3a", r.state} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s tells %q: %s", what, bad, b)
			}
		}
	}
	// 1. get_session: found (not refused), and told as the path below the project
	got := rcall(t, cs, "get_session", map[string]any{"session_id": sid})
	clean("get_session", got)
	if got["session_id"] != sid || got["directory"] != "pkg" {
		t.Errorf("get_session = %v, want the directory \"pkg\"", got)
	}
	// 2. list_sessions and find_sessions: the session is there, under the same form
	for _, tool := range []string{"list_sessions", "find_sessions"} {
		res := rcall(t, cs, tool, map[string]any{})
		clean(tool, res)
		var seen bool
		for _, e := range res["sessions"].([]any) {
			if m := e.(map[string]any); m["session_id"] == sid {
				seen = true
				if m["directory"] != "pkg" {
					t.Errorf("%s: directory %v", tool, m["directory"])
				}
			}
		}
		if !seen {
			t.Errorf("%s does not list the project's session: %v", tool, res)
		}
	}
	// 3. list_catalog: it lists OpenCode sessions only today ("harnesses" has no claudecode), so there is no entry of a project's session to translate; whatever it says of roots and
	// aggregates must not carry the clone root either (and a Claude entry added later is covered by this check)
	cat := rcall(t, cs, "list_catalog", map[string]any{})
	clean("list_catalog", cat)
	// 4. the dashboard row
	rows, err := src.Sessions(access.WithPerson(ctx, "default")) // the handler of the console puts the person of the request here (ADR-044 P1); without one a list is empty
	if err != nil {
		t.Fatal(err)
	}
	clean("the dashboard rows", rows)
	var row bool
	for _, x := range rows {
		if x.ID == uuid || strings.Contains(x.ID, uuid) {
			row = true
		}
	}
	if !row {
		t.Errorf("the dashboard does not list the project's session: %d rows", len(rows))
	}
}
