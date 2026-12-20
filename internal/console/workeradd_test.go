package console

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

// D91 (task #1448): the fourth POST template, POST /workers/add, proxied ONLY to console.workers_socket. Every ADR-033 S5 check stays; the body is exactly
// {"name","repo"} and optionally "gh_from"; every refusal makes zero calls to every socket.

const (
	addP  = "/workers/add"
	addOK = `{"name":"w1","repo":"nevzatcirak/cirak"}`
)

type addRig struct {
	g     *Gate
	dash  *fakeUpstream
	proj  *fakeProjects
	ext   *fakeProjects
	work  *fakeProjects
	audit []ProjectAudit
}

func newAddGate(t *testing.T, work bool) *addRig {
	t.Helper()
	rig := &addRig{proj: &fakeProjects{}, ext: &fakeProjects{}, work: &fakeProjects{status: 202, body: `{"accepted":true,"restart":"pending"}`}}
	g, up, _ := newGate(t, func(o *Options) {
		o.ProjectsTransport, o.ExtensionsTransport = rig.proj, rig.ext
		if work {
			o.WorkersTransport = rig.work
		}
		o.ProjectAudit = func(a ProjectAudit) { rig.audit = append(rig.audit, a) }
	})
	rig.g, rig.dash = g, up
	return rig
}

func (r *addRig) calls() int { return r.proj.count() + r.ext.count() + r.work.count() + r.dash.count() }

