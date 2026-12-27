package console

import (
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
)

// D85 item 4: the third POST template, POST /workers/{name}/extensions/approve, proxied ONLY to console.extensions_socket. Every ADR-033 S5 check stays; the body is
// exactly {"digest":"<64 lower-case hex>"}; every refusal makes zero calls to the extensions socket, the projects socket and the dashboard socket.

const (
	digestA   = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	approveP  = "/workers/w1/extensions/approve"
	approveOK = `{"digest":"` + digestA + `"}`
)

type extRig struct {
	g     *Gate
	dash  *fakeUpstream
	proj  *fakeProjects
	ext   *fakeProjects
	prof  *fakeProjects
	work  *fakeProjects
	audit []ProjectAudit
	acc   []Access
}

func newExtGate(t *testing.T, projects, ext bool) *extRig {
	t.Helper()
	rig := &extRig{proj: &fakeProjects{}, ext: &fakeProjects{status: 200, body: `{"approved":true,"names":3}`}, prof: &fakeProjects{status: 200, body: `{"version":3,"fingerprint":"0a1b2c3d"}`}, work: &fakeProjects{status: 202, body: `{"accepted":true,"worker":"w1","restart":"pending"}`}}
	g, up, _ := newGate(t, func(o *Options) {
		if projects {
			o.ProjectsTransport = rig.proj
		}
		if ext {
			o.ExtensionsTransport = rig.ext
			o.ProfilesTransport = rig.prof
			o.WorkersTransport = rig.work
		}
		o.ProjectAudit = func(a ProjectAudit) { rig.audit = append(rig.audit, a) }
		o.Journal = func(a Access) { rig.acc = append(rig.acc, a) }
	})
	rig.g, rig.dash = g, up
	return rig
}

func (r *extRig) calls() int { return r.proj.count() + r.ext.count() + r.dash.count() }

