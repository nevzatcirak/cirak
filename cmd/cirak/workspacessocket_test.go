package main

import (
	"bytes"
	"context"
	"errors"
	"github.com/nevzatcirak/cirak/internal/reasontext"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/workspace"
)

// ADR-038 A6 TF1c: the Bridge's half of the console's workspace start and stop. Fakes only: no daemon, no container, no real manager.

const (
	wspA      = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"
	wspCanary = "CANARY-/var/lib/cirak/ws-state-token-ghp_0123456789"
)

type fakeWspActor struct {
	mu    sync.Mutex
	calls []string
	ctxs  []context.Context
	errs  []error // ctx.Err() at the moment of the call
	err   error
	block chan struct{}
}

func (f *fakeWspActor) do(ctx context.Context, verb string, id workspace.ID) error {
	f.mu.Lock()
	f.calls = append(f.calls, verb+" "+string(id))
	f.ctxs = append(f.ctxs, ctx)
	f.errs = append(f.errs, ctx.Err())
	err, block := f.err, f.block
	f.mu.Unlock()
	if block != nil {
		<-block
	}
	return err
}
func (f *fakeWspActor) StartNow(ctx context.Context, id workspace.ID) error {
	return f.do(ctx, "start", id)
}
func (f *fakeWspActor) StopNow(ctx context.Context, id workspace.ID) error {
	return f.do(ctx, "stop", id)
}
func (f *fakeWspActor) StopAnyway(ctx context.Context, id workspace.ID) error {
	return f.do(ctx, "stop_anyway", id)
}
func (f *fakeWspActor) ClearCache(ctx context.Context, id workspace.ID) error {
	return f.do(ctx, "clear_cache", id)
}
func (f *fakeWspActor) Remove(ctx context.Context, id workspace.ID) error {
	return f.do(ctx, "remove", id)
}
func (f *fakeWspActor) ArchiveAgent(ctx context.Context, id workspace.ID, agent string) error {
	return f.do(ctx, "archive_agent "+agent, id)
}
func (f *fakeWspActor) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

type wspRig struct {
	svc   *workspacesService
	actor *fakeWspActor
	gate  string
	audit []workspacesAudit
}

func newWspRig(t *testing.T, gate string) *wspRig {
	t.Helper()
	rig := &wspRig{actor: &fakeWspActor{}, gate: gate}
	rig.svc = &workspacesService{actor: rig.actor, audit: func(a workspacesAudit) { rig.audit = append(rig.audit, a) },
		userGate: func() (string, string) { return rig.gate, "detail with /proc/12/exe" },
		template: func(context.Context, workspace.ID) string { return "standard" }}
	return rig
}

func (r *wspRig) post(path, body string, mods ...func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cirak-Operator", "nevzatcirak")
	for _, m := range mods {
		if m != nil {
			m(req)
		}
	}
	w := httptest.NewRecorder()
	r.svc.ServeHTTP(w, req)
	return w
}

func TestTheWorkspacesSocketStartsAndStopsOneWorkspaceAndAuditsIt(t *testing.T) {
	rig := newWspRig(t, "")
	for _, verb := range []string{"start", "stop"} {
		w := rig.post("/workspaces/"+wspA+"/"+verb, `{}`)
		if w.Code != 200 || w.Body.String() != `{}` {
			t.Fatalf("%s: %d %s", verb, w.Code, w.Body.String())
		}
	}
	if got := strings.Join(rig.actor.calls, ","); got != "start "+wspA+",stop "+wspA {
		t.Errorf("calls %s", got)
	}
	want := []workspacesAudit{
		{Operator: "nevzatcirak", Workspace: wspA, Template: "standard", Action: "start", Outcome: "accepted"},
		{Operator: "nevzatcirak", Workspace: wspA, Template: "standard", Action: "stop", Outcome: "accepted"},
	}
	if len(rig.audit) != 2 || rig.audit[0] != want[0] || rig.audit[1] != want[1] {
		t.Errorf("audit %+v", rig.audit)
	}
}

