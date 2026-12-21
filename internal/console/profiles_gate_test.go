package console

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// ADR-038 A2 HP1: the gate's two profile templates, POST /profiles/{name} and POST /profiles/{name}/secrets/{secret}, proxied ONLY to console.profiles_socket. Every
// ADR-033 S5 check applies; the body is decoded strictly and re-encoded; the answer is rebuilt from its closed fields; and a secret value is in no record.

const (
	pfCanary  = "CANARY-ghp_0123456789abcdefghij-NEVER-LOG"
	pfFields  = `{"version":2,"description":"d","model":"claude-opus-5-5","git_name":"A B","git_email":"a@b.example"}`
	pfSetBody = `{"action":"set","value":"` + pfCanary + `","expires":"2027-05-06"}`
)

type pfRig struct {
	g     *Gate
	dash  *fakeUpstream
	proj  *fakeProjects
	ext   *fakeProjects
	prof  *fakeProjects
	audit []ProjectAudit
	acc   []Access
}

func newPfGate(t *testing.T, profiles bool) *pfRig {
	t.Helper()
	rig := &pfRig{proj: &fakeProjects{}, ext: &fakeProjects{}, prof: &fakeProjects{status: 200, body: `{"version":3,"fingerprint":"0a1b2c3d"}`}}
	g, up, _ := newGate(t, func(o *Options) {
		o.ProjectsTransport, o.ExtensionsTransport = rig.proj, rig.ext
		if profiles {
			o.ProfilesTransport = rig.prof
		}
		o.ProjectAudit = func(a ProjectAudit) { rig.audit = append(rig.audit, a) }
		o.Journal = func(a Access) { rig.acc = append(rig.acc, a) }
	})
	rig.g, rig.dash = g, up
	return rig
}

func (r *pfRig) others() int { return r.proj.count() + r.ext.count() + r.dash.count() }

func TestProfileTemplatesReachOnlyTheProfilesSocketWithACanonicalBody(t *testing.T) {
	rig := newPfGate(t, true)
	for _, c := range []struct{ target, body string }{
		{"/profiles/default", `{"version":2,"model":"claude-opus-5-5","description":"d","git_email":"a@b.example","git_name":"A B"}`}, // another key order
		{"/profiles/work-1/secrets/github_token", ` ` + pfSetBody},
	} {
		w := serve(rig.g, wreq(c.target, c.body))
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", c.target, w.Code, w.Body.String())
		}
	}
	if rig.others() != 0 || rig.prof.count() != 2 {
		t.Fatalf("calls: other %d profiles %d", rig.others(), rig.prof.count())
	}
	if rig.prof.calls[0].URL.Path != "/profiles/default" || rig.prof.calls[1].URL.Path != "/profiles/work-1/secrets/github_token" {
		t.Errorf("paths %s %s", rig.prof.calls[0].URL.Path, rig.prof.calls[1].URL.Path)
	}
	if rig.prof.bodies[0] != pfFields {
		t.Errorf("fields body %s", rig.prof.bodies[0])
	}
	if rig.prof.bodies[1] != pfSetBody {
		t.Errorf("secret body %s", rig.prof.bodies[1])
	}
	for _, c := range rig.prof.calls {
		if got := len(c.Header); got != 2 || c.Header.Get("Content-Type") != "application/json" || c.Header.Get(HeaderOperator) != testUser {
			t.Errorf("headers %v", c.Header)
		}
	}
}