func TestApproveRefusalsNeverTouchAnySocket(t *testing.T) {
	big := `{"digest":"` + digestA + `","pad":"` + strings.Repeat("x", 5000) + `"}`
	chunked := func(body string) func(*http.Request) {
		return func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(body)); r.ContentLength = -1 }
	}
	cases := []struct {
		name   string
		r      *http.Request
		status int
		reason string
		op     bool
	}{
		{"no custom header", wreq(approveP, approveOK, without("X-Cirak-Console-Action")), 403, "csrf", true},
		{"custom header 0", wreq(approveP, approveOK, with("X-Cirak-Console-Action", "0")), 403, "csrf", true},
		{"custom header twice", wreq(approveP, approveOK, add("X-Cirak-Console-Action", "1")), 403, "csrf", true},
		{"no Origin", wreq(approveP, approveOK, without("Origin")), 403, "origin", false},
		{"foreign Origin", wreq(approveP, approveOK, with("Origin", "https://evil.example.test")), 403, "origin", false},
		{"null Origin", wreq(approveP, approveOK, with("Origin", "null")), 403, "origin", false},
		{"cross-site Sec-Fetch-Site", wreq(approveP, approveOK, with("Sec-Fetch-Site", "cross-site")), 403, "csrf", true},
		{"form content type", wreq(approveP, approveOK, with("Content-Type", "application/x-www-form-urlencoded")), 415, "content_type", true},
		{"json with a charset", wreq(approveP, approveOK, with("Content-Type", "application/json; charset=utf-8")), 415, "content_type", true},
		{"a body over 4 KiB", wreq(approveP, big), 413, "body", true},
		{"a body over 4 KiB of unknown length", wreq(approveP, big, chunked(big)), 413, "body", true},
		{"a query", wreq(approveP+"?x=1", approveOK), 400, "query", true},
		{"an unknown field", wreq(approveP, `{"digest":"`+digestA+`","names":["x"]}`), 400, "json", true},
		{"a duplicate digest", wreq(approveP, `{"digest":"`+digestA+`","digest":"`+digestA+`"}`), 400, "json", true},
		{"a different duplicate", wreq(approveP, `{"digest":"`+strings.Repeat("1", 64)+`","digest":"`+digestA+`"}`), 400, "json", true},
		{"an escaped duplicate key (F4)", wreq(approveP, `{"digest":"`+digestA+`","dig\u0065st":"`+strings.Repeat("1", 64)+`"}`), 400, "json", true},
		{"an escaped key alone", wreq(approveP, `{"dig\u0065st":"`+digestA+`"}`), 400, "json", true},
		{"an escaped value", wreq(approveP, `{"digest":"\u0030`+digestA[1:]+`"}`), 400, "json", true},
		{"a valid body padded past 4 KiB", wreq(approveP, approveOK+strings.Repeat(" ", 5000)), 413, "body", true},
		{"a valid body padded past 4 KiB, unknown length", wreq(approveP, approveOK+strings.Repeat(" ", 5000), chunked(approveOK+strings.Repeat(" ", 5000))), 413, "body", true},
		{"trailing data", wreq(approveP, approveOK+`{}`), 400, "json", true},
		{"an array", wreq(approveP, `[`+approveOK+`]`), 400, "json", true},
		{"null", wreq(approveP, `null`), 400, "json", true},
		{"an empty body", wreq(approveP, ``), 400, "json", true},
		{"an empty object", wreq(approveP, `{}`), 400, "json", true},
		{"a null digest", wreq(approveP, `{"digest":null}`), 400, "json", true},
		{"a number digest", wreq(approveP, `{"digest":1}`), 400, "json", true},
		{"a short digest", wreq(approveP, `{"digest":"`+digestA[:63]+`"}`), 400, "json", true},
		{"a long digest", wreq(approveP, `{"digest":"`+digestA+`0"}`), 400, "json", true},
		{"an upper-case digest", wreq(approveP, `{"digest":"`+strings.ToUpper(digestA)+`"}`), 400, "json", true},
		{"a digest with a newline", wreq(approveP, `{"digest":"`+digestA[:63]+`\n"}`), 400, "json", true},
		{"a project body", wreq(approveP, onbJSON), 400, "json", true},
		{"no secret", wreq(approveP, approveOK, without(HeaderGate)), 403, "secret", false},
		{"a wrong identity", wreq(approveP, approveOK, with(HeaderUser, "someone-else")), 403, "identity", false},
		{"a wrong host", wreq(approveP, approveOK, func(r *http.Request) { r.Host = "evil.example.test" }), 403, "host", false},
		{"PUT", wreq(approveP, approveOK, func(r *http.Request) { r.Method = "PUT" }), 405, "method", false},
		{"DELETE", wreq(approveP, ``, func(r *http.Request) { r.Method = "DELETE" }), 405, "method", false},
		{"an upper-case worker", wreq("/workers/W1/extensions/approve", approveOK), 404, "path", false},
		{"a nine-letter worker", wreq("/workers/abcdefghi/extensions/approve", approveOK), 404, "path", false},
		{"an empty worker", wreq("/workers//extensions/approve", approveOK), 404, "path", false},
		{"a dotted worker", wreq("/workers/a.b/extensions/approve", approveOK), 404, "path", false},
		{"a dot-dot worker", wreq("/workers/../extensions/approve", approveOK), 404, "path", false},
		{"an encoded worker", wreq("/workers/w%31/extensions/approve", approveOK), 404, "path", false},
		{"a trailing slash", wreq(approveP+"/", approveOK), 404, "path", false},
		{"an extra segment", wreq(approveP+"/x", approveOK), 404, "path", false},
		{"another verb word", wreq("/workers/w1/extensions/deny", approveOK), 404, "path", false},
		{"the page path (a read route: the method is the refusal)", wreq("/workers/w1/extensions", approveOK), 405, "method", false},
		{"the bare prefix", wreq("/workers/", approveOK), 404, "path", false},
		{"upper-case path", wreq("/Workers/w1/extensions/approve", approveOK), 404, "path", false},
		{"GET on the approve path", req("GET", approveP), 404, "path", false},
		{"HEAD on the approve path", req("HEAD", approveP), 404, "path", false},
	}
	for _, tc := range cases {
		rig := newExtGate(t, true, true)
		var seen []string
		rig.g.observe = func(reason string) { seen = append(seen, reason) }
		w := serve(rig.g, tc.r)
		if w.Code != tc.status {
			t.Errorf("%s: status %d, want %d (%q)", tc.name, w.Code, tc.status, w.Body.String())
		}
		if rig.calls() != 0 {
			t.Errorf("%s: %d projects, %d extensions, %d dashboard call(s) for a refused request", tc.name, rig.proj.count(), rig.ext.count(), rig.dash.count())
		}
		if len(seen) != 1 || seen[0] != tc.reason {
			t.Errorf("%s: refusal reason %v, want %q", tc.name, seen, tc.reason)
		}
		if b := w.Body.String(); strings.Contains(b, digestA) || strings.Contains(b, testSecret) || strings.Contains(b, "w1") {
			t.Errorf("%s: the refusal echoes a request value: %q", tc.name, b)
		}
		isWrite := tc.r.Method != "GET" && tc.r.Method != "HEAD"
		if isWrite && len(rig.audit) != 1 || !isWrite && len(rig.audit) != 0 {
			t.Errorf("%s: %d audit lines for a refused %s", tc.name, len(rig.audit), tc.r.Method)
		}
		for _, a := range rig.audit {
			if a.Outcome != "refused" || a.Reason != tc.reason || (a.Operator != "") != tc.op || a.Worker == digestA {
				t.Errorf("%s: audit %+v", tc.name, a)
			}
		}
	}
}

