package console

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// ADR-038 A2 HP4: the seventh template, POST /profiles/{name}/opencode, proxied ONLY to console.profiles_socket. The body is decoded against the closed schema and
// re-encoded canonically; a widening key and a literal key are refused at the gate; the audit names the profile and the action and never the body.

const (
	ocCanary   = "CANARY-sk-oc-literal-NEVER-LOG"
	ocBodyJSON = `{"model":"acme/big-1","provider":{"acme":{"options":{"apiKey":{"secret":"acme_key"}},"models":{"big-1":{}}}}}`
	ocSet      = `{"version":2,"body":` + ocBodyJSON + `}`
)

func TestTheOpenCodeTemplateReachesOnlyTheProfilesSocketWithACanonicalBody(t *testing.T) {
	rig := newPfGate(t, true)
	w := serve(rig.g, wreq("/profiles/work-1/opencode", ` {"body": {"provider":{"acme":{"models":{"big-1":{}},"options":{"apiKey":{"secret":"acme_key"}}}},"model":"acme/big-1"}, "version": 2}`))
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
	if rig.others() != 0 || rig.prof.count() != 1 || rig.prof.calls[0].URL.Path != "/profiles/work-1/opencode" {
		t.Fatalf("calls: other %d profiles %d", rig.others(), rig.prof.count())
	}
	if rig.prof.bodies[0] != ocSet {
		t.Errorf("forwarded body %s", rig.prof.bodies[0])
	}
	if w = serve(rig.g, wreq("/profiles/work-1/opencode", `{"version":3,"body":null}`)); w.Code != 200 || rig.prof.bodies[1] != `{"version":3,"body":null}` {
		t.Errorf("clear: %d %q", w.Code, rig.prof.bodies)
	}
}

func TestTheOpenCodeTemplateRefusesBeforeAnySocket(t *testing.T) {
	big := `{"version":2,"body":{"agent":{"a":{"description":"d","prompt":"` + strings.Repeat("a", 21<<10) + `"}}}}`
	cases := []struct {
		name   string
		r      *http.Request
		status int
	}{
		{"no custom header", wreq("/profiles/default/opencode", ocSet, without("X-Cirak-Console-Action")), 403},
		{"foreign origin", wreq("/profiles/default/opencode", ocSet, with("Origin", "https://evil.example")), 403},
		{"cross-site fetch metadata", wreq("/profiles/default/opencode", ocSet, with("Sec-Fetch-Site", "cross-site")), 403},
		{"no secret header", wreq("/profiles/default/opencode", ocSet, without(HeaderGate)), 403},
		{"no identity", wreq("/profiles/default/opencode", ocSet, without(HeaderUser)), 403},
		{"form content type", wreq("/profiles/default/opencode", ocSet, with("Content-Type", "application/x-www-form-urlencoded")), 415},
		{"query", wreq("/profiles/default/opencode?x=1", ocSet), 400},
		{"oversize body", wreq("/profiles/default/opencode", big), 413},
		{"widening key", wreq("/profiles/default/opencode", `{"version":2,"body":{"permission":{"bash":"allow"}}}`), 400},
		{"mcp key", wreq("/profiles/default/opencode", `{"version":2,"body":{"mcp":{"x":{}}}}`), 400},
		{"agent tools", wreq("/profiles/default/opencode", `{"version":2,"body":{"agent":{"a":{"description":"d","tools":{"bash":true}}}}}`), 400},
		{"literal key", wreq("/profiles/default/opencode", `{"version":2,"body":{"provider":{"acme":{"options":{"apiKey":"`+ocCanary+`"},"models":{"m":{}}}}}}`), 400},
		{"unknown envelope key", wreq("/profiles/default/opencode", `{"version":2,"body":null,"x":1}`), 400},
		{"duplicate key", wreq("/profiles/default/opencode", `{"version":2,"version":3,"body":null}`), 400},
		{"empty body", wreq("/profiles/default/opencode", ``), 400},
		{"upper-case profile", wreq("/profiles/Default/opencode", ocSet), 404},
		{"trailing slash", wreq("/profiles/default/opencode/", ocSet), 404},
		{"deeper path", wreq("/profiles/default/opencode/x", ocSet), 404},
		{"percent escape", wreq("/profiles/default/openc%6fde", ocSet), 404},
		{"PUT", func() *http.Request { r := wreq("/profiles/default/opencode", ocSet); r.Method = "PUT"; return r }(), 405},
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
		if strings.Contains(fmt.Sprintf("%+v %s %+v", rig.audit, w.Body.String(), rig.acc), "CANARY") {
			t.Errorf("%s: the literal is in a record", c.name)
		}
	}
}