func TestTheWorkspacesSocketRefusesEverythingElseBeforeTheManagerIsAsked(t *testing.T) {
	big := `{"pad":"` + strings.Repeat("x", 5000) + `"}`
	for _, tc := range []struct {
		name   string
		path   string
		body   string
		mod    func(*http.Request)
		gate   string
		status int
		reason string
	}{
		{"a delete path", "/workspaces/" + wspA + "/delete", `{}`, nil, "", 404, "path"},
		{"a page path", "/workspaces/" + wspA, `{}`, nil, "", 404, "path"},
		{"the list", "/workspaces", `{}`, nil, "", 404, "path"},
		{"another surface", "/profiles/default", `{}`, nil, "", 404, "path"},
		{"a bad ID", "/workspaces/ws_AAAAAAAAAAAAAAAAAAAAAAAAAA/start", `{}`, nil, "", 404, "path"},
		{"a short ID", "/workspaces/ws_aaaa/start", `{}`, nil, "", 404, "path"},
		{"an extra segment", "/workspaces/" + wspA + "/start/x", `{}`, nil, "", 404, "path"},
		{"a query", "/workspaces/" + wspA + "/start?x=1", `{}`, nil, "", 404, "path"},
		{"GET", "/workspaces/" + wspA + "/start", `{}`, func(r *http.Request) { r.Method = "GET" }, "", 405, "method"},
		{"PUT", "/workspaces/" + wspA + "/start", `{}`, func(r *http.Request) { r.Method = "PUT" }, "", 405, "method"},
		{"no operator", "/workspaces/" + wspA + "/start", `{}`, func(r *http.Request) { r.Header.Del("X-Cirak-Operator") }, "", 403, "operator"},
		{"a bad operator", "/workspaces/" + wspA + "/start", `{}`, func(r *http.Request) { r.Header.Set("X-Cirak-Operator", "a b;rm") }, "", 403, "operator"},
		{"the same user", "/workspaces/" + wspA + "/start", `{}`, nil, gateSameUser, 403, gateSameUser},
		{"an owner that cannot be told", "/workspaces/" + wspA + "/stop", `{}`, nil, gateOwnerUnknown, 403, gateOwnerUnknown},
		{"a form content type", "/workspaces/" + wspA + "/start", `{}`, func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }, "", 400, "content_type"},
		{"no content type", "/workspaces/" + wspA + "/start", `{}`, func(r *http.Request) { r.Header.Del("Content-Type") }, "", 400, "content_type"},
		{"a body over 4 KiB", "/workspaces/" + wspA + "/start", big, nil, "", 400, "body"},
		{"a field", "/workspaces/" + wspA + "/start", `{"updated_at":1}`, nil, "", 400, "json"},
		{"a duplicate key", "/workspaces/" + wspA + "/start", `{"a":1,"a":2}`, nil, "", 400, "json"},
		{"trailing data", "/workspaces/" + wspA + "/start", `{}{}`, nil, "", 400, "json"},
		{"an empty body", "/workspaces/" + wspA + "/start", ``, nil, "", 400, "json"},
		{"null", "/workspaces/" + wspA + "/stop", `null`, nil, "", 400, "json"},
	} {
		rig := newWspRig(t, tc.gate)
		w := rig.post(tc.path, tc.body, tc.mod)
		if w.Code != tc.status {
			t.Errorf("%s: %d %s, want %d", tc.name, w.Code, w.Body.String(), tc.status)
		}
		if rig.actor.count() != 0 {
			t.Errorf("%s: the manager was asked", tc.name)
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Reason != tc.reason {
			t.Errorf("%s: audit %+v, want one refusal %q", tc.name, rig.audit, tc.reason)
		}
		if strings.Contains(w.Body.String(), "/proc") || strings.Contains(w.Body.String(), "detail") {
			t.Errorf("%s: the gate's detail is in the answer: %s", tc.name, w.Body.String())
		}
	}
}

