package console

import (
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// ADR-038 A6 TF1c: the gate's two workspace templates, POST /workspaces/{id}/start and POST /workspaces/{id}/stop, proxied ONLY to console.workspaces_socket. Every ADR-033 S5
// check applies; the body is exactly `{}`; the upstream path is built from the closed ID shape; the answer is rebuilt from its closed fields; and nothing but the closed words is in
// a record.

const wsGateA = "ws_aaaaaaaaaaaaaaaaaaaaaaaaaa"

type wsRig struct {
	g     *Gate
	dash  *fakeUpstream
	proj  *fakeProjects
	ext   *fakeProjects
	prof  *fakeProjects
	work  *fakeProjects
	wsp   *fakeProjects
	audit []ProjectAudit
	acc   []Access
}

func newWsGate(t *testing.T, on bool) *wsRig {
	t.Helper()
	rig := &wsRig{proj: &fakeProjects{}, ext: &fakeProjects{}, prof: &fakeProjects{}, work: &fakeProjects{}, wsp: &fakeProjects{status: 200, body: `{}`}}
	g, up, _ := newGate(t, func(o *Options) {
		o.ProjectsTransport, o.ExtensionsTransport, o.ProfilesTransport, o.WorkersTransport = rig.proj, rig.ext, rig.prof, rig.work
		if on {
			o.WorkspacesTransport = rig.wsp
		}
		o.ProjectAudit = func(a ProjectAudit) { rig.audit = append(rig.audit, a) }
		o.Journal = func(a Access) { rig.acc = append(rig.acc, a) }
	})
	rig.g, rig.dash = g, up
	return rig
}

func (r *wsRig) others() int {
	return r.proj.count() + r.ext.count() + r.prof.count() + r.work.count() + r.dash.count()
}

func TestTheWorkspaceTemplatesReachOnlyTheWorkspacesSocketWithACanonicalBody(t *testing.T) {
	rig := newWsGate(t, true)
	for _, c := range []struct{ target, body string }{
		{"/workspaces/" + wsGateA + "/start", `{}`},
		{"/workspaces/" + wsGateA + "/stop", " {\n} "}, // blanks are not a field: the gate sends `{}`
	} {
		if w := serve(rig.g, wreq(c.target, c.body)); w.Code != 200 {
			t.Fatalf("%s: %d %s", c.target, w.Code, w.Body.String())
		}
	}
	if rig.others() != 0 || rig.wsp.count() != 2 {
		t.Fatalf("calls: other %d workspaces %d", rig.others(), rig.wsp.count())
	}
	if rig.wsp.calls[0].URL.Path != "/workspaces/"+wsGateA+"/start" || rig.wsp.calls[1].URL.Path != "/workspaces/"+wsGateA+"/stop" {
		t.Errorf("paths %s %s", rig.wsp.calls[0].URL.Path, rig.wsp.calls[1].URL.Path)
	}
	for i, c := range rig.wsp.calls {
		if rig.wsp.bodies[i] != `{}` {
			t.Errorf("body %d: %q", i, rig.wsp.bodies[i])
		}
		if got := len(c.Header); got != 2 || c.Header.Get("Content-Type") != "application/json" || c.Header.Get(HeaderOperator) != testUser {
			t.Errorf("headers %v", c.Header)
		}
	}
}

func TestWithoutTheWorkspacesSocketTheTemplatesDoNotExist(t *testing.T) {
	rig := newWsGate(t, false)
	for _, p := range []string{"/workspaces/" + wsGateA + "/start", "/workspaces/" + wsGateA + "/stop"} {
		w := serve(rig.g, wreq(p, `{}`))
		if w.Code != 404 {
			t.Errorf("%s without a socket: %d", p, w.Code)
		}
	}
	if rig.others() != 0 || rig.wsp.count() != 0 {
		t.Errorf("a call was made: other %d workspaces %d", rig.others(), rig.wsp.count())
	}
}

func TestWorkspaceWriteRefusalsNeverTouchAnySocket(t *testing.T) {
	start := "/workspaces/" + wsGateA + "/start"
	chunked := func(body string) func(*http.Request) {
		return func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(body)); r.ContentLength = -1 }
	}
	big := `{"pad":"` + strings.Repeat("x", 5000) + `"}`
	cases := []struct {
		name   string
		r      *http.Request
		status int
		reason string
		op     bool
	}{
		{"no custom header", wreq(start, `{}`, without("X-Cirak-Console-Action")), 403, "csrf", true},
		{"custom header 0", wreq(start, `{}`, with("X-Cirak-Console-Action", "0")), 403, "csrf", true},
		{"custom header twice", wreq(start, `{}`, add("X-Cirak-Console-Action", "1")), 403, "csrf", true},
		{"no Origin", wreq(start, `{}`, without("Origin")), 403, "origin", false},
		{"foreign Origin", wreq(start, `{}`, with("Origin", "https://evil.example.test")), 403, "origin", false},
		{"cross-site Sec-Fetch-Site", wreq(start, `{}`, with("Sec-Fetch-Site", "cross-site")), 403, "csrf", true},
		{"form content type", wreq(start, `{}`, with("Content-Type", "application/x-www-form-urlencoded")), 415, "content_type", true},
		{"json with a charset", wreq(start, `{}`, with("Content-Type", "application/json; charset=utf-8")), 415, "content_type", true},
		{"no content type", wreq(start, `{}`, without("Content-Type")), 415, "content_type", true},
		{"a body over 4 KiB", wreq(start, big), 413, "body", true},
		{"a body over 4 KiB of unknown length", wreq(start, big, chunked(big)), 413, "body", true},
		{"a query", wreq(start+"?x=1", `{}`), 400, "query", true},
		{"an empty query", wreq(start+"?", `{}`), 400, "query", true},
		{"a field (a stale marker)", wreq(start, `{"updated_at":1}`), 400, "json", true},
		{"a field (a confirmation)", wreq(start, `{"confirm":"x"}`), 400, "json", true},
		{"a duplicate key", wreq(start, `{"a":1,"a":2}`), 400, "json", true},
		{"trailing data", wreq(start, `{}{}`), 400, "json", true},
		{"not json", wreq(start, `go`), 400, "json", true},
		{"an empty body", wreq(start, ``), 400, "json", true},
		{"null", wreq(start, `null`), 400, "json", true},
		{"an array", wreq(start, `[]`), 400, "json", true},
		{"no secret", wreq(start, `{}`, without(HeaderGate)), 403, "secret", false},
		{"a wrong secret", wreq(start, `{}`, with(HeaderGate, testSecret+"x")), 403, "secret", false},
		{"no identity", wreq(start, `{}`, without(HeaderUser), without(HeaderEmail)), 403, "identity", false},
		{"a wrong host", wreq(start, `{}`, func(r *http.Request) { r.Host = "evil.example.test" }), 403, "host", false},
		{"PUT", wreq(start, `{}`, func(r *http.Request) { r.Method = "PUT" }), 405, "method", false},
		{"DELETE", wreq("/workspaces/"+wsGateA, ``, func(r *http.Request) { r.Method = "DELETE" }), 405, "method", false},
		{"POST to the list", wreq("/workspaces", `{}`), 405, "method", false},
		{"POST to a workspace page", wreq("/workspaces/"+wsGateA, `{}`), 405, "method", false},
		{"a delete template", wreq("/workspaces/"+wsGateA+"/delete", `{}`), 404, "path", false},
		{"a wake template", wreq("/workspaces/"+wsGateA+"/wake", `{}`), 404, "path", false},
		{"a create template", wreq("/workspaces/create", `{}`), 404, "path", false},
		{"an ID of the wrong shape", wreq("/workspaces/ws_AAAAAAAAAAAAAAAAAAAAAAAAAA/start", `{}`), 404, "path", false},
		{"an ID too short", wreq("/workspaces/ws_aaaa/start", `{}`), 404, "path", false},
		{"an ID too long", wreq("/workspaces/"+wsGateA+"a/start", `{}`), 404, "path", false},
		{"an ID outside the alphabet (1, 8)", wreq("/workspaces/ws_1aaaaaaaaaaaaaaaaaaaaaaaaa/start", `{}`), 404, "path", false},
		{"a dot-dot ID", wreq("/workspaces/../start", `{}`), 404, "path", false},
		{"an encoded slash", wreq("/workspaces%2F"+wsGateA+"%2Fstart", `{}`), 404, "path", false},
		{"an extra segment", wreq("/workspaces/"+wsGateA+"/start/x", `{}`), 404, "path", false},
		{"a trailing slash", wreq("/workspaces/"+wsGateA+"/start/", `{}`), 404, "path", false},
		{"an upper-case verb", wreq("/workspaces/"+wsGateA+"/Start", `{}`), 404, "path", false},
		{"no ID", wreq("/workspaces//start", `{}`), 404, "path", false},
	}
	for _, tc := range cases {
		rig := newWsGate(t, true)
		var seen []string
		rig.g.observe = func(reason string) { seen = append(seen, reason) }
		w := serve(rig.g, tc.r)
		if w.Code != tc.status {
			t.Errorf("%s: status %d, want %d", tc.name, w.Code, tc.status)
		}
		if rig.others() != 0 || rig.wsp.count() != 0 {
			t.Errorf("%s: a socket was called (other %d, workspaces %d)", tc.name, rig.others(), rig.wsp.count())
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Reason != tc.reason {
			t.Errorf("%s: audit %+v, want one refusal %q", tc.name, rig.audit, tc.reason)
			continue
		}
		if (rig.audit[0].Operator != "") != tc.op {
			t.Errorf("%s: operator %q, want set=%v", tc.name, rig.audit[0].Operator, tc.op)
		}
	}
}

