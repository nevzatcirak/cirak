package mcp

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
)

// Task #1842 (live on rc.20): a Claude session of a Docker workspace is found by the Bridge, and get_session and send_prompt answered FORBIDDEN "workspace not authorized". The session's
// directory is `<state_dir>/<id>/work[/<rel>]`, under no ACL root by design; the runner asked the harness's own check (workspace first, then host), the MCP server asked the Policy
// about the state directory and never got the translation. These tests use an adapter whose own check and directory translation are the real ones' shape, over the MCP client.

const (
	wsAdmitUUID  = "66666666-6666-4666-8666-666666666666"
	wsAdmitState = "/var/lib/test-ws-state/ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// fakeWsClaude is a root-admitting adapter with the harness's CheckRoot and ClientDir: dir is a workspace's when it lies under its work directory.
type fakeWsClaude struct {
	*fakeRootClaude
	root    string // the workspace's lifecycle root
	allow   bool   // the answer of the workspace check for the workspace's directories
	checkEr error
	asked   []string
}

func (f *fakeWsClaude) work() string { return wsAdmitState + "/work" }

func (f *fakeWsClaude) CheckRoot(_ context.Context, _, dir string) (bool, error) {
	f.asked = append(f.asked, dir)
	if dir == f.work() || strings.HasPrefix(dir, f.work()+"/") {
		return f.allow, f.checkEr // an adapter that says yes and an error at once: the error is never an admission
	}
	return false, nil // a host directory: the host's check is the Policy's, which this fake does not install
}

func (f *fakeWsClaude) ClientDir(_ context.Context, dir string) string {
	switch {
	case dir == f.work():
		return f.root
	case strings.HasPrefix(dir, f.work()+"/"):
		return f.root + strings.TrimPrefix(dir, f.work())
	case strings.HasPrefix(dir, wsAdmitState):
		return ""
	}
	return dir
}

func enableWsClaude(t *testing.T, bridge *Server, rel string) (*fakeWsClaude, string) {
	t.Helper()
	base := newFakeClaude()
	base.sess = nil
	rc := &fakeRootClaude{fakeClaude: base, admit: map[string]claudecode.Session{}}
	f := &fakeWsClaude{fakeRootClaude: rc, root: bridge.Policy.Roots[0] + "/lifecycle-root", allow: true}
	dir := f.work()
	if rel != "" {
		dir += "/" + rel
	}
	id := claudecode.SessionPrefix + wsAdmitUUID
	rc.admit[id] = claudecode.Session{ID: id, Root: dir, Admitted: &claudecode.Admitted{ID: id, UUID: wsAdmitUUID, Dir: dir}}
	rc.list = []claudecode.Session{{ID: id, Root: dir}}
	base.sendOK = func(id string) bool { _, ok := rc.admit[id]; return ok }
	bridge.Claude = f
	bridge.Policy.EnableClaudeRootAdmission()
	return f, id
}

func TestAWorkspaceSessionIsAdmittedByTheHarnessCheckAndShownUnderItsRoot(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f, id := enableWsClaude(t, bridge, "pkg/sub")
	if ok, _ := bridge.Policy.AllowsContext(context.Background(), id, f.work()+"/pkg/sub"); ok {
		t.Fatal("the Policy allows the state directory: the ACL must never be widened to it")
	}
	v := structured(t, invoke(t, client, "get_session", map[string]any{"session_id": id}, false))
	if v["session_id"] != id || v["directory"] != f.root+"/pkg/sub" {
		t.Fatalf("get_session = %v, want the directory %s", v, f.root+"/pkg/sub")
	}
	r := invoke(t, client, "send_prompt", map[string]any{"session_id": id, "prompt": "go", "idempotency_key": "ws-admit-0000001"}, false)
	if structured(t, r)["session_id"] != id || f.spawned != 1 {
		t.Fatalf("send_prompt = %v (spawned %d)", structured(t, r), f.spawned)
	}
}

func TestAWorkspaceSessionTheHarnessRefusesIsRefusedAndNoStatePathIsTold(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f, id := enableWsClaude(t, bridge, "")
	f.allow = false
	for name, call := range map[string]func() string{
		"get_session": func() string {
			return toolText(invoke(t, client, "get_session", map[string]any{"session_id": id}, true))
		},
		"send_prompt": func() string {
			return toolText(invoke(t, client, "send_prompt", map[string]any{"session_id": id, "prompt": "x", "idempotency_key": "ws-admit-0000002"}, true))
		},
	} {
		txt := call()
		if !strings.Contains(txt, "FORBIDDEN") || strings.Contains(txt, wsAdmitState) || strings.Contains(txt, "test-ws-state") {
			t.Errorf("%s: %q", name, txt)
		}
	}
	if f.spawned != 0 {
		t.Errorf("spawned %d", f.spawned)
	}
}

func TestAWorkspaceCheckThatCannotAnswerFailsClosedWithoutAPath(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f, id := enableWsClaude(t, bridge, "")
	f.checkEr = errors.New("claude: the workspaces of this Bridge could not be read")
	txt := toolText(invoke(t, client, "get_session", map[string]any{"session_id": id}, true))
	if strings.Contains(txt, wsAdmitState) || strings.Contains(txt, "test-ws-state") || strings.Contains(txt, "OK") && !strings.Contains(txt, "UPSTREAM") && !strings.Contains(txt, "FORBIDDEN") {
		t.Fatalf("a failed workspace check: %q", txt)
	}
	if f.spawned != 0 {
		t.Errorf("spawned %d", f.spawned)
	}
}

func TestADirectoryThatCannotBeTranslatedIsNeverTheStatePath(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f, id := enableWsClaude(t, bridge, "x")
	f.root = "" // the translation has nothing to say: it answers "" for the workspace's directory, and the view must not fall back to the raw path
	v := structured(t, invoke(t, client, "get_session", map[string]any{"session_id": id}, false))
	if d, _ := v["directory"].(string); strings.Contains(d, "test-ws-state") {
		t.Fatalf("the state directory was told: %v", v)
	}
}

// The listing, the catalog and the dashboard share claudeRootSessions: a workspace session is listed only when the harness admits its directory, and under its root.
func TestTheListingAdmitsAWorkspaceSessionByTheHarnessCheckAndShowsItsRoot(t *testing.T) {
	e := newDiscoveryEnv(t, true)
	f, id := enableWsClaude(t, e.s, "pkg")
	for _, tool := range []string{"list_sessions", "find_sessions"} {
		res := invoke(t, e.client, tool, map[string]any{}, false)
		got := map[string]string{}
		for _, s := range structured(t, res)["sessions"].([]any) {
			m := s.(map[string]any)
			got[m["session_id"].(string)], _ = m["directory"].(string)
		}
		if got[id] != f.root+"/pkg" {
			t.Errorf("%s: the workspace session's directory = %q, want %q (all: %v)", tool, got[id], f.root+"/pkg", got)
		}
		for sid, d := range got {
			if strings.Contains(d, "test-ws-state") {
				t.Errorf("%s: %s tells the state directory: %q", tool, sid, d)
			}
		}
	}
	f.allow = false
	for _, tool := range []string{"list_sessions", "find_sessions"} {
		for _, sid := range sessionIDs(t, invoke(t, e.client, tool, map[string]any{}, false)) {
			if sid == id {
				t.Errorf("%s lists a workspace session the harness refuses", tool)
			}
		}
	}
}

// The dashboard row of a workspace session tells its root too (task #1842): the page is a client, and the state directory is not told to it.
func TestTheDashboardRowOfAWorkspaceSessionIsToldUnderItsRootAndCountsThere(t *testing.T) {
	d, _ := histSource(t, &histReader{hist: map[string]claudecode.ReadResult{}, calls: map[string]int{}})
	bridge := d.cl
	f, id := enableWsClaude(t, bridge, "pkg")
	sess := claudecode.Session{ID: id, Root: f.work() + "/pkg"}
	r := d.claudeRow(liveView(), sess)
	if r.Root != f.root+"/pkg" {
		t.Fatalf("the row's root = %q, want %q", r.Root, f.root+"/pkg")
	}
	if strings.Contains(r.Root, "test-ws-state") {
		t.Fatalf("the dashboard row tells the state directory: %q", r.Root)
	}
	// a host session is shown as it is, and a directory the adapter cannot translate is shown as nothing, never as the state path
	if r := d.claudeRow(liveView(), claudecode.Session{ID: id, Root: "/srv/proj"}); r.Root != "/srv/proj" {
		t.Errorf("a host directory: %q", r.Root)
	}
	if r := d.claudeRow(liveView(), claudecode.Session{ID: id, Root: wsAdmitState + "/claude"}); r.Root != "" {
		t.Errorf("an untranslatable state directory: %q", r.Root)
	}
}