func TestTheWorkspacesSocketAnswersOnlyClosedWords(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   string
		reason string
	}{
		{"busy", &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}, 409, "CONFLICT", "workspace_busy"},
		{"dormant", &workspace.Error{Code: workspace.CodeForbidden, Reason: "workspace_dormant"}, 409, "CONFLICT", "workspace_dormant"},
		{"unknown workspace", &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonUnknown}, 404, "NOT_FOUND", "workspace_unknown"},
		{"the start cap", &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota}, 503, "UPSTREAM_FAILURE", "workspace_quota"},
		{"unavailable", &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonUnavailable}, 503, "UPSTREAM_FAILURE", "workspace_unavailable"},
		{"an invalid input", &workspace.Error{Code: workspace.CodeInvalid, Reason: workspace.ReasonInvalidSpec}, 400, "INVALID_INPUT", "invalid_spec"},
		{"a reason with a path in it", &workspace.Error{Code: workspace.CodeForbidden, Reason: wspCanary}, 409, "CONFLICT", "workspace_unavailable"},
		{"an error that is not a workspace error", errors.New(wspCanary), 500, "INTERNAL", "workspace_unavailable"},
		{"a code the table does not know", &workspace.Error{Code: wspCanary, Reason: "workspace_busy"}, 500, "INTERNAL", "workspace_unavailable"},
	} {
		rig := newWspRig(t, "")
		rig.actor.err = tc.err
		var logs bytes.Buffer
		old := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
		oldOut := log.Writer()
		log.SetOutput(&logs)
		w := rig.post("/workspaces/"+wspA+"/stop", `{}`)
		slog.SetDefault(old)
		log.SetOutput(oldOut)
		want := `{"error_code":"` + tc.code + `","reason":"` + tc.reason + `"}`
		if w.Code != tc.status || w.Body.String() != want {
			t.Errorf("%s: %d %s, want %d %s", tc.name, w.Code, w.Body.String(), tc.status, want)
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Reason != tc.reason || rig.audit[0].Action != "stop" {
			t.Errorf("%s: audit %+v", tc.name, rig.audit)
		}
		if strings.Contains(w.Body.String(), "CANARY") || strings.Contains(logs.String(), "CANARY") || strings.Contains(rig.audit[0].Reason, "CANARY") {
			t.Errorf("%s: a canary reached the answer, a log or the audit line", tc.name)
		}
	}
}

// A browser that hangs up (the gate's own bound, a closed tab) must not abort a start half way: the action runs on a context of its own, with a bound.
func TestAWorkspaceActionDoesNotDieWithItsRequestAndHasABound(t *testing.T) {
	rig := newWspRig(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("POST", "/workspaces/"+wspA+"/start", strings.NewReader(`{}`)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cirak-Operator", "nevzatcirak")
	cancel() // the client is gone before the manager is asked
	w := httptest.NewRecorder()
	rig.svc.ServeHTTP(w, req)
	if rig.actor.count() != 1 {
		t.Fatalf("calls %d", rig.actor.count())
	}
	c := rig.actor.ctxs[0]
	if rig.actor.errs[0] != nil {
		t.Errorf("the action's context was cancelled with the request: %v", rig.actor.errs[0])
	}
	dl, ok := c.Deadline()
	if !ok || time.Until(dl) > lifeStartTimeout {
		t.Errorf("the action's bound: %v %v", dl, ok)
	}
}

func TestOpenWorkspacesSocketRules(t *testing.T) {
	rig := newWspRig(t, "")
	d := sockDir(t)
	p := filepath.Join(d, "ws.sock")
	key := console.EnvWorkspacesSocket
	if s, err := openWorkspacesSocket(psEnv(nil), rig.svc, false); s != nil || err != nil {
		t.Fatalf("unset: %v %v", s, err)
	}
	if _, err := openWorkspacesSocket(psEnv(map[string]string{key: p}), nil, false); err == nil || !strings.Contains(err.Error(), "docker") {
		t.Errorf("no docker runtime: %v", err)
	}
	if s, err := openWorkspacesSocket(psEnv(map[string]string{key: p}), nil, true); s != nil || err != nil {
		t.Errorf("read-only, no runtime: %v %v", s, err)
	}
	if s, err := openWorkspacesSocket(psEnv(map[string]string{key: p}), rig.svc, true); s != nil || err != nil {
		t.Errorf("read-only: %v %v", s, err)
	}
	if _, err := os.Lstat(p); err == nil {
		t.Error("a read-only process created the socket")
	}
	for _, other := range []string{"CIRAK_ADMIN_SOCKET", "CIRAK_DASHBOARD_SOCKET", console.EnvProjectsSocket, console.EnvExtensionsSocket, console.EnvProfilesSocket, console.EnvWorkersSocket} {
		if _, err := openWorkspacesSocket(psEnv(map[string]string{key: p, other: p}), rig.svc, false); err == nil || !strings.Contains(err.Error(), "own socket") {
			t.Errorf("shared with %s: %v", other, err)
		}
	}
	rig.gate = gateSameUser
	if s, err := openWorkspacesSocket(psEnv(map[string]string{key: p}), rig.svc, false); s != nil || err != nil {
		t.Errorf("same user: %v %v", s, err)
	}
	if _, err := os.Lstat(p); err == nil {
		t.Error("a same-user deployment created the socket")
	}
	rig.gate = ""
	s, err := openWorkspacesSocket(psEnv(map[string]string{key: p}), rig.svc, false)
	if err != nil || s == nil {
		t.Fatalf("open: %v %v", s, err)
	}
	defer s.Close()
	if fi, err := os.Lstat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket mode: %v %v", fi, err)
	}
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", p)
	}}, Timeout: 5 * time.Second}
	req, _ := http.NewRequest("POST", "http://x.invalid/workspaces/"+wspA+"/start", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Cirak-Operator", "nevzatcirak")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(b) != `{}` || rig.actor.count() != 1 {
		t.Errorf("over the socket: %d %s (%d calls)", resp.StatusCode, b, rig.actor.count())
	}
	// no other template of any other surface is served here
	for _, path := range []string{"/projects", "/", "/workers/w1/extensions/approve", "/mcp", "/profiles/default", "/workspaces", "/workspaces/" + wspA, "/workspaces/" + wspA + "/delete"} {
		resp, err := c.Post("http://x.invalid"+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("POST %s: %d", path, resp.StatusCode)
		}
	}
	if rig.actor.count() != 1 {
		t.Errorf("another path asked the manager: %d calls", rig.actor.count())
	}
}