func TestAWorkspaceAuditLineNamesTheWorkspaceAndTheActionOnly(t *testing.T) {
	rig := newWsGate(t, true)
	var lines []string
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&lineSink{&lines}, nil)))
	defer slog.SetDefault(old)
	rig.g.projectAudit = slogProjectAudit
	serve(rig.g, wreq("/workspaces/"+wsGateA+"/start", `{}`))
	serve(rig.g, wreq("/workspaces/"+wsGateA+"/stop", `{}`, without("X-Cirak-Console-Action")))
	all := strings.Join(lines, "\n")
	for _, want := range []string{"event=workspace_start", "event=workspace_stop", "workspace=" + wsGateA, "action=start", "action=stop", "operator=" + testUser, "outcome=accepted", "outcome=refused", "reason=csrf"} {
		if !strings.Contains(all, want) {
			t.Errorf("the audit lines lack %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "project=") || strings.Contains(all, "profile=") || strings.Contains(all, "secret=") {
		t.Errorf("a field of another surface is in the lines:\n%s", all)
	}
}

type lineSink struct{ lines *[]string }

func (s *lineSink) Write(p []byte) (int, error) {
	*s.lines = append(*s.lines, strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

func TestAWorkspaceAuditRecordCarriesTheTemplateTheIDAndTheClosedAction(t *testing.T) {
	rig := newWsGate(t, true)
	serve(rig.g, wreq("/workspaces/"+wsGateA+"/start", `{}`))
	serve(rig.g, wreq("/workspaces/"+wsGateA+"/stop", `{}`))
	if len(rig.audit) != 2 {
		t.Fatalf("audit: %+v", rig.audit)
	}
	for i, want := range []ProjectAudit{
		{Event: "workspace_start", Operator: testUser, Route: "/workspaces/{id}/start", Workspace: wsGateA, Action: "start", Outcome: "accepted"},
		{Event: "workspace_stop", Operator: testUser, Route: "/workspaces/{id}/stop", Workspace: wsGateA, Action: "stop", Outcome: "accepted"},
	} {
		if rig.audit[i] != want {
			t.Errorf("audit %d: %+v, want %+v", i, rig.audit[i], want)
		}
	}
	if len(rig.acc) != 2 || rig.acc[0].Route != "/workspaces/{id}/start" || rig.acc[1].Route != "/workspaces/{id}/stop" {
		t.Errorf("the journal holds the template only: %+v", rig.acc)
	}
}

func TestTheWorkspaceAnswerIsRebuiltFromItsClosedFields(t *testing.T) {
	for _, c := range []struct {
		name         string
		status       int
		body         string
		want         string
		wantReason   string
		wantOutcome  string
		wantAuditErr string
	}{
		{"a success says nothing but an empty object", 200, `{"state":"running","path":"/var/lib/x","token":"ghp_canary","container":"abc"}`, `{}`, "", "accepted", ""},
		{"a refusal keeps the closed code and reason", 409, `{"error_code":"FORBIDDEN","reason":"workspace_busy","detail":"/proc/1/exe canary"}`, `{"error_code":"FORBIDDEN","reason":"workspace_busy"}`, "workspace_busy", "refused", "FORBIDDEN"},
		{"a reason outside the closed shape is dropped", 409, `{"error_code":"FORBIDDEN","reason":"/etc/passwd canary"}`, `{"error_code":"FORBIDDEN"}`, "", "refused", "FORBIDDEN"},
		{"a code outside the closed shape is dropped", 500, `{"error_code":"oops <b>","reason":"workspace_unavailable"}`, `{"reason":"workspace_unavailable"}`, "workspace_unavailable", "refused", ""},
		{"not json at all", 502, `<html>canary</html>`, `{}`, "", "refused", ""},
	} {
		rig := newWsGate(t, true)
		rig.wsp.status, rig.wsp.body = c.status, c.body
		w := serve(rig.g, wreq("/workspaces/"+wsGateA+"/start", `{}`))
		if w.Code != c.status || w.Body.String() != c.want {
			t.Errorf("%s: %d %q, want %d %q", c.name, w.Code, w.Body.String(), c.status, c.want)
		}
		if strings.Contains(w.Body.String(), "canary") {
			t.Errorf("%s: a canary reached the browser", c.name)
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != c.wantOutcome || rig.audit[0].Reason != c.wantReason || rig.audit[0].Code != c.wantAuditErr {
			t.Errorf("%s: audit %+v", c.name, rig.audit)
		}
	}
}

func TestAWorkspaceSocketThatIsDownIsABadGatewayWithNoDetail(t *testing.T) {
	rig := newWsGate(t, true)
	rig.wsp.err = io.ErrUnexpectedEOF
	w := serve(rig.g, wreq("/workspaces/"+wsGateA+"/stop", `{}`))
	if w.Code != 502 || strings.Contains(w.Body.String(), "EOF") {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
	if len(rig.audit) != 1 || rig.audit[0].Outcome != "upstream_error" || rig.audit[0].Workspace != wsGateA {
		t.Errorf("audit %+v", rig.audit)
	}
}

func TestTheWorkspaceTemplatesDoNotReachAnyOtherSocketAndNoOtherWorkspacePOSTExists(t *testing.T) {
	// every neighbour of the two templates, and every read path, refuses a POST without a call to the workspaces socket
	exact, prefixes := routeTemplates()
	var paths []string
	paths = append(paths, exact...)
	for _, p := range prefixes {
		paths = append(paths, p+"x", p+wsGateA, p+wsGateA+"/start", p+wsGateA+"/stop", p+wsGateA+"/clear-cache", p+wsGateA+"/remove", p+wsGateA+"/stop-anyway")
	}
	paths = append(paths, "/workspaces", "/workspaces/", "/workspaces/"+wsGateA, "/workspaces/"+wsGateA+"/delete", "/workspaces/"+wsGateA+"/Remove", "/workspaces/"+wsGateA+"/remove/", "/workspaces/"+wsGateA+"/removal", "/workspaces/"+wsGateA+"/wake", "/workspaces/"+wsGateA+"/create",
		"/workspaces/"+wsGateA+"/start/", "/workspaces/"+wsGateA+"/restart", "/workspaces/"+wsGateA+"/exec", "/workspaces/"+wsGateA+"/ports", "/workspaces/"+wsGateA+"/code",
		"/api/workspaces/"+wsGateA+"/start", "/workspace/"+wsGateA+"/start", "/workspaces/"+wsGateA+".json",
		"/workspaces/"+wsGateA+"/stop_anyway", "/workspaces/"+wsGateA+"/stop-anyway/", "/workspaces/"+wsGateA+"/force-stop", "/workspaces/"+wsGateA+"/clear_cache", "/workspaces/"+wsGateA+"/clear-cache/", "/workspaces/"+wsGateA+"/cache", "/workspaces/"+wsGateA+"/cache/clear", "/workspaces/"+wsGateA+"/clear")
	reaching := map[string]bool{}
	for _, p := range paths {
		rig := newWsGate(t, true)
		body := `{}`
		if strings.HasSuffix(p, "/remove") { // the removal alone takes its confirmation (D145)
			body = `{"confirm":"` + strings.TrimSuffix(strings.TrimPrefix(p, "/workspaces/"), "/remove") + `"}`
		}
		serve(rig.g, wreq(p, body))
		if rig.dash.count() != 0 {
			t.Errorf("POST %s reached the dashboard socket", p)
		}
		if rig.wsp.count() > 0 {
			reaching[p] = true
		}
		for name, f := range map[string]*fakeProjects{"projects": rig.proj, "extensions": rig.ext, "profiles": rig.prof, "workers": rig.work} {
			if f.count() > 0 && strings.Contains(p, "workspaces") {
				t.Errorf("POST %s reached the %s socket", p, name)
			}
		}
	}
	if len(reaching) != 5 || !reaching["/workspaces/"+wsGateA+"/remove"] || !reaching["/workspaces/"+wsGateA+"/stop-anyway"] || !reaching["/workspaces/"+wsGateA+"/start"] || !reaching["/workspaces/"+wsGateA+"/stop"] || !reaching["/workspaces/"+wsGateA+"/clear-cache"] {
		t.Errorf("paths that reached the workspaces socket: %v, want exactly the four templates", reaching)
	}
}

func TestTheWorkspacesSocketIsADistinctSocketOfItsOwn(t *testing.T) {
	base := func() Config {
		return Config{Listen: "127.0.0.1:8443", TLSCert: "/c/crt", TLSKey: "/c/key", Socket: "/s/dash.sock", GateSecretFile: "/c/gate", Hosts: []string{"a.example.test"},
			Identities: []Identity{{User: "u", Email: "u@example.test"}}}
	}
	ok := base()
	ok.WorkspacesSocket = "/s/ws.sock"
	if err := ok.Validate(); err != nil {
		t.Fatalf("a socket of its own: %v", err)
	}
	for name, mut := range map[string]func(*Config){
		"the dashboard socket":  func(c *Config) { c.WorkspacesSocket = c.Socket },
		"the projects socket":   func(c *Config) { c.ProjectsSocket, c.WorkspacesSocket = "/s/p.sock", "/s/p.sock" },
		"the extensions socket": func(c *Config) { c.ExtensionsSocket, c.WorkspacesSocket = "/s/e.sock", "/s/e.sock" },
		"the workers socket":    func(c *Config) { c.WorkersSocket, c.WorkspacesSocket = "/s/w.sock", "/s/w.sock" },
		"the profiles socket":   func(c *Config) { c.ProfilesSocket, c.WorkspacesSocket = "/s/r.sock", "/s/r.sock" },
		"a relative path":       func(c *Config) { c.WorkspacesSocket = "s/ws.sock" },
		"an unclean path":       func(c *Config) { c.WorkspacesSocket = "/s/../s/ws.sock" },
	} {
		c := base()
		mut(&c)
		if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "console.workspaces_socket") {
			t.Errorf("%s: %v", name, err)
		}
	}
	got, err := ConfigFromEnv(func(k string) string {
		if k == EnvWorkspacesSocket {
			return "/s/ws.sock"
		}
		return ""
	})
	if err != nil || got.WorkspacesSocket != "/s/ws.sock" || EnvWorkspacesSocket != "CIRAK_CONSOLE_WORKSPACES_SOCKET" {
		t.Errorf("env: %+v %v", got, err)
	}
}

// A start waits for the workspace's health check: the gate's bound for the two workspace templates is longer than the 60 s of the others and than the Bridge's own 3 minutes.
func TestTheWorkspaceActionBoundOfTheGateIsLongerThanTheBridgesOwn(t *testing.T) {
	rig := newWsGate(t, true)
	serve(rig.g, wreq("/workspaces/"+wsGateA+"/start", `{}`))
	serve(rig.g, wreq("/projects", `{"name":"shyntr","remote":"shyntr/shyntr","harnesses":["opencode"],"idempotency_key":"key-0000-0001"}`))
	if rig.wsp.count() != 1 || rig.proj.count() != 1 {
		t.Fatalf("calls: workspaces %d projects %d", rig.wsp.count(), rig.proj.count())
	}
	dl, ok := rig.wsp.calls[0].Context().Deadline()
	if !ok || time.Until(dl) < 3*time.Minute+30*time.Second || time.Until(dl) > 4*time.Minute {
		t.Errorf("the workspace bound: %v %v", time.Until(dl), ok)
	}
	if dl2, ok := rig.proj.calls[0].Context().Deadline(); !ok || time.Until(dl2) > time.Minute {
		t.Errorf("the other templates keep their 60 s: %v %v", time.Until(dl2), ok)
	}
}

func TestTheGateTakesTheWorkspacesSocketFromItsPathOrRefusesARelativeOne(t *testing.T) {
	base := Options{Hosts: []string{testHost}, Secret: []byte(testSecret), Identity: Identity{User: testUser, Email: testEmail}, Transport: &fakeUpstream{}}
	rel := base
	rel.WorkspacesSocketPath = "ws.sock"
	if _, err := NewGate(rel); err == nil || !strings.Contains(err.Error(), "console.workspaces_socket") {
		t.Errorf("a relative path: %v", err)
	}
	abs := base
	abs.WorkspacesSocketPath = "/nonexistent-dir/ws.sock"
	g, err := NewGate(abs)
	if err != nil {
		t.Fatal(err)
	}
	// the template exists (the socket is configured) and the dial fails: a bad gateway, not a 404
	if w := serve(g, wreq("/workspaces/"+wsGateA+"/start", `{}`)); w.Code != 502 {
		t.Errorf("a configured socket that is down: %d", w.Code)
	}
}

// Open is not reachable without a certificate: the source says the configuration's key reaches the gate (the same check as for the other sockets' keys).
func TestTheServerHandsTheWorkspacesSocketToTheGate(t *testing.T) {
	b, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "WorkspacesSocketPath: cfg.WorkspacesSocket") {
		t.Error("server.go does not pass console.workspaces_socket to the gate")
	}
}

// WS-CLEAN-2 (ADR-038 A12 section 4): the twelfth template, POST /workspaces/{id}/clear-cache, is proxied to the workspaces socket only, with the canonical `{}` body, and audited with
// its template and the closed action clear_cache.
func TestTheClearCacheTemplateReachesOnlyTheWorkspacesSocketAndIsAudited(t *testing.T) {
	rig := newWsGate(t, true)
	if w := serve(rig.g, wreq("/workspaces/"+wsGateA+"/clear-cache", " { } ")); w.Code != 200 {
		t.Fatalf("clear-cache: %d %s", w.Code, w.Body.String())
	}
	if rig.others() != 0 || rig.wsp.count() != 1 || rig.wsp.calls[0].URL.Path != "/workspaces/"+wsGateA+"/clear-cache" || rig.wsp.bodies[0] != `{}` {
		t.Fatalf("calls: other %d workspaces %d", rig.others(), rig.wsp.count())
	}
	want := ProjectAudit{Event: "workspace_clear_cache", Operator: testUser, Route: "/workspaces/{id}/clear-cache", Workspace: wsGateA, Action: "clear_cache", Outcome: "accepted"}
	if len(rig.audit) != 1 || rig.audit[0] != want {
		t.Errorf("audit %+v, want %+v", rig.audit, want)
	}
	rig = newWsGate(t, true)
	if w := serve(rig.g, wreq("/workspaces/"+wsGateA+"/clear-cache", `{"confirm":true}`)); w.Code == 200 || rig.wsp.count() != 0 {
		t.Errorf("a body with a field: %d, socket calls %d", w.Code, rig.wsp.count())
	}
}

// STOP-BTN (task #2123): the fourteenth template, POST /workspaces/{id}/stop-anyway, is proxied to the workspaces socket only, with the canonical `{}` body, and audited with its own
// closed action stop_anyway (never as a plain stop).
func TestTheStopAnywayTemplateReachesOnlyTheWorkspacesSocketAndIsAuditedAsItself(t *testing.T) {
	rig := newWsGate(t, true)
	if w := serve(rig.g, wreq("/workspaces/"+wsGateA+"/stop-anyway", " { } ")); w.Code != 200 {
		t.Fatalf("stop-anyway: %d %s", w.Code, w.Body.String())
	}
	if rig.others() != 0 || rig.wsp.count() != 1 || rig.wsp.calls[0].URL.Path != "/workspaces/"+wsGateA+"/stop-anyway" || rig.wsp.bodies[0] != `{}` {
		t.Fatalf("calls: other %d workspaces %d", rig.others(), rig.wsp.count())
	}
	want := ProjectAudit{Event: "workspace_stop_anyway", Operator: testUser, Route: "/workspaces/{id}/stop-anyway", Workspace: wsGateA, Action: "stop_anyway", Outcome: "accepted"}
	if len(rig.audit) != 1 || rig.audit[0] != want {
		t.Errorf("audit %+v, want %+v", rig.audit, want)
	}
	rig = newWsGate(t, true)
	if w := serve(rig.g, wreq("/workspaces/"+wsGateA+"/stop-anyway", `{"force":true}`)); w.Code == 200 || rig.wsp.count() != 0 {
		t.Errorf("a body with a field: %d, socket calls %d", w.Code, rig.wsp.count())
	}
}

// WS-DELETE-2 (ADR-038 A14 slice 3, D145 and FIX-2063): the removal template, POST /workspaces/{id}/remove, is proxied to the workspaces socket only, with the canonical body
// {"confirm":"<id>"} (the one template whose body is not `{}`), with the longer bound of a removal, and audited with its template and the closed action remove.
func TestTheRemoveTemplateReachesOnlyTheWorkspacesSocketAndIsAudited(t *testing.T) {
	rig := newWsGate(t, true)
	if w := serve(rig.g, wreq("/workspaces/"+wsGateA+"/remove", ` { "confirm" : "`+wsGateA+`" } `)); w.Code != 200 {
		t.Fatalf("remove: %d %s", w.Code, w.Body.String())
	}
	if rig.others() != 0 || rig.wsp.count() != 1 || rig.wsp.calls[0].URL.Path != "/workspaces/"+wsGateA+"/remove" || rig.wsp.bodies[0] != `{"confirm":"`+wsGateA+`"}` {
		t.Fatalf("calls: other %d workspaces %d bodies %v", rig.others(), rig.wsp.count(), rig.wsp.bodies)
	}
	if d, ok := rig.wsp.calls[0].Context().Deadline(); !ok || time.Until(d) < 50*time.Minute {
		t.Errorf("the gate gives a removal %v, less than the Bridge's own bound", time.Until(d))
	}
	want := ProjectAudit{Event: "workspace_remove", Operator: testUser, Route: "/workspaces/{id}/remove", Workspace: wsGateA, Action: "remove", Outcome: "accepted"}
	if len(rig.audit) != 1 || rig.audit[0] != want {
		t.Errorf("audit %+v, want %+v", rig.audit, want)
	}
}

// A missing, another or an extra confirmation sends nothing to the socket; and no other template takes a confirm.
func TestTheRemoveTemplateTakesOnlyTheWorkspacesOwnIDAsItsConfirmation(t *testing.T) {
	other := "ws_bbbbbbbbbbbbbbbbbbbbbbbbbb"
	for name, body := range map[string]string{
		"empty object":     `{}`,
		"nothing":          ``,
		"another ID":       `{"confirm":"` + other + `"}`,
		"a boolean":        `{"confirm":true}`,
		"null":             `{"confirm":null}`,
		"a prefix":         `{"confirm":"` + wsGateA[:10] + `"}`,
		"with a space":     `{"confirm":"` + wsGateA + ` "}`,
		"an extra field":   `{"confirm":"` + wsGateA + `","force":true}`,
		"twice":            `{"confirm":"` + other + `","confirm":"` + wsGateA + `"}`,
		"after the object": `{"confirm":"` + wsGateA + `"}{}`,
		"an array":         `["` + wsGateA + `"]`,
		"the other case":   `{"Confirm":"` + wsGateA + `","x":1}`,
	} {
		rig := newWsGate(t, true)
		if w := serve(rig.g, wreq("/workspaces/"+wsGateA+"/remove", body)); w.Code == 200 || rig.wsp.count() != 0 {
			t.Errorf("%s: %d, socket calls %d", name, w.Code, rig.wsp.count())
		}
	}
	for _, p := range []string{"start", "stop", "clear-cache"} {
		rig := newWsGate(t, true)
		if w := serve(rig.g, wreq("/workspaces/"+wsGateA+"/"+p, `{"confirm":"`+wsGateA+`"}`)); w.Code == 200 || rig.wsp.count() != 0 {
			t.Errorf("%s took a confirm: %d", p, w.Code)
		}
	}
}

// START-SPACE (task #2505): the gate keeps, of a refusal's detail, only closed numbers and the closed kinds: nothing else of what the socket answered.
func TestTheGateKeepsOnlyTheClosedNumbersOfAQuotaDetail(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"free for a start":         {`{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota","detail":{"quota":"free","free_gib":9,"need_gib":10,"for_start":true}}`, `{"detail":{"for_start":true,"free_gib":9,"need_gib":10,"quota":"free"},"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		"starts":                   {`{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota","detail":{"quota":"starts","max":10}}`, `{"detail":{"max":10,"quota":"starts"},"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		"count":                    {`{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota","detail":{"quota":"count","count":8,"max":8}}`, `{"detail":{"count":8,"max":8,"quota":"count"},"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		"an unknown key":           {`{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota","detail":{"quota":"starts","max":10,"path":"/etc"}}`, `{"detail":{"max":10,"quota":"starts"},"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		"another kind":             {`{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota","detail":{"quota":"<img src=x>","max":10}}`, `{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		"a number too big":         {`{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota","detail":{"quota":"free","free_gib":99999999999,"need_gib":10}}`, `{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		"a negative":               {`{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota","detail":{"quota":"starts","max":-1}}`, `{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		"a text number":            {`{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota","detail":{"quota":"starts","max":"10"}}`, `{"error_code":"UPSTREAM_FAILURE","reason":"workspace_quota"}`},
		"detail on another reason": {`{"error_code":"CONFLICT","reason":"workspace_busy","detail":{"quota":"starts","max":10}}`, `{"error_code":"CONFLICT","reason":"workspace_busy"}`},
		"a success":                {`{"detail":{"quota":"starts","max":10}}`, `{}`},
	} {
		status := 503
		if name == "a success" {
			status = 200
		}
		if got := string(cleanWorkspaceAnswer(status, []byte(tc.in))); got != tc.want {
			t.Errorf("%s: %s, want %s", name, got, tc.want)
		}
	}
}