// the one place the value goes is the body to the Bridge; no record, no response, no journal line and no log line holds it.
func TestASecretValueIsInNoRecordOfTheGate(t *testing.T) {
	var logs bytes.Buffer
	var mu sync.Mutex
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&lockedWriter{&mu, &logs}, nil)))
	defer slog.SetDefault(prev)
	for _, status := range []int{200, 409, 400, 500} {
		rig := newPfGate(t, true)
		rig.prof.status = status
		rig.prof.body = `{"version":3,"fingerprint":"0a1b2c3d","error_code":"CONFLICT","reason":"exists","echo":"` + pfCanary + `","value":"` + pfCanary + `"}`
		g, _, _ := newGate(t, func(o *Options) {
			o.ProfilesTransport = rig.prof
			o.Journal = func(a Access) { rig.acc = append(rig.acc, a) }
		}) // the default slog audit
		w := serve(g, wreq("/profiles/default/secrets/github_token", pfSetBody))
		out := fmt.Sprintf("%d %s %v %+v %#v", w.Code, w.Body.String(), w.Header(), rig.acc, rig.audit)
		if strings.Contains(out, "CANARY") {
			t.Errorf("status %d: the value reached the response or a record: %s", status, out)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Contains(logs.String(), "CANARY") || !strings.Contains(logs.String(), "profile_secret") {
		t.Errorf("the log: %s", logs.String())
	}
	if strings.Contains(logs.String(), "0a1b2c3d") {
		t.Errorf("the gate's audit holds a fingerprint (the Bridge's line does, the gate's does not): %s", logs.String())
	}
}

type lockedWriter struct {
	mu *sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

func TestTheGateRebuildsTheAnswerFromItsClosedFields(t *testing.T) {
	rig := newPfGate(t, true)
	rig.prof.body = `{"version":3,"fingerprint":"0a1b2c3d","note":"x","value":"` + pfCanary + `"}`
	w := serve(rig.g, wreq("/profiles/default/secrets/k", pfSetBody))
	if w.Code != 200 || w.Body.String() != `{"fingerprint":"0a1b2c3d","version":3}` {
		t.Errorf("success answer %d %q", w.Code, w.Body.String())
	}
	rig.prof.status, rig.prof.body = 409, `{"error_code":"CONFLICT","reason":"stale","extra":"`+pfCanary+`"}`
	w = serve(rig.g, wreq("/profiles/default", pfFields))
	if w.Code != 409 || w.Body.String() != `{"error_code":"CONFLICT","reason":"stale"}` {
		t.Errorf("refusal answer %d %q", w.Code, w.Body.String())
	}
	rig.prof.status, rig.prof.body = 400, `{"error_code":"bad code","reason":"Not Closed!","fingerprint":"zz"}`
	if w = serve(rig.g, wreq("/profiles/default", pfFields)); w.Body.String() != `{}` {
		t.Errorf("an answer outside the closed shapes: %q", w.Body.String())
	}
	rig.prof.status, rig.prof.body = 200, `{"version":3,"fingerprint":"not-8-hex"}`
	if w = serve(rig.g, wreq("/profiles/default", pfFields)); w.Body.String() != `{"version":3}` {
		t.Errorf("a malformed fingerprint: %q", w.Body.String())
	}
}

func TestProfileRefusalsNeverTouchAnySocket(t *testing.T) {
	big := `{"action":"set","value":"` + strings.Repeat("a", 5000) + `"}`
	cases := []struct {
		name   string
		r      *http.Request
		status int
	}{
		{"no custom header", wreq("/profiles/default", pfFields, without("X-Cirak-Console-Action")), 403},
		{"custom header 0", wreq("/profiles/default", pfFields, with("X-Cirak-Console-Action", "0")), 403},
		{"no origin", wreq("/profiles/default", pfFields, without("Origin")), 403},
		{"foreign origin", wreq("/profiles/default", pfFields, with("Origin", "https://evil.example")), 403},
		{"cross-site fetch metadata", wreq("/profiles/default", pfFields, with("Sec-Fetch-Site", "cross-site")), 403},
		{"no secret header", wreq("/profiles/default", pfFields, without(HeaderGate)), 403},
		{"no identity", wreq("/profiles/default", pfFields, without(HeaderUser)), 403},
		{"wrong host", wreq("/profiles/default", pfFields, func(r *http.Request) { r.Host = "evil.example" }), 403},
		{"form content type", wreq("/profiles/default", pfFields, with("Content-Type", "application/x-www-form-urlencoded")), 415},
		{"text content type", wreq("/profiles/default", pfFields, with("Content-Type", "text/plain")), 415},
		{"query", wreq("/profiles/default?x=1", pfFields), 400},
		{"secret query", wreq("/profiles/default/secrets/k?value=v", pfSetBody), 400},
		{"oversize body", wreq("/profiles/default/secrets/k", big), 413},
		{"unknown key", wreq("/profiles/default/secrets/k", `{"action":"set","value":"v","x":1}`), 400},
		{"duplicate key", wreq("/profiles/default/secrets/k", `{"action":"set","value":"a","value":"b"}`), 400},
		{"upper-case key", wreq("/profiles/default/secrets/k", `{"action":"set","Value":"v"}`), 400},
		{"delete with a value", wreq("/profiles/default/secrets/k", `{"action":"delete","value":"v"}`), 400},
		{"set without a value", wreq("/profiles/default/secrets/k", `{"action":"set"}`), 400},
		{"value with a space", wreq("/profiles/default/secrets/k", `{"action":"set","value":"a b"}`), 400},
		{"bad action", wreq("/profiles/default/secrets/k", `{"action":"read"}`), 400},
		{"fields with a missing key", wreq("/profiles/default", `{"version":1}`), 400},
		{"fields with a bad model", wreq("/profiles/default", strings.Replace(pfFields, "claude-opus-5-5", "a b", 1)), 400},
		{"empty body", wreq("/profiles/default", ``), 400},
		{"upper-case profile", wreq("/profiles/Default", pfFields), 404},
		{"profile with a dot", wreq("/profiles/a.b", pfFields), 404},
		{"profile too long", wreq("/profiles/"+strings.Repeat("a", 33), pfFields), 404},
		{"secret with a dash", wreq("/profiles/default/secrets/a-b", pfSetBody), 404},
		{"secret upper-case", wreq("/profiles/default/secrets/K", pfSetBody), 404},
		{"secret name missing", wreq("/profiles/default/secrets/", pfSetBody), 404},
		{"secret too long", wreq("/profiles/default/secrets/"+strings.Repeat("a", 33), pfSetBody), 404},
		{"wrong segment", wreq("/profiles/default/secret/k", pfSetBody), 404},
		{"deeper path", wreq("/profiles/default/secrets/k/x", pfSetBody), 404},
		{"trailing slash", wreq("/profiles/default/", pfFields), 404},
		{"percent escape", wreq("/profiles/def%61ult", pfFields), 404},
		{"dot dot", wreq("/profiles/../projects", regJSON), 404},
		{"the list route", wreq("/profiles", pfFields), 405},
		{"PUT", func() *http.Request { r := wreq("/profiles/default", pfFields); r.Method = "PUT"; return r }(), 405},
		{"DELETE", func() *http.Request { r := wreq("/profiles/default/secrets/k", ``); r.Method = "DELETE"; return r }(), 405},
	}
	for _, c := range cases {
		rig := newPfGate(t, true)
		w := serve(rig.g, c.r)
		if w.Code != c.status {
			t.Errorf("%s: status %d, want %d", c.name, w.Code, c.status)
		}
		if rig.others() != 0 || rig.prof.count() != 0 {
			t.Errorf("%s: reached a socket (other %d, profiles %d)", c.name, rig.others(), rig.prof.count())
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" {
			t.Errorf("%s: audit %+v", c.name, rig.audit)
		}
		if strings.Contains(fmt.Sprintf("%+v %s", rig.audit, w.Body.String()), "CANARY") {
			t.Errorf("%s: a value in a record", c.name)
		}
	}
}

func TestWithoutAProfilesSocketTheTemplatesDoNotExist(t *testing.T) {
	rig := newPfGate(t, false)
	for _, target := range []string{"/profiles/default", "/profiles/default/secrets/k"} {
		body := pfFields
		if strings.Contains(target, "secrets") {
			body = pfSetBody
		}
		w := serve(rig.g, wreq(target, body))
		if w.Code != 405 && w.Code != 404 {
			t.Errorf("%s: %d", target, w.Code)
		}
	}
	if rig.others() != 0 {
		t.Errorf("a POST reached another socket: %d", rig.others())
	}
	// and the other sockets' templates never reach the profiles socket
	rig2 := newPfGate(t, true)
	serve(rig2.g, wreq("/projects", regJSON))
	serve(rig2.g, wreq("/workers/w1/extensions/approve", `{"digest":"`+strings.Repeat("a", 64)+`"}`))
	if rig2.prof.count() != 0 {
		t.Errorf("another template reached the profiles socket")
	}
}

func TestProfileUpstreamFailureIsABadGatewayWithNoDetail(t *testing.T) {
	rig := newPfGate(t, true)
	rig.prof.err = fmt.Errorf("dial unix /run/x/profiles.sock: connect: no such file or directory %s", pfCanary)
	w := serve(rig.g, wreq("/profiles/default/secrets/k", pfSetBody))
	if w.Code != 502 || strings.Contains(w.Body.String(), "dial") || strings.Contains(w.Body.String(), "sock") || strings.Contains(w.Body.String(), "CANARY") {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if len(rig.audit) != 1 || rig.audit[0].Outcome != "upstream_error" || rig.audit[0].Profile != "default" || rig.audit[0].Secret != "k" || rig.audit[0].Action != "set" {
		t.Errorf("audit %+v", rig.audit)
	}
}

func TestProfileAuditNamesTheProfileTheSecretAndTheActionOnly(t *testing.T) {
	rig := newPfGate(t, true)
	serve(rig.g, wreq("/profiles/work/secrets/gh_token", pfSetBody))
	serve(rig.g, wreq("/profiles/work/secrets/gh_token", `{"action":"delete"}`))
	serve(rig.g, wreq("/profiles/work", pfFields))
	want := []ProjectAudit{
		{Event: "profile_secret", Route: tmplProfileSecret, Profile: "work", Secret: "gh_token", Action: "set", Operator: testUser, Outcome: "accepted"},
		{Event: "profile_secret", Route: tmplProfileSecret, Profile: "work", Secret: "gh_token", Action: "delete", Operator: testUser, Outcome: "accepted"},
		{Event: "profile_fields", Route: tmplProfileFields, Profile: "work", Action: "update", Operator: testUser, Outcome: "accepted"},
	}
	if len(rig.audit) != 3 {
		t.Fatalf("audit %+v", rig.audit)
	}
	for i, w := range want {
		if rig.audit[i] != w {
			t.Errorf("audit %d = %+v, want %+v", i, rig.audit[i], w)
		}
	}
	for _, a := range rig.acc {
		if a.Route != tmplProfileSecret && a.Route != tmplProfileFields || strings.ContainsAny(a.Route+a.Reason+a.SessionID, "?") {
			t.Errorf("journal %+v", a)
		}
	}
}

// the read side: the list and one profile are GET pages of the dashboard through the gate; nothing near them is.
func TestTheGateServesTheProfilePagesAndNothingNearThem(t *testing.T) {
	g, up, _ := newGate(t)
	for target, path := range map[string]string{"/profiles": "/profiles", "/profiles/default": "/profiles/default", "/profiles/a-b-1": "/profiles/a-b-1", "/dashboard-profiles.js": "/dashboard-profiles.js"} {
		before := up.count()
		if w := serve(g, req("GET", target)); w.Code != 200 || up.count() != before+1 || up.last(t).URL.Path != path {
			t.Errorf("%s: %d", target, w.Code)
		}
	}
	g, up, _ = newGate(t) // a fresh gate: the refusals are counted from zero
	for _, target := range []string{"/profiles/", "/profiles/Default", "/profiles/a.b", "/profiles/default/secrets/k", "/profiles/default/", "/profiles/%64efault", "/profile", "/profiles.json", "/api/profiles", "/api/state/profiles"} {
		r := req("GET", "/health")
		r.RequestURI = target
		wantStatus(t, target, serve(g, r), up, 404)
	}
}
