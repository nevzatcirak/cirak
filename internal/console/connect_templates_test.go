package console

import (
	"net/http"
	"strings"
	"testing"
)

// ADR-038 A4 CN5 (D100 item 3, ADR-031 amendments of CN1 and CN5): the connect routes are on console.profiles_socket. CN5 builds `github` only: its start and cancel reach the
// profiles socket with the secret forms' checks and the body `{}`; every other route of A4 3.4 (the Claude accounts, a code, the read) is refused by the gate until its handler
// exists, with no socket touched. The write list is exactly nine templates.

const connBody = `{}`

func TestTheTwoGitHubConnectRoutesReachTheProfilesSocketWithTheEmptyBodyAlone(t *testing.T) {
	for _, c := range []struct{ path, action string }{
		{"/profiles/default/connect/github", "connect_github"},
		{"/profiles/default/connect/github/cancel", "connect_cancel"},
	} {
		rig := newPfGate(t, true)
		w := serve(rig.g, wreq(c.path, connBody))
		if w.Code != 200 {
			t.Errorf("POST %s: %d", c.path, w.Code)
		}
		if rig.prof.count() != 1 || rig.others() != 0 || rig.prof.bodies[0] != connBody || rig.prof.calls[0].URL.Path != c.path {
			t.Errorf("POST %s: profiles %d, other %d, body %v", c.path, rig.prof.count(), rig.others(), rig.prof.bodies)
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != "accepted" || rig.audit[0].Profile != "default" || rig.audit[0].Action != c.action || rig.audit[0].Secret != "" {
			t.Errorf("POST %s: audit %+v", c.path, rig.audit)
		}
	}
}

// Everything but `{}` is refused whole, before any socket: a client cannot name a link, a code, a client id or a scope.
func TestAConnectRequestCarriesNothingButTheEmptyObject(t *testing.T) {
	for _, path := range []string{"/profiles/default/connect/github", "/profiles/default/connect/github/cancel"} {
		for _, body := range []string{``, `null`, `[]`, `{"client_id":"x"}`, `{"verification_uri":"https://evil.example"}`, `{"scope":"repo"}`, `{} {}`, `{}x`, `{"a":1,"a":2}`} {
			rig := newPfGate(t, true)
			if w := serve(rig.g, wreq(path, body)); w.Code != 400 {
				t.Errorf("POST %s %q: %d, want 400", path, body, w.Code)
			}
			if rig.prof.count() != 0 || rig.others() != 0 {
				t.Errorf("POST %s %q reached a socket", path, body)
			}
		}
	}
}

// The S5 checks apply to a connect as to a secret form: each refusal is the same status, no socket, one audit line.
func TestConnectRefusalsNeverTouchAnySocket(t *testing.T) {
	path := "/profiles/default/connect/github"
	cases := []struct {
		name   string
		r      *http.Request
		status int
	}{
		{"no custom header", wreq(path, connBody, without("X-Cirak-Console-Action")), 403},
		{"no origin", wreq(path, connBody, without("Origin")), 403},
		{"foreign origin", wreq(path, connBody, with("Origin", "https://evil.example")), 403},
		{"cross-site fetch metadata", wreq(path, connBody, with("Sec-Fetch-Site", "cross-site")), 403},
		{"no secret header", wreq(path, connBody, without(HeaderGate)), 403},
		{"no identity", wreq(path, connBody, without(HeaderUser)), 403},
		{"wrong host", wreq(path, connBody, func(r *http.Request) { r.Host = "evil.example" }), 403},
		{"form content type", wreq(path, connBody, with("Content-Type", "application/x-www-form-urlencoded")), 415},
		{"query", wreq(path+"?x=1", connBody), 400},
		{"oversize body", wreq(path, `{"x":"`+strings.Repeat("a", 5000)+`"}`), 413},
		{"upper-case profile", wreq("/profiles/Default/connect/github", connBody), 404},
		{"trailing slash", wreq(path+"/", connBody), 404},
		{"percent escape", wreq("/profiles/default/connect/g%69thub", connBody), 404},
		{"cancel of cancel", wreq(path+"/cancel/cancel", connBody), 404},
	}
	for _, c := range cases {
		rig := newPfGate(t, true)
		if w := serve(rig.g, c.r); w.Code != c.status {
			t.Errorf("%s: status %d, want %d", c.name, w.Code, c.status)
		}
		if rig.others() != 0 || rig.prof.count() != 0 {
			t.Errorf("%s: reached a socket", c.name)
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" {
			t.Errorf("%s: audit %+v", c.name, rig.audit)
		}
	}
}

// Without the profiles socket the connect templates do not exist, as the secret form's do not.
func TestWithoutAProfilesSocketTheConnectTemplatesDoNotExist(t *testing.T) {
	rig := newPfGate(t, false)
	if w := serve(rig.g, wreq("/profiles/default/connect/github", connBody)); w.Code != 404 || rig.prof.count() != 0 || rig.others() != 0 {
		t.Errorf("status %d, profiles %d, other %d", w.Code, rig.prof.count(), rig.others())
	}
}

// The routes of A4 3.4 whose handler does not exist are refused by the gate: the Claude accounts, a code, an account nobody knows, and the read.
func TestTheRoutesWithoutAHandlerAreRefusedByTheGate(t *testing.T) {
	for _, p := range []string{"/profiles/default/connect/claude", "/profiles/default/connect/claude_login", "/profiles/default/connect/claude/cancel", "/profiles/default/connect/claude/code",
		"/profiles/default/connect/github/code", "/profiles/default/connect/gitlab", "/profiles/default/connect/", "/profiles/default/connect"} {
		rig := newPfGate(t, true)
		if w := serve(rig.g, wreq(p, connBody)); w.Code != http.StatusNotFound {
			t.Errorf("POST %s: status %d, want 404", p, w.Code)
		}
		if rig.others() != 0 || rig.prof.count() != 0 {
			t.Errorf("POST %s: reached a socket", p)
		}
	}
	for _, p := range []string{"/profiles/default/connect/claude", "/profiles/default/connect/claude_login", "/profiles/default/connect/github", "/profiles/default/connect/github/cancel"} {
		g, up, _ := newGate(t)
		r := req("GET", "/health")
		r.RequestURI = p
		wantStatus(t, "GET "+p, serve(g, r), up, 404)
	}
}

// The amendments are in ADR-031: CN1 records the four templates, CN5 builds two of them for `github` and says what stays refused.
func TestADR031AmendmentsRecordTheConnectRoutesOnTheProfilesSocket(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-031-remote-operator-console.md")
	para := func(head string) string {
		i := strings.Index(adr, head)
		if i < 0 {
			t.Fatalf("ADR-031 lacks %q", head)
		}
		am := adr[i:]
		if j := strings.Index(am, "\n\n"); j >= 0 {
			am = am[:j]
		}
		return am
	}
	cn1 := para("**Amendment (ADR-038 A4 CN1, task #1623, D100 item 3).**")
	for _, want := range []string{"**four** templates", "`POST /profiles/{name}/connect/{account}`", "`POST /profiles/{name}/connect/{account}/code`", "`POST /profiles/{name}/connect/{account}/cancel`",
		"`GET /profiles/{name}/connect/{account}`", "`claude`, `claude_login`, `github`", "**only** to `console.profiles_socket`", "no new socket", "refused by the gate", "until a handler exists",
		"the audit line names the operator, the profile, the account and the closed word, never a link, a code or a token", "4 KiB", "same-origin"} {
		if !strings.Contains(cn1, want) {
			t.Errorf("the CN1 amendment lacks %q", want)
		}
	}
	cn5 := para("**Amendment (ADR-038 A4 CN5, task #1625).**")
	for _, want := range []string{"**two** of the four", "`POST /profiles/{name}/connect/github`", "`POST /profiles/{name}/connect/github/cancel`", "exactly `{}`", "`WriteTemplates` has nine",
		"`claude`, `claude_login`, the code route and the `GET` stay refused", "never a link, a code, a client id or a token", "`console.github_client_id`"} {
		if !strings.Contains(cn5, want) {
			t.Errorf("the CN5 amendment lacks %q", want)
		}
	}
}
