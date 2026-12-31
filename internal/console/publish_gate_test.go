package console

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// PUB-3 (ADR-022 A3 section 14, ADR-031 amendment): the three publishing templates have every check of the S5 write surface, bodies of their own, and only the projects socket. The token's value
// is in no audit line and no answer.

const (
	pubTok    = "github_pat_11AAAAAAA0abcdefghijklmnopqrstuvwxyzABCDEF"
	pubTokenB = `{"action":"set","value":"` + pubTok + `","expires":"2027-02-01"}`
	pubSwitch = `{"on":true,"one_repository":true,"main_ruleset":true}`
	pubProjB  = `{"on":true,"public_ok":true}`
	pubForget = `{"workspace":"main","agent":"a1"}`
	pubMerge  = `{"request":"0123456789abcdef0123456789abcdef","action":"merge"}`
	pubKeyOwn = `{"action":"own"}`
)

func TestThePublishingTemplatesRefuseWithoutTheSocketBeingCalled(t *testing.T) {
	type tc struct {
		name   string
		r      *http.Request
		status int
		reason string
	}
	var cases []tc
	for _, p := range []struct{ path, body string }{{"/publish/token", pubTokenB}, {"/clone-key", pubTokenB}, {"/publish/switch", pubSwitch}, {"/projects/shyntr/publish", pubProjB}, {"/projects/shyntr/publish/forget", pubForget}, {"/projects/shyntr/publish/merge", pubMerge}, {"/projects/shyntr/publish/key", pubKeyOwn}, {"/projects/shyntr/publish/key", pubTokenB}} {
		cases = append(cases,
			tc{p.path + ": no custom header", wreq(p.path, p.body, without("X-Cirak-Console-Action")), 403, "csrf"},
			tc{p.path + ": another origin", wreq(p.path, p.body, with("Origin", "https://evil.test")), 403, "origin"},
			tc{p.path + ": cross-site", wreq(p.path, p.body, with("Sec-Fetch-Site", "cross-site")), 403, "csrf"},
			tc{p.path + ": a query", wreq(p.path+"?x=1", p.body), 400, "query"},
			tc{p.path + ": another content type", wreq(p.path, p.body, with("Content-Type", "text/plain")), 415, "content_type"},
			tc{p.path + ": an extra field", wreq(p.path, strings.Replace(p.body, "}", `,"x":1}`, 1)), 400, "json"},
			tc{p.path + ": not an object", wreq(p.path, `[]`), 400, "json"},
			tc{p.path + ": empty", wreq(p.path, ``), 400, "json"},
			tc{p.path + ": PATCH", wreq(p.path, p.body, func(r *http.Request) { r.Method = "PATCH" }), 405, "method"},
			tc{p.path + ": a trailing slash", wreq(p.path+"/", p.body), 404, "path"},
		)
	}
	cases = append(cases,
		tc{"token: an unknown action", wreq("/publish/token", `{"action":"replace"}`), 400, "json"},
		tc{"token: clear with a value", wreq("/publish/token", `{"action":"clear","value":"`+pubTok+`"}`), 400, "json"},
		tc{"token: set without an expiry", wreq("/publish/token", `{"action":"set","value":"`+pubTok+`"}`), 400, "json"},
		tc{"token: a bad date", wreq("/publish/token", `{"action":"set","value":"`+pubTok+`","expires":"1 Feb"}`), 400, "json"},
		tc{"token: a value with a space", wreq("/publish/token", `{"action":"set","value":"github_pat_ x","expires":"2027-02-01"}`), 400, "json"},
		tc{"token: a duplicate key", wreq("/publish/token", `{"action":"set","action":"clear"}`), 400, "json"},
		tc{"switch: no on", wreq("/publish/switch", `{"one_repository":true}`), 400, "json"},
		tc{"switch: on as a string", wreq("/publish/switch", `{"on":"true"}`), 400, "json"},
		tc{"switch: a statement with off", wreq("/publish/switch", `{"on":false,"main_ruleset":true}`), 400, "json"},
		tc{"switch: a statement that is not a boolean", wreq("/publish/switch", `{"on":true,"one_repository":1}`), 400, "json"},
		tc{"project: no on", wreq("/projects/shyntr/publish", `{"public_ok":true}`), 400, "json"},
		tc{"project: public yes with off", wreq("/projects/shyntr/publish", `{"on":false,"public_ok":true}`), 400, "json"},
		tc{"project: a bad name", wreq("/projects/SHYNTR/publish", pubProjB), 404, "path"},
		tc{"project: an extra segment", wreq("/projects/shyntr/publish/x/y", pubProjB), 404, "path"},
		tc{"forget: no agent", wreq("/projects/shyntr/publish/forget", `{"workspace":"main"}`), 400, "json"},
		tc{"forget: a path as a name", wreq("/projects/shyntr/publish/forget", `{"workspace":"../x","agent":"a1"}`), 400, "json"},
		tc{"forget: a bad project name", wreq("/projects/SHYNTR/publish/forget", pubForget), 404, "path"},
		tc{"forget: an extra segment", wreq("/projects/shyntr/publish/forget/x/y", pubForget), 404, "path"},
		tc{"key: an unknown action", wreq("/projects/shyntr/publish/key", `{"action":"both"}`), 400, "json"},
		tc{"key: own with a value", wreq("/projects/shyntr/publish/key", `{"action":"own","value":"`+pubTok+`"}`), 400, "json"},
		tc{"key: set without an expiry", wreq("/projects/shyntr/publish/key", `{"action":"set","value":"`+pubTok+`"}`), 400, "json"},
		tc{"key: a bad project name", wreq("/projects/SHYNTR/publish/key", pubKeyOwn), 404, "path"},
		tc{"key: an extra segment", wreq("/projects/shyntr/publish/key/x/y", pubKeyOwn), 404, "path"},
		tc{"merge: an extra segment", wreq("/projects/shyntr/publish/merge/x/y", pubMerge), 404, "path"},
		tc{"merge: a bad project name", wreq("/projects/SHYNTR/publish/merge", pubMerge), 404, "path"},
		tc{"merge: an id of another shape", wreq("/projects/shyntr/publish/merge", `{"request":"abc","action":"merge"}`), 400, "json"},
		tc{"merge: an action of nobody's", wreq("/projects/shyntr/publish/merge", `{"request":"0123456789abcdef0123456789abcdef","action":"force"}`), 400, "json"},
		tc{"merge: no action", wreq("/projects/shyntr/publish/merge", `{"request":"0123456789abcdef0123456789abcdef"}`), 400, "json"},
		tc{"project: allow is decoded, a method alone is not", wreq("/projects/shyntr/publish", `{"on":true,"method":"squash"}`), 400, "json"},
	)
	for _, c := range cases {
		rig := newWriteGate(t, true)
		if w := serve(rig.g, c.r); w.Code != c.status {
			t.Errorf("%s: %d, want %d (%q)", c.name, w.Code, c.status, w.Body.String())
		}
		if rig.proj.count() != 0 || rig.dash.count() != 0 {
			t.Errorf("%s: a refused request reached a socket", c.name)
		}
		for _, a := range rig.audit {
			if a.Outcome != "refused" || a.Reason != c.reason {
				t.Errorf("%s: audit %+v", c.name, a)
			}
		}
	}
}

