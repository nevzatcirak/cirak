package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nevzatcirak/cirak/internal/adapters/opencode"
)

// OC-C2 (#3242, ADR-038 A19 part 4, D266 (c)), part 1: create_session{project, harness: opencode} makes the agent its OWN workspace (one OpenCode agent for each container), its own copy of the
// repository, a name from the craft list, and the session is made by THAT workspace's OpenCode. The answer tells the truth in the terms of a project (no host path); a key is used once.

type ocWS struct {
	*projWS
	mu       sync.Mutex
	agentErr error
	made     int
	clientOf *httptest.Server
	cliErr   error
}

func (o *ocWS) ProjectOpenCodeAgent(ctx context.Context, root, subdir string) (string, string, WorkspaceView, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.made++
	if o.agentErr != nil {
		return "", "", WorkspaceView{}, o.agentErr
	}
	dir := "/work/turing"
	if subdir != "" {
		dir += "/" + subdir
	}
	return "turing", wsID, WorkspaceView{State: "running", Created: true, Name: "turing", Agent: "turing", Dir: dir}, nil
}

func (o *ocWS) OpenCodeClient(ctx context.Context, workspaceID string) (*opencode.Client, error) {
	if o.cliErr != nil {
		return nil, o.cliErr
	}
	return opencode.New(o.clientOf.URL, "", "")
}

type ocNative struct {
	mu   sync.Mutex
	dirs []string
	body []string
	dir  string // the directory the answer claims ("" = the one asked for)
	fail int    // an HTTP status to answer instead of a session
	drop bool   // close the connection with no answer (the outcome is unknown)
}

func (n *ocNative) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/session" {
		http.NotFound(w, r)
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	d := r.URL.Query().Get("directory")
	n.dirs = append(n.dirs, d)
	var b map[string]any
	_ = json.NewDecoder(r.Body).Decode(&b)
	raw, _ := json.Marshal(b)
	n.body = append(n.body, string(raw))
	if n.drop {
		if hj, ok := w.(http.Hijacker); ok {
			if c, _, err := hj.Hijack(); err == nil {
				_ = c.Close()
			}
		}
		return
	}
	if n.fail != 0 {
		w.WriteHeader(n.fail)
		return
	}
	if n.dir != "" {
		d = n.dir
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"id": "ses_ocagent0001", "directory": d, "title": "t"})
}

func (n *ocNative) count() int { n.mu.Lock(); defer n.mu.Unlock(); return len(n.dirs) }

func ocEnv(t *testing.T) (*createEnv, *fakeCreator, *ocWS, *ocNative) {
	t.Helper()
	e, f, pw, _ := projEnv(t, "")
	n := &ocNative{}
	srv := httptest.NewServer(n)
	t.Cleanup(srv.Close)
	o := &ocWS{projWS: pw, clientOf: srv}
	e.cc.SetWorkspaces(o)
	e.cc.SetOpenCodeInWorkspaces(true)
	return e, f, o, n
}

func TestAnOpenCodeAgentOfAProjectGetsItsOwnWorkspaceAndTheSessionIsMadeByItsOpenCode(t *testing.T) {
	e, f, o, n := ocEnv(t)
	out, err := e.create(args{Project: "api", Harness: "opencode", Subdirectory: "pkg", IdempotencyKey: "key-ocag-0001"})
	if err != nil {
		t.Fatal(err)
	}
	if o.made != 1 || n.count() != 1 || f.n() != 0 {
		t.Fatalf("workspace calls %d, native creates %d, Claude bootstraps %d", o.made, n.count(), f.n())
	}
	if n.dirs[0] != "/work/turing/pkg" || !strings.Contains(n.body[0], `"hb_origin":"bridge"`) {
		t.Errorf("the session was made for %q with %s", n.dirs[0], n.body[0])
	}
	if out.SessionID != "opencode:ses_ocagent0001" || !out.Created || out.Root != "" || out.Directory != "pkg" {
		t.Errorf("answer %+v", out)
	}
	ws := out.Workspace
	if ws == nil || ws.ID != wsID || ws.Name != "turing" || ws.Agent != "turing" || ws.Directory != "/work/turing/pkg" || !ws.Created {
		t.Errorf("workspace %+v", ws)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), wsStateDir) || strings.Contains(string(raw), "/srv/clones") {
		t.Errorf("a host path reached the client: %s", raw)
	}
	if out.Profile != "" || out.Tools != "" || out.Limits != nil {
		t.Errorf("Claude fields on an OpenCode session: %+v", out)
	}
}