// The service is built only with a docker runtime, and hands the manager's two calls and nothing else.
func TestAWorkspacesServiceNeedsTheDockerRuntimeAndHoldsOnlyTwoCalls(t *testing.T) {
	if s := workspacesServiceFromEnv(psEnv(nil), nil); s != nil {
		t.Errorf("a service without a runtime: %v", s)
	}
	var _ workspaceActor = (*fakeWspActor)(nil)
	if (*workspaceRuntime)(nil).Actions() != nil {
		t.Error("a nil runtime has actions")
	}
	if (&workspaceRuntime{}).Actions() != nil {
		t.Error("a runtime without a lifecycle manager has actions")
	}
	if (&workspaceRuntime{life: &workspaceLife{}}).Actions() != nil {
		t.Error("a lifecycle without a manager has actions (a typed nil in the interface)")
	}
}

func wspCheck(t *testing.T, m map[string]string, read func(string) ([]byte, error)) (*report, string) {
	t.Helper()
	var out bytes.Buffer
	rep := &report{out: &out}
	checkWorkspacesSocket(rep, func(k string) string { return m[k] }, ownerBridge, read)
	return rep, out.String()
}

func TestConfigCheckWorkspacesSocketRules(t *testing.T) {
	sock := "/run/user/1000/cirak/workspaces.sock"
	if rep, out := wspCheck(t, nil, nil); rep.refused != 0 || out != "" {
		t.Errorf("unset says something: %d %q", rep.refused, out)
	}
	rep, out := wspCheck(t, map[string]string{"CIRAK_CONSOLE_WORKSPACES_SOCKET": sock}, nil)
	if rep.refused != 1 || !strings.Contains(out, "workspace.provider is not docker") {
		t.Errorf("no docker: %d %q", rep.refused, out)
	}
	env := map[string]string{"CIRAK_CONSOLE_WORKSPACES_SOCKET": sock, "CIRAK_WORKSPACE_PROVIDER": "docker", "OPENCODE_URL": "http://127.0.0.1:4096"}
	rep, out = wspCheck(t, env, netFor(tcpLine(0, lo4, "0A", ownerBridge), ""))
	if rep.refused != 1 || !strings.Contains(out, "same user") || !strings.Contains(out, "console.workspaces_socket") {
		t.Errorf("same user: %d %q", rep.refused, out)
	}
	rep, out = wspCheck(t, env, netFor("", ""))
	if rep.refused != 1 || !strings.Contains(out, "could not be determined") {
		t.Errorf("undeterminable: %d %q", rep.refused, out)
	}
	rep, out = wspCheck(t, env, netFor(tcpLine(0, lo4, "0A", ownerBridge+1), ""))
	if rep.refused != 0 || !strings.Contains(out, "console.workspaces_socket: the harness listener runs under another user") {
		t.Errorf("another user: %d %q", rep.refused, out)
	}
}

