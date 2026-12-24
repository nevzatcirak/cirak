package console

import (
	"net/http"
	"strings"
	"testing"
)

// ADR-038 A4 CN1 (D100 item 3, ADR-031 amendment): the four connect routes are on console.profiles_socket in the record, and refused by the gate until a handler exists. A
// request for one reaches no socket and is a 404 with the gate's own text; the write list still has exactly the seven templates; CN3 and CN5 add a route by adding its template,
// its handler and this test's expectation together.

var connectRoutes = []struct{ method, path string }{
	{"POST", "/profiles/default/connect/claude"},
	{"POST", "/profiles/default/connect/claude_login"},
	{"POST", "/profiles/default/connect/github"},
	{"POST", "/profiles/default/connect/claude/code"},
	{"POST", "/profiles/default/connect/github/cancel"},
	{"GET", "/profiles/default/connect/claude"},
	{"GET", "/profiles/default/connect/claude_login"},
	{"GET", "/profiles/default/connect/github"},
}

func TestTheFourConnectRoutesAreRefusedByTheGateUntilAHandlerExists(t *testing.T) {
	for _, c := range connectRoutes {
		if c.method == "POST" {
			rig := newPfGate(t, true)
			w := serve(rig.g, wreq(c.path, `{}`))
			if w.Code != http.StatusNotFound {
				t.Errorf("POST %s: status %d, want 404", c.path, w.Code)
			}
			if rig.others() != 0 || rig.prof.count() != 0 {
				t.Errorf("POST %s: reached a socket (other %d, profiles %d)", c.path, rig.others(), rig.prof.count())
			}
			continue
		}
		g, up, _ := newGate(t)
		r := req("GET", "/health")
		r.RequestURI = c.path
		wantStatus(t, c.path, serve(g, r), up, 404)
	}
}

func TestTheWriteSurfaceStillHasExactlyItsSevenTemplates(t *testing.T) {
	got := WriteTemplates()
	if len(got) != 7 {
		t.Fatalf("%d templates: %v", len(got), got)
	}
	for _, tmpl := range got {
		if strings.Contains(tmpl, "connect") {
			t.Errorf("a connect template is served before it has a handler: %s", tmpl)
		}
	}
}

// The amendment is in ADR-031 with the four templates, the shared socket, the closed accounts and the words the answer may carry.
func TestADR031AmendmentRecordsTheFourConnectRoutesOnTheProfilesSocket(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-031-remote-operator-console.md")
	i := strings.Index(adr, "**Amendment (ADR-038 A4 CN1, task #1623, D100 item 3).**")
	if i < 0 {
		t.Fatal("ADR-031 lacks the A4 amendment")
	}
	am := adr[i:]
	if j := strings.Index(am, "\n\n"); j >= 0 {
		am = am[:j]
	}
	for _, want := range []string{"**four** templates", "`POST /profiles/{name}/connect/{account}`", "`POST /profiles/{name}/connect/{account}/code`", "`POST /profiles/{name}/connect/{account}/cancel`",
		"`GET /profiles/{name}/connect/{account}`", "`claude`, `claude_login`, `github`", "**only** to `console.profiles_socket`", "no new socket", "refused by the gate", "until a handler exists",
		"`WriteTemplates` still has seven", "the audit line names the operator, the profile, the account and the closed word, never a link, a code or a token", "4 KiB", "same-origin"} {
		if !strings.Contains(am, want) {
			t.Errorf("the amendment lacks %q", want)
		}
	}
}