func TestApproveReachesOnlyTheExtensionsSocketWithTheCanonicalBody(t *testing.T) {
	rig := newExtGate(t, true, true)
	r := wreq(approveP, ` { "digest" : "`+digestA+`" } `, with("Cookie", "session=SECRET-COOKIE"), with("Authorization", "Bearer SECRET-BEARER"), with("X-Forwarded-For", "6.6.6.6"), with("Connection", "X-Cirak-Operator"))
	w := serve(rig.g, r)
	if w.Code != 200 || rig.ext.count() != 1 || rig.proj.count() != 0 || rig.dash.count() != 0 {
		t.Fatalf("status %d; extensions %d projects %d dashboard %d (%q)", w.Code, rig.ext.count(), rig.proj.count(), rig.dash.count(), w.Body.String())
	}
	up := rig.ext.calls[0]
	if up.Method != "POST" || up.URL.Path != approveP || up.URL.RawQuery != "" || up.Host != "projects.invalid" {
		t.Errorf("upstream request %s %s?%s host %q", up.Method, up.URL.Path, up.URL.RawQuery, up.Host)
	}
	var keys []string
	for k := range up.Header {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if got := strings.Join(keys, ","); got != "Content-Type,X-Cirak-Operator" {
		t.Errorf("upstream headers %q", got)
	}
	if up.Header.Get("X-Cirak-Operator") != testUser {
		t.Errorf("operator %q", up.Header.Get("X-Cirak-Operator"))
	}
	if got := rig.ext.bodies[0]; got != approveOK || up.ContentLength != int64(len(approveOK)) {
		t.Errorf("upstream body %q (length %d)", got, up.ContentLength)
	}
	if strings.Contains(strings.Join(rig.ext.bodies, ""), "SECRET") || strings.Contains(strings.Join(keys, ""), "Cookie") {
		t.Error("a client credential reached the extensions socket")
	}
	if w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Set-Cookie") != "" || w.Header().Get("Server") != "" {
		t.Errorf("answer headers %v", w.Header())
	}
	if len(rig.audit) != 1 {
		t.Fatalf("audit %+v", rig.audit)
	}
	a := rig.audit[0]
	if a.Event != "worker_extensions_approve" || a.Operator != testUser || a.Worker != "w1" || a.Project != "" || a.Outcome != "accepted" || a.Route != "/workers/{name}/extensions/approve" || a.Names != 3 {
		t.Errorf("audit %+v", a)
	}
	if len(rig.acc) != 1 || rig.acc[0].Route != a.Route || rig.acc[0].Outcome != "allowed" {
		t.Errorf("console_access %+v", rig.acc)
	}
}