// The socket's directory is checked as the other console files' are (a group-writable directory could let another user replace the socket).
func TestTheWorkspacesSocketDirectoryIsInThePrivatePathCheck(t *testing.T) {
	d := t.TempDir()
	if err := os.Chmod(d, 0o777); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	rep := &report{out: &out}
	checkConsolePaths(rep, func(k string) string {
		if k == "CIRAK_CONSOLE_WORKSPACES_SOCKET" {
			return filepath.Join(d, "ws.sock")
		}
		return ""
	}, os.Geteuid())
	if rep.refused != 1 || !strings.Contains(out.String(), "console.workspaces_socket") {
		t.Errorf("a 0777 directory: %d %q", rep.refused, out.String())
	}
}

// Single-user Claude workers share the Bridge's uid: the socket's directory is in every worker's deny list, as the other write sockets' are.
func TestTheWorkspacesSocketDirectoryIsInTheClaudeDenyList(t *testing.T) {
	home := t.TempDir()
	sys := func(string) string { return "" }
	sock := "/srv/cirak/wsp/w.sock"
	without := claudeDenyList(denyEnv(nil), sys, home, "")
	with := claudeDenyList(denyEnv(map[string]string{"CIRAK_CONSOLE_WORKSPACES_SOCKET": sock}), sys, home, "")
	found := false
	for _, v := range with {
		found = found || v == filepath.Dir(sock)
	}
	if !found || len(with) != len(without)+1 {
		t.Errorf("the socket directory is not denied: %v", with)
	}
	if l := claudeDenyList(denyEnv(map[string]string{"CIRAK_CONSOLE_WORKSPACES_SOCKET": "rel/w.sock"}), sys, home, ""); len(l) != len(without) {
		t.Errorf("a relative path was added: %v", l)
	}
}

func TestTheAuditTemplateIsTheRecordsOwnAndOnlyInItsShape(t *testing.T) {
	get := func(tpl string, err error) func(context.Context, workspace.ID) (workspace.Record, error) {
		return func(context.Context, workspace.ID) (workspace.Record, error) {
			return workspace.Record{Template: tpl}, err
		}
	}
	for tpl, want := range map[string]string{"standard": "standard", "node-18_x": "node-18_x", "": "", "Standard": "", "../x": "", "a b": "", wspCanary: "", "a\nb": ""} {
		if got := registryTemplate(get(tpl, nil))(context.Background(), wspA); got != want {
			t.Errorf("template %q: %q, want %q", tpl, got, want)
		}
	}
	if got := registryTemplate(get("standard", errors.New("gone")))(context.Background(), wspA); got != "" {
		t.Errorf("an unreadable record gave %q", got)
	}
}

// The wiring in main() is not reachable from a unit test: the source says the socket is opened with the service of the docker runtime and closed at the end.
func TestMainOpensTheWorkspacesSocketWithTheDockerRuntimesService(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"openWorkspacesSocket(env, workspacesServiceFromEnv(env, wsrt), cfg.readOnly)", "defer wspsock.Close()"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("main.go lacks %q", want)
		}
	}
}