func TestTheSameKeyMakesOneWorkspaceAndOneSession(t *testing.T) {
	e, _, o, n := ocEnv(t)
	a := args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0002"}
	first, err := e.create(a)
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.create(a)
	if err != nil || !again.Replay || again.SessionID != first.SessionID || o.made != 1 || n.count() != 1 {
		t.Fatalf("replay: %+v %v made %d creates %d", again, err, o.made, n.count())
	}
}

func TestWithoutTheSwitchAnOpenCodeProjectAgentIsRefusedAsBeforeAndNothingIsMade(t *testing.T) {
	e, f, o, n := ocEnv(t)
	e.cc.SetOpenCodeInWorkspaces(false)
	_, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0003"})
	if err == nil || !strings.Contains(err.Error(), "workspace_opencode_not_wired") || o.made != 0 || n.count() != 0 || f.n() != 0 {
		t.Fatalf("%v; made %d creates %d", err, o.made, n.count())
	}
}

func TestAnOpenCodeSessionByRootOnATemplatedRootIsStillRefusedAndSaysWhere(t *testing.T) {
	e, _, o, n := ocEnv(t)
	_, err := e.create(args{Harness: "opencode", Root: boundRoot, IdempotencyKey: "key-ocag-0004"})
	if err == nil || !strings.Contains(err.Error(), "workspace_opencode_one_agent") || !strings.Contains(err.Error(), "project") || o.made != 0 || n.count() != 0 {
		t.Fatalf("%v", err)
	}
}

func TestARefusalOfTheWorkspaceSourceStartsNothingAndFreesTheKey(t *testing.T) {
	e, _, o, n := ocEnv(t)
	o.agentErr = &WorkspaceError{Reason: "workspace_quota"}
	_, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0005"})
	if codeOf(err) != "FORBIDDEN" || n.count() != 0 {
		t.Fatalf("%v creates %d", err, n.count())
	}
	o.agentErr = nil
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0005"}); err != nil {
		t.Fatalf("the key was not free again: %v", err)
	}
	// the workspace's OpenCode cannot be reached: a closed refusal, no native create
	o.cliErr = &WorkspaceError{Reason: "workspace_opencode_not_wired"}
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0006"}); err == nil || !strings.Contains(err.Error(), "workspace_opencode_not_wired") {
		t.Fatalf("no client: %v", err)
	}
}

func TestAnUnknownOutcomeOfTheNativeCreateIsNeverRetriedAndAWrongDirectoryIsNotUsed(t *testing.T) {
	e, _, _, n := ocEnv(t)
	n.fail = 500 // a definite refusal: nothing exists, the key is free again
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0007"}); err == nil || n.count() != 1 {
		t.Fatalf("%v creates %d", err, n.count())
	}
	n.fail, n.drop = 0, true // the connection ends with no answer: the session may exist
	if _, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0007"}); codeOf(err) != "UNKNOWN_OUTCOME" || n.count() != 2 {
		t.Fatalf("%v creates %d", err, n.count())
	}
	n.drop = false
	for i := 0; i < 2; i++ { // the same key answers the recorded outcome and POSTs nothing again
		_, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0007"})
		if codeOf(err) != "UNKNOWN_OUTCOME" || n.count() != 2 {
			t.Fatalf("retry %d: %v creates %d", i, err, n.count())
		}
	}
	n.dir = "/work/elsewhere"
	_, err := e.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0008"})
	if codeOf(err) != "UNKNOWN_OUTCOME" {
		t.Fatalf("a session in another directory: %v", err)
	}
}

func TestTheHourlyCapAndAModelAreCheckedBeforeAWorkspaceIsMade(t *testing.T) {
	e, _, o, _ := ocEnv(t)
	if _, err := e.create(args{Project: "api", Harness: "opencode", Model: "p/a", IdempotencyKey: "key-ocag-0009"}); err == nil || o.made != 0 {
		t.Fatalf("a model with no routing allowlist: %v made %d", err, o.made)
	}
	e2, _, o2, n2 := ocEnv(t)
	e2.cc.cfg.CreatePerHour = 1
	if _, err := e2.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0010"}); err != nil {
		t.Fatal(err)
	}
	_, err := e2.create(args{Project: "api", Harness: "opencode", IdempotencyKey: "key-ocag-0011"})
	if codeOf(err) != "SESSION_LIMIT" || o2.made != 1 || n2.count() != 1 {
		t.Fatalf("over the hourly cap: %v made %d creates %d", err, o2.made, n2.count())
	}
}