func TestAddWorkerRefusalsNeverTouchAnySocket(t *testing.T) {
	big := `{"name":"w1","repo":"o/r","pad":"` + strings.Repeat("x", 5000) + `"}`
	cases := []struct {
		name   string
		r      *http.Request
		status int
		reason string
		op     bool
	}{
		{"no custom header", wreq(addP, addOK, without("X-Cirak-Console-Action")), 403, "csrf", true},
		{"custom header 0", wreq(addP, addOK, with("X-Cirak-Console-Action", "0")), 403, "csrf", true},
		{"custom header twice", wreq(addP, addOK, add("X-Cirak-Console-Action", "1")), 403, "csrf", true},
		{"no Origin", wreq(addP, addOK, without("Origin")), 403, "origin", false},
		{"foreign Origin", wreq(addP, addOK, with("Origin", "https://evil.example.test")), 403, "origin", false},
		{"cross-site Sec-Fetch-Site", wreq(addP, addOK, with("Sec-Fetch-Site", "cross-site")), 403, "csrf", true},
		{"no secret", wreq(addP, addOK, without(HeaderGate)), 403, "secret", false},
		{"a wrong identity", wreq(addP, addOK, with(HeaderUser, "someone-else")), 403, "identity", false},
		{"a wrong host", wreq(addP, addOK, func(r *http.Request) { r.Host = "evil.example.test" }), 403, "host", false},
		{"form content type", wreq(addP, addOK, with("Content-Type", "application/x-www-form-urlencoded")), 415, "content_type", true},
		{"a body over 4 KiB", wreq(addP, big), 413, "body", true},
		{"a query", wreq(addP+"?x=1", addOK), 400, "query", true},
		{"an unknown field", wreq(addP, `{"name":"w1","repo":"o/r","lifecycle":"/x"}`), 400, "json", true},
		{"a duplicate name", wreq(addP, `{"name":"w1","name":"w2","repo":"o/r"}`), 400, "json", true},
		{"a duplicate repo", wreq(addP, `{"name":"w1","repo":"o/r","repo":"o/s"}`), 400, "json", true},
		{"a duplicate gh_from", wreq(addP, `{"name":"w1","repo":"o/r","gh_from":"w2","gh_from":"w3"}`), 400, "json", true},
		{"an escaped key", wreq(addP, `{"nam\u0065":"w1","repo":"o/r"}`), 400, "json", true},
		{"an escaped value", wreq(addP, `{"name":"w\u0031","repo":"o/r"}`), 400, "json", true},
		{"trailing data", wreq(addP, addOK+`{}`), 400, "json", true},
		{"an array", wreq(addP, `[`+addOK+`]`), 400, "json", true},
		{"null", wreq(addP, `null`), 400, "json", true},
		{"an empty body", wreq(addP, ``), 400, "json", true},
		{"an empty object", wreq(addP, `{}`), 400, "json", true},
		{"no repo", wreq(addP, `{"name":"w1"}`), 400, "json", true},
		{"no name", wreq(addP, `{"repo":"o/r"}`), 400, "json", true},
		{"a number name", wreq(addP, `{"name":1,"repo":"o/r"}`), 400, "json", true},
		{"a null repo", wreq(addP, `{"name":"w1","repo":null}`), 400, "json", true},
		{"an upper-case name", wreq(addP, `{"name":"W1","repo":"o/r"}`), 400, "json", true},
		{"a nine-letter name", wreq(addP, `{"name":"abcdefghi","repo":"o/r"}`), 400, "json", true},
		{"an empty name", wreq(addP, `{"name":"","repo":"o/r"}`), 400, "json", true},
		{"a dotted name", wreq(addP, `{"name":"a.b","repo":"o/r"}`), 400, "json", true},
		{"a name with a newline", wreq(addP, `{"name":"w1\n","repo":"o/r"}`), 400, "json", true},
		{"a repo without a slash", wreq(addP, `{"name":"w1","repo":"orepo"}`), 400, "json", true},
		{"a repo with two slashes", wreq(addP, `{"name":"w1","repo":"o/r/x"}`), 400, "json", true},
		{"a dot repo", wreq(addP, `{"name":"w1","repo":"o/."}`), 400, "json", true},
		{"a dot-dot repo", wreq(addP, `{"name":"w1","repo":"o/.."}`), 400, "json", true},
		{"a .git repo", wreq(addP, `{"name":"w1","repo":"o/r.git"}`), 400, "json", true},
		{"an owner with a leading dash", wreq(addP, `{"name":"w1","repo":"-o/r"}`), 400, "json", true},
		{"a forty-character owner", wreq(addP, `{"name":"w1","repo":"`+strings.Repeat("a", 40)+`/r"}`), 400, "json", true},
		{"a repo with a space", wreq(addP, `{"name":"w1","repo":"o/r x"}`), 400, "json", true},
		{"a repo with a newline", wreq(addP, `{"name":"w1","repo":"o/r\n"}`), 400, "json", true},
		{"a url as the repo", wreq(addP, `{"name":"w1","repo":"https://github.com/o/r"}`), 400, "json", true},
		{"gh_from the worker itself", wreq(addP, `{"name":"w1","repo":"o/r","gh_from":"w1"}`), 400, "json", true},
		{"a bad gh_from", wreq(addP, `{"name":"w1","repo":"o/r","gh_from":"../w2"}`), 400, "json", true},
		{"an empty gh_from", wreq(addP, `{"name":"w1","repo":"o/r","gh_from":""}`), 400, "json", true},
		{"PUT", wreq(addP, addOK, func(r *http.Request) { r.Method = "PUT" }), 405, "method", false},
		{"DELETE", wreq(addP, ``, func(r *http.Request) { r.Method = "DELETE" }), 405, "method", false},
		{"a trailing slash", wreq(addP+"/", addOK), 404, "path", false},
		{"upper-case path", wreq("/Workers/add", addOK), 404, "path", false},
		{"an extra segment", wreq(addP+"/w1", addOK), 405, "method", false},
	}
	for _, tc := range cases {
		rig := newAddGate(t, true)
		var seen []string
		rig.g.observe = func(reason string) { seen = append(seen, reason) }
		w := serve(rig.g, tc.r)
		if w.Code != tc.status {
			t.Errorf("%s: status %d, want %d (%q)", tc.name, w.Code, tc.status, w.Body.String())
		}
		if rig.calls() != 0 {
			t.Errorf("%s: %d projects, %d extensions, %d workers, %d dashboard call(s) for a refused request", tc.name, rig.proj.count(), rig.ext.count(), rig.work.count(), rig.dash.count())
		}
		if len(seen) != 1 || seen[0] != tc.reason {
			t.Errorf("%s: refusal reason %v, want %q", tc.name, seen, tc.reason)
		}
		if b := w.Body.String(); strings.Contains(b, "o/r") || strings.Contains(b, testSecret) || strings.Contains(b, "w1") {
			t.Errorf("%s: the refusal echoes a request value: %q", tc.name, b)
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Reason != tc.reason || (rig.audit[0].Operator != "") != tc.op {
			t.Errorf("%s: audit %+v", tc.name, rig.audit)
		}
	}
}

func TestAddWorkerAcceptedGoesOnlyToTheWorkersSocketWithTheCanonicalBody(t *testing.T) {
	rig := newAddGate(t, true)
	// the client's field order, spacing and case of the keys' neighbours do not reach the socket: it receives the validated values in a fixed order
	w := serve(rig.g, wreq(addP, ` { "gh_from" : "w2", "repo":"nevzatcirak/cirak.x", "name":"w1" } `))
	if w.Code != 202 || w.Body.String() != `{"accepted":true,"restart":"pending"}` {
		t.Fatalf("answer %d %q", w.Code, w.Body.String())
	}
	if rig.proj.count() != 0 || rig.ext.count() != 0 || rig.dash.count() != 0 || rig.work.count() != 1 {
		t.Fatalf("calls: projects %d, extensions %d, dashboard %d, workers %d", rig.proj.count(), rig.ext.count(), rig.dash.count(), rig.work.count())
	}
	if got := rig.work.bodies[0]; got != `{"name":"w1","repo":"nevzatcirak/cirak.x","gh_from":"w2"}` {
		t.Errorf("upstream body %q", got)
	}
	c := rig.work.calls[0]
	if c.Method != "POST" || c.URL.Path != "/workers/add" || c.URL.RawQuery != "" || c.Header.Get(HeaderOperator) != testUser {
		t.Errorf("upstream request %s %s?%s operator %q", c.Method, c.URL.Path, c.URL.RawQuery, c.Header.Get(HeaderOperator))
	}
	for k := range c.Header {
		switch k {
		case "Content-Type", HeaderOperator:
		default:
			t.Errorf("a client header reached the socket: %s", k)
		}
	}
	if len(rig.audit) != 1 {
		t.Fatalf("audit %+v", rig.audit)
	}
	a := rig.audit[0]
	if a.Event != "worker_add" || a.Route != "/workers/add" || a.Outcome != "accepted" || a.Worker != "w1" || a.Operator != testUser || a.Project != "" {
		t.Errorf("audit %+v", a)
	}
	if s := fmt.Sprintf("%+v", a); strings.Contains(s, "nevzatcirak") || strings.Contains(s, "w2") {
		t.Errorf("the gate's audit line carries the repository or the login source: %s", s)
	}
}

func TestAddWorkerWithoutTheSocketDoesNotExist(t *testing.T) {
	rig := newAddGate(t, false)
	if w := serve(rig.g, wreq(addP, addOK)); w.Code != 404 && w.Code != 405 {
		t.Errorf("status %d", w.Code)
	}
	if rig.calls() != 0 {
		t.Errorf("%d call(s) with the template off", rig.calls())
	}
}

func TestAddWorkerSocketRefusalAndErrorAreForwardedAsClosedWordsAndAudited(t *testing.T) {
	rig := newAddGate(t, true)
	rig.work.status, rig.work.body = 403, `{"error_code":"FORBIDDEN","reason":"same_user"}`
	if w := serve(rig.g, wreq(addP, addOK)); w.Code != 403 {
		t.Fatalf("status %d", w.Code)
	}
	if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Code != "FORBIDDEN" || rig.audit[0].Reason != "same_user" {
		t.Errorf("audit %+v", rig.audit)
	}
	rig2 := newAddGate(t, true)
	rig2.work.err = io.ErrUnexpectedEOF
	if w := serve(rig2.g, wreq(addP, addOK)); w.Code != 502 {
		t.Fatalf("status %d", w.Code)
	}
	if len(rig2.audit) != 1 || rig2.audit[0].Outcome != "upstream_error" {
		t.Errorf("audit %+v", rig2.audit)
	}
}

func TestOnlyTheAddTemplateReachesTheWorkersSocket(t *testing.T) {
	for _, p := range []string{"/projects", "/projects/shyntr/onboard", "/workers/w1/extensions/approve", "/workers/add/w1", "/workers", "/workers/", "/workers/add/", "/add"} {
		rig := newAddGate(t, true)
		body := regJSON
		switch {
		case strings.HasSuffix(p, "/onboard"):
			body = onbJSON
		case strings.Contains(p, "/extensions/"):
			body = approveOK
		case strings.Contains(p, "/workers"):
			body = addOK
		}
		serve(rig.g, wreq(p, body))
		if rig.work.count() != 0 {
			t.Errorf("POST %s reached the workers socket", p)
		}
		if rig.dash.count() != 0 {
			t.Errorf("POST %s reached the dashboard socket", p)
		}
	}
	rig := newAddGate(t, true)
	serve(rig.g, wreq(addP, addOK))
	if rig.proj.count() != 0 || rig.ext.count() != 0 {
		t.Error("the add template reached the projects or the extensions socket")
	}
}

// The read side: the page and the status of one add are GET routes of the dashboard; the gate builds the upstream path from the validated name only.
func TestTheAddWorkerPagesAreReadRoutesWithAClosedShape(t *testing.T) {
	rig := newAddGate(t, true)
	for _, p := range []string{"/workers/add", "/workers/add/w1"} {
		if w := serve(rig.g, req("GET", p)); w.Code != 200 {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
	if rig.dash.count() != 2 || rig.dash.calls[0].URL.Path != "/workers/add" || rig.dash.calls[1].URL.Path != "/workers/add/w1" {
		t.Fatalf("dashboard calls %d", rig.dash.count())
	}
	serve(rig.g, req("GET", "/workers/add/w1?x=1&name=evil"))
	if last := rig.dash.calls[len(rig.dash.calls)-1]; last.URL.RawQuery != "" {
		t.Errorf("query reached the dashboard: %q", last.URL.RawQuery)
	}
	before := rig.dash.count()
	for _, p := range []string{"/workers/add/", "/workers/add/W1", "/workers/add/abcdefghi", "/workers/add/w1/x", "/workers/add/%77%31", "/workers/add/../w1/extensions", "/workers/add//", "/workers/ADD"} {
		if w := serve(rig.g, req("GET", p)); w.Code != 404 {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
	if rig.dash.count() != before {
		t.Error("a refused add path reached the dashboard")
	}
	// a worker called add keeps its extensions page
	if w := serve(rig.g, req("GET", "/workers/add/extensions")); w.Code != 200 || rig.dash.calls[len(rig.dash.calls)-1].URL.Path != "/workers/add/extensions" {
		t.Errorf("GET /workers/add/extensions: %d", w.Code)
	}
}

func TestWorkersSocketKeyIsOptionalAbsoluteAndItsOwnSocket(t *testing.T) {
	c, err := load(goodEnv())
	if err != nil || c.WorkersSocket != "" {
		t.Fatalf("unset: %+v %v", c, err)
	}
	e := goodEnv()
	e["CIRAK_CONSOLE_WORKERS_SOCKET"] = "/run/user/1000/cirak/workers.sock"
	if c, err := load(e); err != nil || c.WorkersSocket != "/run/user/1000/cirak/workers.sock" {
		t.Fatalf("set: %+v %v", c, err)
	}
	for name, v := range map[string]string{"relative": "workers.sock", "unclean": "/run/x/../workers.sock", "the dashboard socket": "/run/user/1000/cirak/dashboard.sock", "trailing slash": "/run/x/"} {
		e := goodEnv()
		e["CIRAK_CONSOLE_WORKERS_SOCKET"] = v
		if _, err := load(e); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, other := range []string{"CIRAK_CONSOLE_PROJECTS_SOCKET", "CIRAK_CONSOLE_EXTENSIONS_SOCKET"} {
		e := goodEnv()
		e[other] = "/run/user/1000/cirak/other.sock"
		e["CIRAK_CONSOLE_WORKERS_SOCKET"] = "/run/user/1000/cirak/other.sock"
		if _, err := load(e); err == nil {
			t.Errorf("the %s socket was accepted as the workers socket", other)
		}
	}
}