// `cirak config check` and `cirak doctor` reach the workspaces socket's check: a key without the docker provider is a refusal of the whole check. A temporary home: the real one is
// never looked at.
func TestTheWholeConfigCheckRunsTheWorkspacesSocketCheck(t *testing.T) {
	d := privDir(t)
	noSystemFile(t, d)
	env := map[string]string{"CIRAK_CONSOLE_WORKSPACES_SOCKET": "/run/user/1000/cirak/workspaces.sock"}
	var out bytes.Buffer
	rep := &report{out: &out}
	checkConfigurationHome(rep, serveFlags{}, envFn(env), nil, os.Geteuid(), false, home(filepath.Join(d, "home", "svc")), false, nil)
	if !strings.Contains(out.String(), "console.workspaces_socket is set but workspace.provider is not docker") {
		t.Errorf("the check did not reach the workspaces socket rule:\n%s", out.String())
	}
}

// WS-CLEAN-2 (ADR-038 A12 section 4): the third and last template of the socket, POST /workspaces/{id}/clear-cache, asks the manager's ClearCache with the same checks as start and
// stop (operator, owner gate, exactly `{}`), audits the closed action `clear_cache`, and answers a refusal of the manager with its closed word only.
func TestTheWorkspacesSocketClearsAStoppedWorkspacesDownloadsAndAuditsIt(t *testing.T) {
	rig := newWspRig(t, "")
	w := rig.post("/workspaces/"+wspA+"/clear-cache", `{}`)
	if w.Code != 200 || w.Body.String() != `{}` {
		t.Fatalf("clear-cache: %d %s", w.Code, w.Body.String())
	}
	if got := strings.Join(rig.actor.calls, ","); got != "clear_cache "+wspA {
		t.Errorf("calls %s", got)
	}
	if want := (workspacesAudit{Operator: "nevzatcirak", Workspace: wspA, Template: "standard", Action: "clear_cache", Outcome: "accepted"}); len(rig.audit) != 1 || rig.audit[0] != want {
		t.Errorf("audit %+v", rig.audit)
	}
	rig = newWspRig(t, "")
	rig.actor.err = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonBusy}
	if w := rig.post("/workspaces/"+wspA+"/clear-cache", `{}`); w.Code != 409 || !strings.Contains(w.Body.String(), `"reason":"workspace_busy"`) {
		t.Errorf("a running workspace: %d %s", w.Code, w.Body.String())
	}
	for _, tc := range []struct{ name, path, body string }{
		{"a field", "/workspaces/" + wspA + "/clear-cache", `{"confirm":true}`},
		{"another spelling", "/workspaces/" + wspA + "/clear_cache", `{}`},
		{"a sub-path", "/workspaces/" + wspA + "/clear-cache/x", `{}`},
		{"a cache path", "/workspaces/" + wspA + "/cache", `{}`},
	} {
		rig := newWspRig(t, "")
		if w := rig.post(tc.path, tc.body); w.Code == 200 || rig.actor.count() != 0 {
			t.Errorf("%s: %d, the manager asked %d times", tc.name, w.Code, rig.actor.count())
		}
	}
	rig = newWspRig(t, gateSameUser)
	if w := rig.post("/workspaces/"+wspA+"/clear-cache", `{}`); w.Code != 403 || rig.actor.count() != 0 {
		t.Errorf("the same user: %d", w.Code)
	}
}