func TestApproveRelaysTheClosedRefusalAndNeverTrustsTheCount(t *testing.T) {
	rig := newExtGate(t, false, true)
	rig.ext.status, rig.ext.body = 409, `{"error_code":"REFUSED","reason":"stale"}`
	w := serve(rig.g, wreq(approveP, approveOK))
	if w.Code != 409 || !strings.Contains(w.Body.String(), "stale") {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Reason != "stale" || rig.audit[0].Code != "REFUSED" || rig.audit[0].Names != 0 {
		t.Errorf("audit %+v", rig.audit)
	}
	for _, body := range []string{`{"names":-1}`, `{"names":99999}`, `{"names":"3"}`, `nope`} {
		r := newExtGate(t, false, true)
		r.ext.status, r.ext.body = 200, body
		serve(r.g, wreq(approveP, approveOK))
		if len(r.audit) != 1 || r.audit[0].Outcome != "accepted" || r.audit[0].Names != 0 {
			t.Errorf("answer %q: audit %+v", body, r.audit)
		}
	}
	// an unreachable socket and an oversize answer are a bad gateway that names nothing
	r2 := newExtGate(t, false, true)
	r2.ext.err = errors.New("dial unix /run/x.sock: no such file")
	if w := serve(r2.g, wreq(approveP, approveOK)); w.Code != 502 || strings.Contains(w.Body.String(), "sock") || len(r2.audit) != 1 || r2.audit[0].Outcome != "upstream_error" {
		t.Errorf("unreachable: %d %q %+v", w.Code, w.Body.String(), r2.audit)
	}
	r3 := newExtGate(t, false, true)
	r3.ext.big = true
	if w := serve(r3.g, wreq(approveP, approveOK)); w.Code != 502 {
		t.Errorf("oversize: %d", w.Code)
	}
}

// Each template reaches only its own socket, and a template whose socket is not configured does not exist.
func TestEachTemplateHasItsOwnSocketAndIsOffWithoutIt(t *testing.T) {
	only := newExtGate(t, false, true)
	// /projects is a page the dashboard serves for GET since LIMITS-FORM: without its socket the POST is a method refusal there, a 404 for the paths that are no page
	for _, c := range []struct {
		target, body string
		want         int
	}{{"/projects", regJSON, 405}, {"/projects/shyntr/onboard", onbJSON, 404}, {"/projects/shyntr/limits", limitsJSON, 404}} {
		if w := serve(only.g, wreq(c.target, c.body)); w.Code != c.want {
			t.Errorf("POST %s with only the extensions socket: %d", c.target, w.Code)
		}
	}
	if only.proj.count() != 0 || only.ext.count() != 0 || only.dash.count() != 0 {
		t.Error("a project template reached a socket without a projects socket")
	}
	proj := newExtGate(t, true, false)
	if w := serve(proj.g, wreq(approveP, approveOK)); w.Code != 405 && w.Code != 404 {
		t.Errorf("POST approve with only the projects socket: %d", w.Code)
	}
	if proj.proj.count() != 0 || proj.ext.count() != 0 || proj.dash.count() != 0 {
		t.Error("the approval reached a socket without an extensions socket")
	}
	both := newExtGate(t, true, true)
	serve(both.g, wreq("/projects", regJSON))
	serve(both.g, wreq("/projects/shyntr/onboard", onbJSON))
	serve(both.g, wreq(approveP, approveOK))
	if both.proj.count() != 2 || both.ext.count() != 1 || both.dash.count() != 0 {
		t.Errorf("projects %d (want 2), extensions %d (want 1), dashboard %d", both.proj.count(), both.ext.count(), both.dash.count())
	}
	if both.ext.calls[0].URL.Path != approveP || both.proj.calls[0].URL.Path != "/projects" || both.proj.calls[1].URL.Path != "/projects/shyntr/onboard" {
		t.Error("a template reached the wrong socket")
	}
	none := newExtGate(t, false, false)
	if w := serve(none.g, wreq(approveP, approveOK)); w.Code != 405 || w.Header().Get("Allow") != "GET, HEAD" {
		t.Errorf("no write surface: %d %q", w.Code, w.Header().Get("Allow"))
	}
}

// Every path the gate knows, and a spread of neighbours, with every socket on (the profiles socket too, review #1486 P3-4): the paths that reach any socket
// with a POST are exactly the seven templates (the workers socket of D91 on as well).
func TestExactlySixPostPathsReachASocket(t *testing.T) {
	exact, prefixes := routeTemplates()
	paths := append([]string{}, exact...)
	for _, p := range prefixes {
		paths = append(paths, p+"opencode/ses_1", p+"w1/extensions", p+"w1/extensions/approve", p+"x")
	}
	paths = append(paths, "/projects", "/projects/shyntr/onboard", "/workers/w1/extensions/approve", "/workers/w1/extensions/approve/", "/workers/w1/extensions/revoke",
		"/workers/w1/approve", "/workers/w1", "/workers", "/api/workers/w1/extensions/approve", "/extensions/approve",
		"/profiles/default", "/profiles/default/secrets/tok", "/profiles", "/profiles/", "/profiles/default/", "/profiles/default/secrets", "/profiles/default/secrets/", "/profiles/default/secrets/tok/x",
		"/profiles/Default", "/api/profiles/default", "/profiles/default/extensions/approve", "/workers/add", "/workers/add/", "/workers/add/w1", "/api/workers/add")
	reaching := map[string]string{}
	for _, p := range paths {
		rig := newExtGate(t, true, true)
		body := regJSON
		switch {
		case strings.HasSuffix(p, "/onboard"):
			body = onbJSON
		case p == "/workers/add":
			body = addOK
		case strings.Contains(p, "/workers/"):
			body = approveOK
		case strings.Contains(p, "/secrets/"):
			body = pfSetBody
		case strings.HasPrefix(p, "/profiles/"):
			body = pfFields
		}
		serve(rig.g, wreq(p, body))
		if rig.dash.count() != 0 {
			t.Errorf("POST %s reached the dashboard socket", p)
		}
		if rig.proj.count() > 0 {
			reaching[p] = "projects"
		}
		if rig.ext.count() > 0 {
			reaching[p] = "extensions"
		}
		if rig.prof.count() > 0 {
			reaching[p] = "profiles"
		}
		if rig.work.count() > 0 {
			reaching[p] = "workers"
		}
	}
	want := map[string]string{"/projects": "projects", "/projects/shyntr/onboard": "projects", "/workers/w1/extensions/approve": "extensions",
		"/profiles/default": "profiles", "/profiles/default/secrets/tok": "profiles", "/profiles/x": "profiles", "/workers/add": "workers"}
	if len(reaching) != len(want) {
		t.Fatalf("paths that reached a socket: %v, want %v", reaching, want)
	}
	for p, s := range want {
		if reaching[p] != s {
			t.Errorf("%s reached %q, want %q", p, reaching[p], s)
		}
	}
}

// The read side: the page and its script are GET routes of the dashboard; the gate builds the upstream path from the validated worker name only.
func TestTheWorkerPageIsAReadRouteWithAClosedShape(t *testing.T) {
	rig := newExtGate(t, true, true)
	for _, p := range []string{"/workers/w1/extensions", "/dashboard-extensions.js"} {
		if w := serve(rig.g, req("GET", p)); w.Code != 200 {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
	if rig.dash.count() != 2 || rig.dash.calls[0].URL.Path != "/workers/w1/extensions" || rig.dash.calls[1].URL.Path != "/dashboard-extensions.js" {
		t.Fatalf("dashboard calls %d", rig.dash.count())
	}
	// a query is dropped, never passed on
	serve(rig.g, req("GET", "/workers/w1/extensions?x=1&digest=abc"))
	if last := rig.dash.calls[len(rig.dash.calls)-1]; last.URL.RawQuery != "" {
		t.Errorf("query reached the dashboard: %q", last.URL.RawQuery)
	}
	before := rig.dash.count()
	for _, p := range []string{"/workers/", "/workers/w1", "/workers/w1/", "/workers/W1/extensions", "/workers/abcdefghi/extensions", "/workers/w1/extensions/", "/workers/w1/extensions/approve",
		"/workers/w1/extensions/x", "/workers/%77%31/extensions", "/workers/../extensions", "/workers/w1/../w2/extensions", "/workers//extensions"} {
		if w := serve(rig.g, req("GET", p)); w.Code != 404 {
			t.Errorf("GET %s: %d", p, w.Code)
		}
	}
	if rig.dash.count() != before {
		t.Error("a refused worker path reached the dashboard")
	}
}
