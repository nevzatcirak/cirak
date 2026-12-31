package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-021 A1 slice S3 at the MCP layer: a claudecode: session admitted by root (single-user mode), its audit, discovery and
// the unchanged explicit-list path. The harness is a fake that implements the root-admission seam.

const rootClaudeUUID = "44444444-4444-4444-8444-444444444444"

type fakeRootClaude struct {
	*fakeClaude
	admit   map[string]claudecode.Session // uuid-form id -> resolved session
	admitFn func(ctx context.Context, id string) (claudecode.Session, error)
	list    []claudecode.Session
	listErr error
	calls   int
}

func (f *fakeRootClaude) AdmitByRoot(ctx context.Context, id string) (claudecode.Session, error) {
	f.calls++
	if f.admitFn != nil {
		return f.admitFn(ctx, id)
	}
	if s, ok := f.admit[id]; ok {
		return s, nil
	}
	return claudecode.Session{}, claudecode.ErrNotAdmitted
}

func (f *fakeRootClaude) ListByRoot(context.Context) ([]claudecode.Session, error) {
	return f.list, f.listErr
}

// Send must see the resolved root: the fake records the session it was asked for through the embedded fakeClaude.

func enableRootClaude(t *testing.T, bridge *Server) (*fakeRootClaude, string) {
	t.Helper()
	dir := filepath.Join(bridge.Policy.Roots[0], "claudeproj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	base := newFakeClaude()
	base.sess = nil // nothing on the explicit list
	f := &fakeRootClaude{fakeClaude: base, admit: map[string]claudecode.Session{}}
	id := claudecode.SessionPrefix + rootClaudeUUID
	f.admit[id] = claudecode.Session{ID: id, Root: dir, Admitted: &claudecode.Admitted{ID: id, UUID: rootClaudeUUID, Dir: dir}}
	f.list = []claudecode.Session{{ID: id, Root: dir}}
	base.sendOK = func(id string) bool { _, ok := f.admit[id]; return ok }
	bridge.Claude = f
	bridge.Policy.EnableClaudeRootAdmission()
	return f, id
}

func TestClaudeRootAdmittedSessionIsServedAndAuditedAsRoot(t *testing.T) {
	buf := captureLog(t)
	client, _, bridge, _ := integration(t, true)
	f, id := enableRootClaude(t, bridge)
	v := structured(t, invoke(t, client, "get_session", map[string]any{"session_id": id}, false))
	if v["session_id"] != id || !strings.HasSuffix(v["directory"].(string), "claudeproj") || v["harness"] != "claudecode" {
		t.Fatalf("get_session = %v", v)
	}
	before := f.calls
	r := invoke(t, client, "send_prompt", map[string]any{"session_id": id, "prompt": "go", "idempotency_key": "claude-root-0000001"}, false)
	if structured(t, r)["session_id"] != id {
		t.Fatalf("send_prompt = %v", structured(t, r))
	}
	if f.spawned != 1 {
		t.Fatalf("spawned %d", f.spawned)
	}
	// one send, one resolution: the chain resolved by the admission travels to the runner in the context (#785 P3)
	if f.calls-before != 1 || f.sendCtxAdmitted == nil || f.sendCtxAdmitted.ID != id {
		t.Fatalf("resolutions = %d, chain in the send context = %+v", f.calls-before, f.sendCtxAdmitted)
	}
	var found bool
	for _, l := range auditLines(t, buf) {
		if l["event"] == "prompt_submission" && l["outcome"] != "rejected" {
			if l["admitted_by"] != "root" {
				t.Fatalf("admitted_by = %v, want root", l["admitted_by"])
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("no accepted prompt line in %v", auditLines(t, buf))
	}
}

func TestClaudeRootAdmissionRefusesWhatTheResolutionRefuses(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f, _ := enableRootClaude(t, bridge)
	unknown := claudecode.SessionPrefix + "55555555-5555-4555-8555-555555555555"
	if txt := toolText(invoke(t, client, "get_session", map[string]any{"session_id": unknown}, true)); !strings.Contains(txt, "NOT_FOUND") {
		t.Fatalf("an unresolvable session: %q", txt)
	}
	// a resolution outside every root is refused by the workspace check, whatever the fake says
	out := filepath.Join(os.TempDir(), "claude-root-outside")
	_ = os.MkdirAll(out, 0o755)
	t.Cleanup(func() { _ = os.RemoveAll(out) })
	id := claudecode.SessionPrefix + rootClaudeUUID
	f.admit[id] = claudecode.Session{ID: id, Root: out}
	if txt := toolText(invoke(t, client, "send_prompt", map[string]any{"session_id": id, "prompt": "x", "idempotency_key": "claude-root-0000002"}, true)); !strings.Contains(txt, "FORBIDDEN") || f.spawned != 0 {
		t.Fatalf("a directory outside the roots: %q (spawned %d)", txt, f.spawned)
	}
}

func TestClaudeRootAdmissionBudgetFailureIsExplicitAndSpawnsNothing(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f, id := enableRootClaude(t, bridge)
	f.admitFn = func(context.Context, string) (claudecode.Session, error) {
		return claudecode.Session{}, claudecode.ErrBudget
	}
	txt := toolText(invoke(t, client, "send_prompt", map[string]any{"session_id": id, "prompt": "x", "idempotency_key": "claude-root-0000003"}, true))
	if !strings.Contains(txt, "UPSTREAM_FAILURE") || f.spawned != 0 {
		t.Fatalf("budget failure: %q (spawned %d)", txt, f.spawned)
	}
}

func TestClaudeRootAdmissionIsOffWithoutThePolicyRule(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	f, id := enableRootClaude(t, bridge)
	q, err := bridge.Policy, error(nil)
	_ = q
	_ = err
	bridge.Policy = clonePolicyWithoutClaudeRoot(t, bridge)
	if txt := toolText(invoke(t, client, "get_session", map[string]any{"session_id": id}, true)); !strings.Contains(txt, "NOT_FOUND") && !strings.Contains(txt, "FORBIDDEN") {
		t.Fatalf("without the rule: %q", txt)
	}
	if f.calls != 0 {
		t.Fatalf("the resolution ran (%d) although the policy rule is off", f.calls)
	}
}

func TestClaudeRootAdmissionListsTheAdmittedSessionsAndSurvivesABudgetFailure(t *testing.T) {
	e := newDiscoveryEnv(t, false)
	dir := filepath.Join(e.root, "claudeproj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	id := claudecode.SessionPrefix + rootClaudeUUID
	base := newFakeClaude()
	base.sess = nil
	f := &fakeRootClaude{fakeClaude: base, admit: map[string]claudecode.Session{id: {ID: id, Root: dir}}, list: []claudecode.Session{{ID: id, Root: dir}}}
	e.s.Claude = f
	e.s.Policy.EnableClaudeRootAdmission()
	for _, tool := range []string{"list_sessions", "find_sessions"} {
		ids := sessionIDs(t, invoke(t, e.client, tool, map[string]any{}, false))
		if strings.Join(ids, ",") != id+",opencode:ses_oc" {
			t.Errorf("%s = %v, want the root-admitted Claude session and the OpenCode one", tool, ids)
		}
	}
	// a discovery that fails its budget returns the Claude part as unavailable, never a partial set, and the rest survives
	f.listErr = claudecode.ErrBudget
	for _, tool := range []string{"list_sessions", "find_sessions"} {
		ids := sessionIDs(t, invoke(t, e.client, tool, map[string]any{}, false))
		if strings.Join(ids, ",") != "opencode:ses_oc" {
			t.Errorf("%s after a failed discovery = %v", tool, ids)
		}
	}
	// a listed session whose directory is outside every root is dropped from the listing (per-candidate revalidation)
	f.listErr = nil
	out := filepath.Join(os.TempDir(), "claude-root-outside-list")
	_ = os.MkdirAll(out, 0o755)
	t.Cleanup(func() { _ = os.RemoveAll(out) })
	f.list = []claudecode.Session{{ID: id, Root: out}}
	if ids := sessionIDs(t, invoke(t, e.client, "list_sessions", map[string]any{}, false)); strings.Join(ids, ",") != "opencode:ses_oc" {
		t.Errorf("an outside directory was listed: %v", ids)
	}
	_ = errors.Is
}

func TestClaudeExplicitListStillAdmitsByTheACL(t *testing.T) {
	buf := captureLog(t)
	client, _, bridge, _ := integration(t, true)
	f := enableClaude(t, bridge) // the explicit list (two-user shape)
	r := invoke(t, client, "send_prompt", map[string]any{"session_id": claudeGlobal, "prompt": "go", "idempotency_key": "claude-acl-00000001"}, false)
	_ = r
	if f.spawned != 1 {
		t.Fatalf("spawned %d", f.spawned)
	}
	for _, l := range auditLines(t, buf) {
		if l["event"] == "prompt_submission" && l["outcome"] != "rejected" && l["admitted_by"] != "acl" {
			t.Fatalf("admitted_by = %v, want acl", l["admitted_by"])
		}
	}
}

func toString(m map[string]any) string {
	return strings.ReplaceAll(strings.TrimSpace(jsonString(m)), "\n", "")
}

func jsonString(m map[string]any) string {
	b, _ := json.Marshal(m)
	return string(b)
}

// clonePolicyWithoutClaudeRoot returns a policy with the same roots and sessions and the third rule OFF.
func clonePolicyWithoutClaudeRoot(t *testing.T, bridge *Server) *security.Policy {
	t.Helper()
	sessions := []string{}
	for id := range bridge.Policy.Sessions {
		sessions = append(sessions, id)
	}
	p, err := security.New(bridge.Policy.Roots, sessions)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func (f *fakeRootClaude) RootAdmission() bool { return true }

// R3-LIVE (#809 R3-4), changed by MODEL-PER-AGENT (D225): without harness.claude.models the capabilities name the four aliases of Claude Code (models, default_model "default") and say in
// models_reason what each is and that an operator's list names others; with a list, models is that list and there is no reason.
func TestClaudeCapabilitiesSayWhyNoModelCanBeSelectedInSingleUserMode(t *testing.T) {
	client, _, bridge, _ := integration(t, true)
	_, id := enableRootClaude(t, bridge)
	c := structured(t, invoke(t, client, "get_harness_capabilities", map[string]any{"session_id": id}, false))
	blk, _ := c["claudecode"].(map[string]any)
	if blk == nil {
		t.Fatalf("capabilities = %v", c)
	}
	reason, _ := blk["models_reason"].(string)
	if !strings.Contains(reason, "harness.claude.models is not set") || !strings.Contains(reason, "default (what runs when none is said), opus, sonnet, haiku") || blk["default_model"] != "default" || strings.Join(anyStrings(blk["models"]), ",") != "default,opus,sonnet,haiku" {
		t.Fatalf("single_user capabilities: %v", blk)
	}
	// a configured Claude model list (the two-user routing) is stated as models and gets no reason
	bridge.Routing = &RoutingConfig{ClaudeModels: []string{"claude-sonnet-5-5"}, ClaudeDefault: "claude-sonnet-5-5"}
	c = structured(t, invoke(t, client, "get_harness_capabilities", map[string]any{"session_id": id}, false))
	blk, _ = c["claudecode"].(map[string]any)
	if _, has := blk["models_reason"]; has || blk["default_model"] != "claude-sonnet-5-5" {
		t.Fatalf("with a model list: %v", blk)
	}
}