// STOP-BTN (task #2123): the fourth template of the socket, POST /workspaces/{id}/stop-anyway, asks the manager's StopAnyway with the same checks as stop (operator, owner gate, exactly
// `{}`), audits the closed action stop_anyway, and answers a refusal with its closed word (workspace_in_use for a run of the Bridge's own).
func TestTheWorkspacesSocketStopsAnywayAndAuditsItAsItself(t *testing.T) {
	rig := newWspRig(t, "")
	w := rig.post("/workspaces/"+wspA+"/stop-anyway", `{}`)
	if w.Code != 200 || w.Body.String() != `{}` {
		t.Fatalf("stop-anyway: %d %s", w.Code, w.Body.String())
	}
	if got := strings.Join(rig.actor.calls, ","); got != "stop_anyway "+wspA {
		t.Errorf("calls %s", got)
	}
	if want := (workspacesAudit{Operator: "nevzatcirak", Workspace: wspA, Template: "standard", Action: "stop_anyway", Outcome: "accepted"}); len(rig.audit) != 1 || rig.audit[0] != want {
		t.Errorf("audit %+v", rig.audit)
	}
	rig = newWspRig(t, "")
	rig.actor.err = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonInUse}
	if w := rig.post("/workspaces/"+wspA+"/stop-anyway", `{}`); w.Code != 409 || !strings.Contains(w.Body.String(), `"reason":"workspace_in_use"`) {
		t.Errorf("a run of the Bridge's own: %d %s", w.Code, w.Body.String())
	}
	for _, tc := range []struct{ name, path, body string }{
		{"a field", "/workspaces/" + wspA + "/stop-anyway", `{"force":true}`},
		{"another spelling", "/workspaces/" + wspA + "/stop_anyway", `{}`},
		{"a sub-path", "/workspaces/" + wspA + "/stop-anyway/x", `{}`},
		{"a force path", "/workspaces/" + wspA + "/force-stop", `{}`},
	} {
		rig := newWspRig(t, "")
		if w := rig.post(tc.path, tc.body); w.Code == 200 || rig.actor.count() != 0 {
			t.Errorf("%s: %d, the manager asked %d times", tc.name, w.Code, rig.actor.count())
		}
	}
	rig = newWspRig(t, gateSameUser)
	if w := rig.post("/workspaces/"+wspA+"/stop-anyway", `{}`); w.Code != 403 || rig.actor.count() != 0 {
		t.Errorf("the same user: %d", w.Code)
	}
}

const wspConfirm = `{"confirm":"` + wspA + `"}`

// WS-DELETE-2 (ADR-038 A14 slice 3): the fourth template of the socket, POST /workspaces/{id}/remove, asks the manager's Remove with the same checks (operator, owner gate, exactly `{}`),
// audits the closed action `remove`, runs it on a context a hanging-up browser cannot cancel and with the longer bound of a removal, and answers a refusal with its closed word only.
func TestTheWorkspacesSocketRemovesAWorkspaceAndAuditsIt(t *testing.T) {
	rig := newWspRig(t, "")
	w := rig.post("/workspaces/"+wspA+"/remove", wspConfirm)
	if w.Code != 200 || w.Body.String() != `{}` {
		t.Fatalf("remove: %d %s", w.Code, w.Body.String())
	}
	if got := strings.Join(rig.actor.calls, ","); got != "remove "+wspA {
		t.Errorf("calls %s", got)
	}
	if want := (workspacesAudit{Operator: "nevzatcirak", Workspace: wspA, Template: "standard", Action: "remove", Outcome: "accepted"}); len(rig.audit) != 1 || rig.audit[0] != want {
		t.Errorf("audit %+v", rig.audit)
	}
	if d, ok := rig.actor.ctxs[0].Deadline(); !ok || time.Until(d) < 45*time.Minute {
		t.Errorf("a removal has a bound of %v, want the removal's own (50 minutes)", time.Until(d))
	}
	// a browser that hangs up does not cancel it
	ctx, cancelReq := context.WithCancel(context.Background())
	cancelReq()
	rig = newWspRig(t, "")
	rig.post("/workspaces/"+wspA+"/remove", wspConfirm, func(r *http.Request) { *r = *r.WithContext(ctx) })
	if rig.actor.count() != 1 || rig.actor.errs[0] != nil {
		t.Errorf("the removal ran on a cancelled context: %v", rig.actor.errs)
	}
	rig = newWspRig(t, "")
	rig.actor.err = &workspace.Error{Code: workspace.CodeForbidden, Reason: workspace.ReasonStashes}
	if w := rig.post("/workspaces/"+wspA+"/remove", wspConfirm); w.Code != 409 || !strings.Contains(w.Body.String(), `"reason":"workspace_has_stashes"`) {
		t.Errorf("stashes: %d %s", w.Code, w.Body.String())
	}
	if len(rig.audit) != 1 || rig.audit[0].Action != "remove" || rig.audit[0].Outcome != "refused" || rig.audit[0].Reason != "workspace_has_stashes" {
		t.Errorf("audit %+v", rig.audit)
	}
	rig = newWspRig(t, "")
	rig.actor.err = &workspace.Error{Code: workspace.CodeUpstream, Reason: wspCanary}
	if w := rig.post("/workspaces/"+wspA+"/remove", wspConfirm); strings.Contains(w.Body.String(), "CANARY") || !strings.Contains(w.Body.String(), "workspace_unavailable") {
		t.Errorf("a canary: %d %s", w.Code, w.Body.String())
	}
	for _, tc := range []struct{ name, path, body string }{
		{"a field", "/workspaces/" + wspA + "/remove", `{"confirm":"` + wspA + `","force":true}`},
		{"no confirmation", "/workspaces/" + wspA + "/remove", `{}`},
		{"another ID", "/workspaces/" + wspA + "/remove", `{"confirm":"ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"}`},
		{"twice", "/workspaces/" + wspA + "/remove", `{"confirm":"ws_bbbbbbbbbbbbbbbbbbbbbbbbbb","confirm":"` + wspA + `"}`},
		{"after the object", "/workspaces/" + wspA + "/remove", `{"confirm":"` + wspA + `"} x`},
		{"null", "/workspaces/" + wspA + "/remove", `{"confirm":null}`},
		{"another spelling", "/workspaces/" + wspA + "/Remove", wspConfirm},
		{"a delete path", "/workspaces/" + wspA + "/delete", wspConfirm},
		{"a sub-path", "/workspaces/" + wspA + "/remove/x", wspConfirm},
	} {
		rig := newWspRig(t, "")
		if w := rig.post(tc.path, tc.body); w.Code == 200 || rig.actor.count() != 0 {
			t.Errorf("%s: %d, the manager asked %d times", tc.name, w.Code, rig.actor.count())
		}
	}
	rig = newWspRig(t, gateSameUser)
	if w := rig.post("/workspaces/"+wspA+"/remove", wspConfirm); w.Code != 403 || rig.actor.count() != 0 {
		t.Errorf("the same user: %d", w.Code)
	}
	rig = newWspRig(t, "")
	if w := rig.post("/workspaces/"+wspA+"/remove", wspConfirm, func(r *http.Request) { r.Header.Del("X-Cirak-Operator") }); w.Code != 403 || rig.actor.count() != 0 {
		t.Errorf("no operator: %d", w.Code)
	}
}