func TestTheOtherProfileRoutesKeepTheirFourKiBBound(t *testing.T) {
	rig := newPfGate(t, true)
	big := `{"version":2,"description":"` + strings.Repeat("a", 5000) + `","model":"","git_name":"","git_email":""}`
	if w := serve(rig.g, wreq("/profiles/default", big)); w.Code != 413 {
		t.Errorf("fields over 4 KiB: %d", w.Code)
	}
	if w := serve(rig.g, wreq("/profiles/default/secrets/k", `{"action":"set","value":"`+strings.Repeat("a", 5000)+`"}`)); w.Code != 413 {
		t.Errorf("secret over 4 KiB: %d", w.Code)
	}
	// and the opencode route takes a body past 4 KiB (the schema allows up to 16 KiB)
	body := `{"version":2,"body":{"agent":{"a":{"description":"d","prompt":"` + strings.Repeat("a", 4000) + `"},"b":{"description":"d","prompt":"` + strings.Repeat("b", 1500) + `"}}}}`
	if w := serve(rig.g, wreq("/profiles/default/opencode", body)); w.Code != 200 {
		t.Errorf("opencode body over 4 KiB: %d %s", w.Code, w.Body.String())
	}
}

func TestTheOpenCodeAuditNamesTheProfileAndTheActionOnly(t *testing.T) {
	rig := newPfGate(t, true)
	serve(rig.g, wreq("/profiles/work/opencode", ocSet))
	serve(rig.g, wreq("/profiles/work/opencode", `{"version":3,"body":null}`))
	want := []ProjectAudit{
		{Event: "profile_opencode", Route: tmplProfileOpenCode, Profile: "work", Action: "opencode", Operator: testUser, Outcome: "accepted"},
		{Event: "profile_opencode", Route: tmplProfileOpenCode, Profile: "work", Action: "opencode_clear", Operator: testUser, Outcome: "accepted"},
	}
	if len(rig.audit) != 2 || rig.audit[0] != want[0] || rig.audit[1] != want[1] {
		t.Fatalf("audit %+v", rig.audit)
	}
	for _, a := range rig.acc {
		if a.Route != tmplProfileOpenCode || strings.Contains(a.Route+a.Reason, "acme") {
			t.Errorf("journal %+v", a)
		}
	}
}

func TestWithoutAProfilesSocketTheOpenCodeTemplateDoesNotExist(t *testing.T) {
	rig := newPfGate(t, false)
	w := serve(rig.g, wreq("/profiles/default/opencode", ocSet))
	if (w.Code != 405 && w.Code != 404) || rig.others() != 0 {
		t.Errorf("%d, other %d", w.Code, rig.others())
	}
	rig2 := newPfGate(t, true)
	serve(rig2.g, wreq("/projects", regJSON))
	if rig2.prof.count() != 0 {
		t.Error("another template reached the profiles socket")
	}
}

// the docs say what the code does: the seventh template, its bound and its audit event
func TestTheAmendmentOfTheOpenCodeTemplateIsInTheADR(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-031-remote-operator-console.md")
	for _, want := range []string{"ADR-038 A2 HP4, task #1511", "/profiles/{name}/opencode", "20 KiB", "profile_opencode", "TestOnlySevenPostTemplatesExist", "DESIGN-QUESTION 1"} {
		if !strings.Contains(adr, want) {
			t.Errorf("ADR-031 lacks %q", want)
		}
	}
	if !strings.Contains(readDoc(t, "docs/internal/CONSOLE.md"), "/profiles/{name}/opencode") {
		t.Error("CONSOLE.md lacks the route")
	}
}