func TestThePublishingPathsAreNotReadsAndWithoutASocketTheyDoNotExist(t *testing.T) {
	for _, p := range []string{"/publish/token", "/publish/switch", "/projects/shyntr/publish", "/projects/shyntr/publish/forget", "/projects/shyntr/publish/merge", "/projects/shyntr/publish/key"} {
		rig := newWriteGate(t, true)
		if w := serve(rig.g, req("GET", p)); w.Code == 200 || rig.proj.count() != 0 {
			t.Errorf("GET %s: %d", p, w.Code)
		}
		off := newWriteGate(t, false)
		if w := serve(off.g, wreq(p, map[string]string{"/publish/token": pubTokenB, "/publish/switch": pubSwitch, "/projects/shyntr/publish": pubProjB, "/projects/shyntr/publish/forget": pubForget, "/projects/shyntr/publish/key": pubKeyOwn, "/projects/shyntr/publish/merge": pubMerge}[p])); w.Code != 405 && w.Code != 404 || off.proj.count() != 0 {
			t.Errorf("no socket %s: %d", p, w.Code)
		}
	}
}

func TestAnAdmittedPublishingRequestReachesTheProjectsSocketOnlyAndTheValueIsInNoRecord(t *testing.T) {
	for _, c := range []struct {
		path, body, wantPath, action string
	}{
		{"/publish/token", pubTokenB, "/publish/token", "set"},
		{"/publish/token", `{"action":"clear"}`, "/publish/token", "clear"},
		{"/clone-key", pubTokenB, "/clone-key", "set"}, // CLONE-KEY: the key for reading private projects
		{"/clone-key", `{"action":"clear"}`, "/clone-key", "clear"},
		{"/publish/switch", pubSwitch, "/publish/switch", "on"},
		{"/publish/switch", `{"on":false}`, "/publish/switch", "off"},
		{"/projects/shyntr/publish", pubProjB, "/projects/shyntr/publish", "on"},
		{"/projects/shyntr/publish", `{"on":false}`, "/projects/shyntr/publish", "off"},
		{"/projects/shyntr/publish/forget", pubForget, "/projects/shyntr/publish/forget", "forget"},
		{"/projects/shyntr/publish/merge", pubMerge, "/projects/shyntr/publish/merge", "merge"},
		{"/projects/shyntr/publish/key", pubKeyOwn, "/projects/shyntr/publish/key", "own"}, // PROJECT-KEY: a project's own key
		{"/projects/shyntr/publish/key", `{"action":"common"}`, "/projects/shyntr/publish/key", "common"},
		{"/projects/shyntr/publish/key", pubTokenB, "/projects/shyntr/publish/key", "set"},
		{"/projects/shyntr/publish/key", `{"action":"clear"}`, "/projects/shyntr/publish/key", "clear"},
		{"/projects/shyntr/publish", `{"on":true,"merge":"ask","method":"squash"}`, "/projects/shyntr/publish", "on"},
	} {
		rig := newWriteGate(t, true)
		// a hostile or careless socket that echoes the value, and a field of its own, back
		rig.proj.body = `{"token":"` + pubTok + `","path":"/etc/shadow","reason":"ok"}`
		w := serve(rig.g, wreq(c.path, c.body))
		if w.Code != 200 || rig.proj.count() != 1 || rig.dash.count() != 0 {
			t.Fatalf("%s %s: %d (projects %d, dashboard %d)", c.path, c.body, w.Code, rig.proj.count(), rig.dash.count())
		}
		if got := rig.proj.calls[0]; got.URL.Path != c.wantPath || got.Method != "POST" || got.Header.Get("X-Cirak-Operator") != testUser {
			t.Errorf("%s: the upstream request is %s %s operator %q", c.path, got.Method, got.URL.Path, got.Header.Get("X-Cirak-Operator"))
		}
		var back map[string]any
		if err := json.Unmarshal([]byte(rig.proj.bodies[0]), &back); err != nil {
			t.Fatalf("%s: the upstream body is not JSON: %v", c.path, err)
		}
		if strings.Contains(w.Body.String(), pubTok) || strings.Contains(w.Body.String(), "shadow") {
			t.Errorf("%s: the socket's answer reached the browser: %q", c.path, w.Body.String())
		}
		if len(rig.audit) != 1 || rig.audit[0].Action != c.action || rig.audit[0].Outcome != "accepted" || rig.audit[0].Operator != testUser {
			t.Fatalf("%s: audit %+v", c.path, rig.audit)
		}
		if strings.Contains(fmt.Sprintf("%+v", rig.audit), pubTok) || strings.Contains(fmt.Sprintf("%+v", rig.acc), pubTok) {
			t.Errorf("%s: the token is in an audit record", c.path)
		}
	}
}