// START-SPACE (task #2505): a start refused for room says WHICH bound and its numbers, as closed numbers and words: the console then tells them. Nothing else of the error is passed on.
func TestTheWorkspacesSocketTellsTheNumbersOfAQuotaRefusal(t *testing.T) {
	for _, tc := range []struct {
		name   string
		detail *reasontext.Detail
		want   string // the whole answer
	}{
		{"free space for a start", &reasontext.Detail{Quota: reasontext.QuotaFree, FreeGiB: 9, NeedGiB: 10, ForStart: true}, `{"detail":{"for_start":true,"free_gib":9,"need_gib":10,"quota":"free"},"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		{"free space for a create", &reasontext.Detail{Quota: reasontext.QuotaFree, FreeGiB: 3, NeedGiB: 10}, `{"detail":{"free_gib":3,"need_gib":10,"quota":"free"},"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		{"the starts of the hour", &reasontext.Detail{Quota: reasontext.QuotaStarts, Max: 10}, `{"detail":{"max":10,"quota":"starts"},"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		{"the number of workspaces", &reasontext.Detail{Quota: reasontext.QuotaCount, Count: 8, Max: 8}, `{"detail":{"count":8,"max":8,"quota":"count"},"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		{"names are never passed on", &reasontext.Detail{Quota: reasontext.QuotaStarts, Max: 4, Names: []string{wspCanary}}, `{"detail":{"max":4,"quota":"starts"},"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		{"no detail", nil, `{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		{"a detail that says nothing", &reasontext.Detail{Used: 5}, `{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
	} {
		rig := newWspRig(t, "")
		rig.actor.err = &workspace.Error{Code: workspace.CodeUpstream, Reason: workspace.ReasonQuota, Detail: tc.detail}
		w := rig.post("/workspaces/"+wspA+"/start", `{}`)
		if w.Code != 503 || w.Body.String() != tc.want {
			t.Errorf("%s: %d %s, want %s", tc.name, w.Code, w.Body.String(), tc.want)
		}
	}
}
