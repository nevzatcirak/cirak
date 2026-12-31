package console

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/nevzatcirak/cirak/internal/projects"
	"sync"
	"testing"
)

// ADR-033 S5 (D55 Q1): the gate's write surface. Exactly two POST templates, `/projects` and `/projects/<name>/onboard`, are proxied, only to the projects
// socket, with every ADR-031 gate kept (Host, secret, identity) plus the custom header, the exact Origin, application/json only, a body of at most 4 KiB,
// no query and a strictly decoded body. Every refusal is a table case with ZERO calls to the projects socket (a counting fake) and zero to the dashboard.

type fakeProjects struct {
	mu     sync.Mutex
	calls  []*http.Request
	bodies []string
	status int
	body   string
	err    error
	big    bool
}

func (f *fakeProjects) RoundTrip(r *http.Request) (*http.Response, error) {
	var b []byte
	if r.Body != nil {
		b, _ = io.ReadAll(r.Body)
	}
	f.mu.Lock()
	f.calls = append(f.calls, r.Clone(r.Context()))
	f.bodies = append(f.bodies, string(b))
	st, body, err, big := f.status, f.body, f.err, f.big
	f.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if st == 0 {
		st = 200
	}
	if body == "" {
		body = `{"project":{"name":"shyntr"},"replay":false}`
	}
	if big {
		body = strings.Repeat("x", 70<<10)
	}
	return &http.Response{StatusCode: st, Header: http.Header{"Content-Type": {"application/json"}, "Set-Cookie": {"a=b"}, "Server": {"projects"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func (f *fakeProjects) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

type writeRig struct {
	g     *Gate
	dash  *fakeUpstream
	proj  *fakeProjects
	audit []ProjectAudit
	acc   []Access
}

func newWriteGate(t *testing.T, enabled bool) *writeRig {
	t.Helper()
	rig := &writeRig{proj: &fakeProjects{}}
	g, up, _ := newGate(t, func(o *Options) {
		if enabled {
			o.ProjectsTransport = rig.proj
		}
		o.ProjectAudit = func(a ProjectAudit) { rig.audit = append(rig.audit, a) }
		o.Journal = func(a Access) { rig.acc = append(rig.acc, a) }
	})
	rig.g, rig.dash = g, up
	return rig
}

const (
	regJSON = `{"name":"shyntr","remote":"shyntr/shyntr","harnesses":["opencode"],"idempotency_key":"key-0000-0001"}`
	onbJSON = `{"idempotency_key":"key-0000-0002"}`
)

// wreq is an admitted POST: the gate headers, the exact Origin, the custom header, Sec-Fetch-Site and application/json; mods break it one way at a time.
func wreq(target, body string, mods ...func(*http.Request)) *http.Request {
	all := append([]func(*http.Request){
		with("Origin", "https://"+testHost), with("X-Cirak-Console-Action", "1"), with("Content-Type", "application/json"), with("Sec-Fetch-Site", "same-origin"),
	}, mods...)
	r := req("POST", target, all...)
	r.Body = io.NopCloser(strings.NewReader(body))
	r.ContentLength = int64(len(body))
	return r
}

func TestWriteSurfaceRefusalsNeverTouchEitherSocket(t *testing.T) {
	big := `{"name":"shyntr","remote":"shyntr/shyntr","idempotency_key":"key-0000-0001","pad":"` + strings.Repeat("x", 5000) + `"}`
	chunked := func(body string) func(*http.Request) {
		return func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(body)); r.ContentLength = -1 }
	}
	cases := []struct {
		name   string
		r      *http.Request
		status int
		reason string // the Observe word
		op     bool   // the audit line carries the operator (the identity pair had matched)
	}{
		// the CSRF rules
		{"no custom header", wreq("/projects", regJSON, without("X-Cirak-Console-Action")), 403, "csrf", true},
		{"custom header 0", wreq("/projects", regJSON, with("X-Cirak-Console-Action", "0")), 403, "csrf", true},
		{"custom header true", wreq("/projects", regJSON, with("X-Cirak-Console-Action", "true")), 403, "csrf", true},
		{"custom header empty", wreq("/projects", regJSON, with("X-Cirak-Console-Action", "")), 403, "csrf", true},
		{"custom header twice", wreq("/projects", regJSON, add("X-Cirak-Console-Action", "1")), 403, "csrf", true},
		{"no Origin", wreq("/projects", regJSON, without("Origin")), 403, "origin", false},
		{"foreign Origin", wreq("/projects", regJSON, with("Origin", "https://evil.example.test")), 403, "origin", false},
		{"http Origin", wreq("/projects", regJSON, with("Origin", "http://"+testHost)), 403, "origin", false},
		{"Origin with a port", wreq("/projects", regJSON, with("Origin", "https://"+testHost+":443")), 403, "origin", false},
		{"null Origin", wreq("/projects", regJSON, with("Origin", "null")), 403, "origin", false},
		{"Origin with a path", wreq("/projects", regJSON, with("Origin", "https://"+testHost+"/")), 403, "origin", false},
		{"Origin twice", wreq("/projects", regJSON, add("Origin", "https://"+testHost)), 403, "origin", false},
		{"cross-site Sec-Fetch-Site", wreq("/projects", regJSON, with("Sec-Fetch-Site", "cross-site")), 403, "csrf", true},
		{"same-site Sec-Fetch-Site", wreq("/projects", regJSON, with("Sec-Fetch-Site", "same-site")), 403, "csrf", true},
		{"none Sec-Fetch-Site", wreq("/projects", regJSON, with("Sec-Fetch-Site", "none")), 403, "csrf", true},
		{"Sec-Fetch-Site twice", wreq("/projects", regJSON, add("Sec-Fetch-Site", "same-origin")), 403, "csrf", true},
		// the content type
		{"form content type", wreq("/projects", regJSON, with("Content-Type", "application/x-www-form-urlencoded")), 415, "content_type", true},
		{"text/plain", wreq("/projects", regJSON, with("Content-Type", "text/plain")), 415, "content_type", true},
		{"json with a charset", wreq("/projects", regJSON, with("Content-Type", "application/json; charset=utf-8")), 415, "content_type", true},
		{"upper-case json", wreq("/projects", regJSON, with("Content-Type", "Application/JSON")), 415, "content_type", true},
		{"no content type", wreq("/projects", regJSON, without("Content-Type")), 415, "content_type", true},
		{"two content types", wreq("/projects", regJSON, add("Content-Type", "application/json")), 415, "content_type", true},
		// the body and the query
		{"a body over 4 KiB", wreq("/projects", big), 413, "body", true},
		{"a body over 4 KiB of unknown length", wreq("/projects", big, chunked(big)), 413, "body", true},
		{"a query", wreq("/projects?x=1", regJSON), 400, "query", true},
		{"an empty query", wreq("/projects?", regJSON), 400, "query", true},
		{"a query on onboard", wreq("/projects/shyntr/onboard?x=1", onbJSON), 400, "query", true},
		{"an unknown field (a trust flag)", wreq("/projects", `{"name":"shyntr","remote":"shyntr/shyntr","trust_instructions":true,"idempotency_key":"key-0000-0001"}`), 400, "json", true},
		{"an unknown field (a url)", wreq("/projects", `{"name":"shyntr","remote":"shyntr/shyntr","url":"https://x.test/a.git","idempotency_key":"key-0000-0001"}`), 400, "json", true},
		{"a token field", wreq("/projects", `{"name":"shyntr","remote":"shyntr/shyntr","token":"ghp_x","idempotency_key":"key-0000-0001"}`), 400, "json", true},
		{"a duplicate key", wreq("/projects", `{"name":"a","name":"b","remote":"shyntr/shyntr","idempotency_key":"key-0000-0001"}`), 400, "json", true},
		{"trailing data", wreq("/projects", regJSON+`{}`), 400, "json", true},
		{"not json", wreq("/projects", `name=shyntr`), 400, "json", true},
		{"an empty body", wreq("/projects", ``), 400, "json", true},
		{"null", wreq("/projects", `null`), 400, "json", true},
		{"a short key", wreq("/projects", `{"name":"shyntr","remote":"shyntr/shyntr","idempotency_key":"short"}`), 400, "json", true},
		{"a bad name", wreq("/projects", `{"name":"../x","remote":"shyntr/shyntr","idempotency_key":"key-0000-0001"}`), 400, "json", true},
		{"a field of the register body on onboard", wreq("/projects/shyntr/onboard", `{"name":"shyntr","idempotency_key":"key-0000-0002"}`), 400, "json", true},
		// the gates in front
		{"no secret", wreq("/projects", regJSON, without(HeaderGate)), 403, "secret", false},
		{"a wrong secret", wreq("/projects", regJSON, with(HeaderGate, testSecret+"x")), 403, "secret", false},
		{"no identity", wreq("/projects", regJSON, without(HeaderUser), without(HeaderEmail)), 403, "identity", false},
		{"a wrong identity", wreq("/projects", regJSON, with(HeaderUser, "someone-else")), 403, "identity", false},
		{"a wrong host", wreq("/projects", regJSON, func(r *http.Request) { r.Host = "evil.example.test" }), 403, "host", false},
		// the closed route set
		{"PUT", wreq("/projects", regJSON, func(r *http.Request) { r.Method = "PUT" }), 405, "method", false},
		{"DELETE", wreq("/projects/shyntr", ``, func(r *http.Request) { r.Method = "DELETE" }), 405, "method", false},
		{"PATCH", wreq("/projects/shyntr/onboard", onbJSON, func(r *http.Request) { r.Method = "PATCH" }), 405, "method", false},
		{"POST to a read path", wreq("/health", regJSON), 405, "method", false},
		{"POST to the sessions page", wreq("/sessions", regJSON), 405, "method", false},
		{"POST to an unlisted path", wreq("/admin", regJSON), 404, "path", false},
		{"POST to /projects/x (a page the dashboard serves for GET since LIMITS-FORM: the method is the refusal)", wreq("/projects/shyntr", regJSON), 405, "method", false},
		{"POST to /projects/", wreq("/projects/", regJSON), 404, "path", false},
		{"POST to an extra segment", wreq("/projects/shyntr/onboard/x/y", onbJSON), 404, "path", false},
		{"POST with an upper-case path", wreq("/Projects", regJSON), 404, "path", false},
		{"POST with an encoded slash", wreq("/projects%2Fshyntr%2Fonboard", onbJSON), 404, "path", false},
		{"POST with a bad project name", wreq("/projects/SHYNTR/onboard", onbJSON), 404, "path", false},
		{"POST with a dot-dot name", wreq("/projects/../onboard", onbJSON), 404, "path", false},
		{"POST with an absolute-form target", wreq("https://"+testHost+"/projects", regJSON, func(r *http.Request) { r.RequestURI = "https://" + testHost + "/projects" }), 404, "path", false},
		{"GET /project (no such page)", req("GET", "/project"), 404, "path", false},
		{"HEAD /projects/shyntr/onboard", req("HEAD", "/projects/shyntr/onboard"), 404, "path", false},
	}
	for _, tc := range cases {
		rig := newWriteGate(t, true)
		var seen []string
		rig.g.observe = func(reason string) { seen = append(seen, reason) }
		w := serve(rig.g, tc.r)
		if w.Code != tc.status {
			t.Errorf("%s: status %d, want %d (%q)", tc.name, w.Code, tc.status, w.Body.String())
		}
		if rig.proj.count() != 0 || rig.dash.count() != 0 {
			t.Errorf("%s: %d projects-socket and %d dashboard call(s) for a refused request", tc.name, rig.proj.count(), rig.dash.count())
		}
		if len(seen) != 1 || seen[0] != tc.reason {
			t.Errorf("%s: refusal reason %v, want %q", tc.name, seen, tc.reason)
		}
		// the refusal's body echoes nothing
		if b := w.Body.String(); strings.Contains(b, "shyntr") || strings.Contains(b, testSecret) {
			t.Errorf("%s: the refusal echoes a request value: %q", tc.name, b)
		}
		// every refused POST and every refused write method is audited (ADR-033 section 2: every outcome); a GET or HEAD is the read surface's
		if want := tc.r.Method != "GET" && tc.r.Method != "HEAD"; want && len(rig.audit) != 1 || !want && len(rig.audit) != 0 {
			t.Errorf("%s: %d project audit lines (a refused %s)", tc.name, len(rig.audit), tc.r.Method)
		}
		for _, a := range rig.audit {
			if a.Outcome != "refused" || a.Reason != tc.reason || (a.Operator != "") != tc.op {
				t.Errorf("%s: audit %+v (operator expected: %v)", tc.name, a, tc.op)
			}
			if a.Event != "project_register" && a.Event != "project_onboard" && a.Event != "project_limits" && a.Event != "project_console" {
				t.Errorf("%s: audit event %q", tc.name, a.Event)
			}
		}
	}
}

func TestWriteSurfaceIsOffWithoutAProjectsSocket(t *testing.T) {
	rig := newWriteGate(t, false)
	for _, target := range []string{"/projects", "/projects/shyntr/onboard", "/health"} {
		w := serve(rig.g, wreq(target, regJSON))
		if w.Code != 405 || w.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("POST %s without a projects socket: %d Allow=%q", target, w.Code, w.Header().Get("Allow"))
		}
	}
	if rig.proj.count() != 0 || rig.dash.count() != 0 {
		t.Error("a refused POST reached a socket")
	}
}

func TestRegisterAndOnboardReachOnlyTheProjectsSocket(t *testing.T) {
	for _, tc := range []struct {
		name, target, body, wantPath, wantBody, event, project string
	}{
		{"register", "/projects", `{ "idempotency_key" : "key-0000-0001", "remote":"shyntr/shyntr", "name":"shyntr", "harnesses":["opencode"] }`, "/projects",
			`{"name":"shyntr","remote":"shyntr/shyntr","harnesses":["opencode"],"idempotency_key":"key-0000-0001"}`, "project_register", "shyntr"},
		{"register without harnesses", "/projects", `{"name":"shyntr","remote":"shyntr/shyntr","idempotency_key":"key-0000-0001"}`, "/projects",
			`{"name":"shyntr","remote":"shyntr/shyntr","idempotency_key":"key-0000-0001"}`, "project_register", "shyntr"},
		{"onboard", "/projects/shyntr/onboard", ` {"idempotency_key":"key-0000-0002"} `, "/projects/shyntr/onboard", `{"idempotency_key":"key-0000-0002"}`, "project_onboard", "shyntr"},
		// LIMITS-1: the third template; the body is the five numbers, re-encoded in a fixed order
		{"limits", "/projects/shyntr/limits", ` {"max_workspaces":0,"max_runs":3, "disk_gib":10,"pids":512,"cpus":2,"memory_mib":3072} `, "/projects/shyntr/limits", `{"memory_mib":3072,"cpus":2,"pids":512,"disk_gib":10,"max_runs":3,"max_workspaces":0}`, "project_limits", "shyntr"},
	} {
		rig := newWriteGate(t, true)
		r := wreq(tc.target, tc.body, with("Cookie", "session=SECRET-COOKIE"), with("Authorization", "Bearer SECRET-BEARER"), with("X-Forwarded-For", "6.6.6.6"), with("Referer", "https://x.test/"), with("Connection", "X-Cirak-Operator"))
		w := serve(rig.g, r)
		if w.Code != 200 || rig.proj.count() != 1 || rig.dash.count() != 0 {
			t.Fatalf("%s: status %d, projects-socket calls %d, dashboard calls %d (%q)", tc.name, w.Code, rig.proj.count(), rig.dash.count(), w.Body.String())
		}
		up := rig.proj.calls[0]
		if up.Method != "POST" || up.URL.Path != tc.wantPath || up.URL.RawQuery != "" || up.Host != "projects.invalid" || up.URL.Host != "projects.invalid" {
			t.Errorf("%s: upstream request %s %s?%s host %q", tc.name, up.Method, up.URL.Path, up.URL.RawQuery, up.Host)
		}
		var keys []string
		for k := range up.Header {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if got := strings.Join(keys, ","); got != "Content-Type,X-Cirak-Operator" {
			t.Errorf("%s: upstream headers %q, want exactly Content-Type,X-Cirak-Operator", tc.name, got)
		}
		if up.ContentLength != int64(len(tc.wantBody)) {
			t.Errorf("%s: upstream content length %d, want %d", tc.name, up.ContentLength, len(tc.wantBody))
		}
		if up.Header.Get("X-Cirak-Operator") != testUser || up.Header.Get("Content-Type") != "application/json" {
			t.Errorf("%s: upstream header values %v", tc.name, up.Header)
		}
		if got := rig.proj.bodies[0]; got != tc.wantBody {
			t.Errorf("%s: upstream body %q, want the canonical %q", tc.name, got, tc.wantBody)
		}
		if strings.Contains(fmt.Sprint(up.Header), "SECRET") || strings.Contains(rig.proj.bodies[0], "SECRET") {
			t.Errorf("%s: a client credential reached the projects socket", tc.name)
		}
		// the answer: the status and the JSON body, with the gate's security headers, and none of the upstream's other headers
		if !strings.Contains(w.Body.String(), `"project"`) || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" ||
			w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Server") != "" {
			t.Errorf("%s: answer %d %v %q", tc.name, w.Code, w.Header(), w.Body.String())
		}
		if len(rig.audit) != 1 {
			t.Fatalf("%s: audit lines %+v", tc.name, rig.audit)
		}
		a := rig.audit[0]
		if a.Event != tc.event || a.Operator != testUser || a.Project != tc.project || a.Outcome != "accepted" || a.Code != "" {
			t.Errorf("%s: audit %+v", tc.name, a)
		}
		if tc.event == "project_register" && a.Route != "/projects" || tc.event == "project_onboard" && a.Route != "/projects/{name}/onboard" {
			t.Errorf("%s: audit route %q", tc.name, a.Route)
		}
		// the console_access line too: the route template, never the raw path or the body
		if len(rig.acc) != 1 || rig.acc[0].Outcome != "allowed" || rig.acc[0].Route != a.Route {
			t.Errorf("%s: console_access %+v", tc.name, rig.acc)
		}
	}
}

func TestUpstreamAnswersAreRelayedWithTheirClosedCode(t *testing.T) {
	rig := newWriteGate(t, true)
	rig.proj.status, rig.proj.body = 409, `{"error_code":"CONFLICT","reason":"project_exists"}`
	w := serve(rig.g, wreq("/projects", regJSON))
	if w.Code != 409 || !strings.Contains(w.Body.String(), "project_exists") {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Code != "CONFLICT" || rig.audit[0].Reason != "project_exists" || rig.audit[0].Operator != testUser {
		t.Errorf("audit %+v", rig.audit)
	}
	// an upstream body that is not the closed shape yields no code in the audit line
	rig2 := newWriteGate(t, true)
	rig2.proj.status, rig2.proj.body = 500, `{"error_code":"<script>alert(1)</script>","reason":"has spaces"}`
	serve(rig2.g, wreq("/projects", regJSON))
	if len(rig2.audit) != 1 || rig2.audit[0].Code != "" || rig2.audit[0].Reason != "" || rig2.audit[0].Outcome != "refused" {
		t.Errorf("audit %+v", rig2.audit)
	}
}

func TestAnUnreachableOrOversizeProjectsSocketIsABadGateway(t *testing.T) {
	rig := newWriteGate(t, true)
	rig.proj.err = errors.New("dial unix /run/x.sock: connect: no such file or directory")
	w := serve(rig.g, wreq("/projects", regJSON))
	if w.Code != 502 || strings.Contains(w.Body.String(), "dial") || strings.Contains(w.Body.String(), "sock") {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if len(rig.audit) != 1 || rig.audit[0].Outcome != "upstream_error" || rig.audit[0].Operator != testUser {
		t.Errorf("audit %+v", rig.audit)
	}
	rig2 := newWriteGate(t, true)
	rig2.proj.big = true
	if w := serve(rig2.g, wreq("/projects", regJSON)); w.Code != 502 || w.Body.Len() > 100 {
		t.Fatalf("an oversize answer: %d (%d bytes)", w.Code, w.Body.Len())
	}
}

// (the name is the one main has; LIMITS-1 made the count thirteen)
func TestOnlyTwelvePostTemplatesExist(t *testing.T) {
	if got := WriteTemplates(); len(got) != 39 || strings.Join(got[33:], ",") != strings.Join(projects.RequestTemplates(), ",") || got[0] != "/projects" || got[1] != "/projects/{name}/onboard" || got[2] != "/projects/{name}/limits" || got[3] != "/workers/{name}/extensions/approve" || got[4] != "/workers/add" || got[5] != "/profiles/{name}" || got[6] != "/profiles/{name}/secrets/{secret}" || got[7] != "/profiles/{name}/opencode" || got[8] != "/profiles/{name}/connect/{account}" || got[9] != "/profiles/{name}/connect/{account}/cancel" || got[10] != "/workspaces/{id}/start" || got[11] != "/workspaces/{id}/stop" || got[12] != "/workspaces/{id}/clear-cache" || got[13] != "/workspaces/{id}/remove" || got[14] != "/workspaces/{id}/stop-anyway" || got[15] != "/publish/token" || got[16] != "/publish/switch" || got[17] != "/projects/{name}/publish" || got[18] != "/projects/{name}/publish/forget" || got[19] != "/login/test" || got[20] != "/login/on" || got[21] != "/login/off" || got[22] != "/login/link" || got[23] != "/login/link/confirm" || got[24] != "/login/unlink/{id}" || got[25] != "/login/settings" || got[26] != "/workspaces/{id}/agents/{agent}/archive" || got[28] != "/clone-key" || got[30] != "/projects/{name}/remove" || got[31] != "/projects/{name}/publish/key" || got[32] != "/archived/policy" {
		t.Fatalf("write templates: %v", got)
	}
	// every path the gate allows for a read, and a spread of neighbours, refuses a POST without a call to either socket; the only POSTs that reach the
	// projects socket are the two templates
	exact, prefixes := routeTemplates()
	var paths []string
	paths = append(paths, exact...)
	for _, p := range prefixes {
		paths = append(paths, p+"opencode/ses_1", p+"claudecode/x/turn/m1", p+"x")
	}
	paths = append(paths, "/projects", "/projects/shyntr", "/projects/shyntr/onboard", "/projects/shyntr/pause", "/projects/shyntr/delete", "/projects/shyntr/update",
		"/projects/shyntr/onboard/", "/project", "/api/projects", "/console/projects", "/projects.json", "/projects/shyntr/onboard.json")
	reaching := map[string]bool{}
	for _, p := range paths {
		rig := newWriteGate(t, true)
		body := regJSON
		if strings.HasSuffix(p, "/onboard") || strings.HasSuffix(p, "/pause") || strings.HasSuffix(p, "/delete") {
			body = onbJSON // a valid onboard body: a third template would accept it
		}
		serve(rig.g, wreq(p, body))
		if rig.dash.count() != 0 {
			t.Errorf("POST %s reached the dashboard socket", p)
		}
		if rig.proj.count() > 0 {
			reaching[p] = true
		}
	}
	if len(reaching) != 2 || !reaching["/projects"] || !reaching["/projects/shyntr/onboard"] {
		t.Errorf("paths that reached the projects socket: %v, want exactly /projects and /projects/shyntr/onboard", reaching)
	}
}

func TestWriteRefusalsCountAgainstTheBudgetOnlyWhenTheyAreAuthenticationFailures(t *testing.T) {
	rig := newWriteGate(t, true)
	// body, content-type and query refusals are not authentication failures: they never lock a peer out
	for i := 0; i < 30; i++ {
		r := wreq("/projects?x=1", regJSON, func(r *http.Request) { r.RemoteAddr = "10.9.9.9:1" })
		if w := serve(rig.g, r); w.Code != 400 {
			t.Fatalf("round %d: %d", i, w.Code)
		}
	}
	// a foreign Origin from a request with no proof is a cross-site signal: ten of them block the peer for what brings no proof ...
	noproof := func(r *http.Request) { r.Header.Del(HeaderGate); r.RemoteAddr = "10.8.8.8:1" }
	for i := 0; i < failBudget; i++ {
		serve(rig.g, wreq("/projects", regJSON, noproof, with("Origin", "https://evil.example")))
	}
	if w := serve(rig.g, wreq("/projects", regJSON, noproof)); w.Code != 429 {
		t.Errorf("after %d refusals with no proof the peer is not blocked: %d", failBudget, w.Code)
	}
	// ... but a request that carries the secret is refused for its own reason and never counted or stopped (D148)
	for i := 0; i < 3*failBudget; i++ {
		if w := serve(rig.g, wreq("/projects", regJSON, without("X-Cirak-Console-Action"), func(r *http.Request) { r.RemoteAddr = "10.8.8.8:1" })); w.Code != 403 {
			t.Fatalf("CSRF refusal %d of the secret: %d", i, w.Code)
		}
	}
	if w := serve(rig.g, wreq("/projects", regJSON, func(r *http.Request) { r.RemoteAddr = "10.8.8.8:1" })); w.Code != 200 {
		t.Errorf("a good write of the secret after the CSRF refusals: %d", w.Code)
	}
	if rig.proj.count() != 1 {
		t.Errorf("projects socket calls = %d, want 1 (only the good write)", rig.proj.count())
	}
}

func TestADroppedBodyNeverReachesTheSocketTwice(t *testing.T) {
	rig := newWriteGate(t, true)
	r := wreq("/projects", regJSON)
	r.Body = io.NopCloser(io.MultiReader(strings.NewReader(regJSON), bytes.NewReader(bytes.Repeat([]byte(" "), 100))))
	r.ContentLength = -1
	if w := serve(rig.g, r); w.Code != 200 || rig.proj.count() != 1 {
		t.Fatalf("a body of unknown length within the bound: %d, %d calls", w.Code, rig.proj.count())
	}
}