func TestAPublishingRefusalOfTheSocketKeepsOnlyItsClosedWords(t *testing.T) {
	rig := newWriteGate(t, true)
	rig.proj.status, rig.proj.body = 400, `{"error_code":"INVALID_INPUT","reason":"same_user_unstated","detail":"`+pubTok+`"}`
	w := serve(rig.g, wreq("/publish/switch", pubSwitch))
	if w.Code != 400 || !strings.Contains(w.Body.String(), "same_user_unstated") || strings.Contains(w.Body.String(), "detail") || strings.Contains(w.Body.String(), pubTok) {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
	if len(rig.audit) != 1 || rig.audit[0].Reason != "same_user_unstated" || rig.audit[0].Event != "publish_switch" || rig.audit[0].Code != "INVALID_INPUT" {
		t.Errorf("audit %+v", rig.audit)
	}
}

// The upstream body is the canonical re-encoding: the fields the decoder knows, in a fixed order; what the browser sent beyond them cannot arrive (it is refused above), and the token's value is
// forwarded exactly once, in the one body that has it.
func TestOnlyTheTokenBodyCarriesTheValueUpstream(t *testing.T) {
	for _, c := range []struct{ path, body string }{{"/publish/switch", pubSwitch}, {"/projects/shyntr/publish", pubProjB}} {
		rig := newWriteGate(t, true)
		serve(rig.g, wreq(c.path, c.body))
		if rig.proj.count() != 1 || strings.Contains(rig.proj.bodies[0], "github_pat") {
			t.Errorf("%s: %v", c.path, rig.proj.bodies)
		}
	}
	for _, p := range []string{"/publish/token", "/clone-key"} {
		rig := newWriteGate(t, true)
		serve(rig.g, wreq(p, pubTokenB))
		if rig.proj.count() != 1 || strings.Count(rig.proj.bodies[0], pubTok) != 1 {
			t.Errorf("%s token body: %v", p, rig.proj.bodies)
		}
	}
}

// The amendment of ADR-031 and the as-built section of ADR-022 A3 are part of the same PR: the words that bound the three templates.
func TestADR031AndTheRecordNameTheThreePublishingTemplates(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-031-remote-operator-console.md")
	i := strings.Index(adr, "**Amendment (ADR-022 A3, PUB-3, task #2169).**")
	if i < 0 {
		t.Fatal("ADR-031 lacks the PUB-3 amendment")
	}
	am := adr[i:]
	if j := strings.Index(am, "\n\n"); j >= 0 {
		am = am[:j]
	}
	for _, want := range []string{"four more", "sixteenth to nineteenth", "`console.projects_socket`", "`/publish/token`", "`/publish/switch`", "`/projects/{name}/publish`", "`/projects/{name}/publish/forget`", "write-only", "never a new socket", "is **not** a profile secret", "no audit line, no journal line and no answer", "rebuilds the answer", "`publish_token`", "`publish_switch`", "`project_publish`", "`FORBIDDEN publish_disabled`", "`one_repository`", "`main_ruleset`", "`public_ok`"} {
		if !strings.Contains(am, want) {
			t.Errorf("the amendment lacks %q", want)
		}
	}
	rec := readDoc(t, "docs/adr/ADR-022-A3-publishing-an-agents-branch.md")
	k := strings.Index(rec, "## 14. As built: PUB-3 part 1")
	if k < 0 {
		t.Fatal("the record lacks section 14")
	}
	sec := rec[k:]
	for _, want := range []string{"D155", "D156", "same_user_unstated", "classic_token", "bad_expiry", "publish_project_off", "publish_off", "publish_public_repository", "never a value", "cannot verify", "fine-grained", "PUB-2's GitHub client is not built", "nothing is enforced at the expiry"} {
		if !strings.Contains(sec, want) {
			t.Errorf("section 14 lacks %q", want)
		}
	}
	// DQ-PUB-9 is decided, not open, and PUB-5 no longer has to come first
	if strings.Contains(rec, "DQ-PUB-9 (OPEN") || strings.Contains(rec, "is open for the maintainer") || strings.Contains(rec, "PUB-5 comes **before**") {
		t.Error("the record still calls DQ-PUB-9 open")
	}
	for _, want := range []string{"**Decided by D155 (planner) and D156", "option 2 now, option 3 later", "PUB-5 no longer has to come before the first publish", "an agent that reads the token can write the other, unprotected branches of that one repository"} {
		if !strings.Contains(rec, want) {
			t.Errorf("the record lacks %q", want)
		}
	}
}
