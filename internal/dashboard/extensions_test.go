package dashboard

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

type fakeExt struct {
	model ExtensionsModel
	err   error
	asked []string
}

func (f *fakeExt) Extensions(_ context.Context, w string) (ExtensionsModel, error) {
	f.asked = append(f.asked, w)
	m := f.model
	m.Worker = w
	return m, f.err
}

const goodDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func approvableModel() ExtensionsModel {
	return ExtensionsModel{Account: true, Seen: true, Approvable: true, Digest: goodDigest, New: 2, Removed: 1, Rows: []ExtensionsRow{
		{Kind: "plugin", Name: "keep", State: "approved"}, {Kind: "plugin", Name: "fresh", State: "new"}, {Kind: "plugin", Name: "old", State: "removed"},
		{Kind: "mcp", Name: "claude.ai Slack", State: "new"}, {Kind: "mcp", Name: "claude.ai Indeed", State: "denied"},
	}}
}

func extPage(t *testing.T, src ExtensionsSource, target, operator string) *httptest.ResponseRecorder {
	t.Helper()
	h := NewHandlerOptions(NullSource{}, nil, Options{Extensions: src, Label: "test box"})
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if operator != "" {
		req.Header.Set(operatorHeader, operator)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// The interface the page reads through has exactly one method and it reads.
func TestExtensionsSourceMethodSetIsOneRead(t *testing.T) {
	typ := reflect.TypeOf((*ExtensionsSource)(nil)).Elem()
	if typ.NumMethod() != 1 || typ.Method(0).Name != "Extensions" {
		t.Fatalf("method set: %d methods", typ.NumMethod())
	}
	// Source (ADR-023 T11) is unchanged: nothing of the extension page was added to it.
	for i := 0; i < reflect.TypeOf((*Source)(nil)).Elem().NumMethod(); i++ {
		if strings.Contains(reflect.TypeOf((*Source)(nil)).Elem().Method(i).Name, "Extension") {
			t.Error("Source gained an extension method")
		}
	}
}

func TestExtensionsPageGolden(t *testing.T) {
	rec := extPage(t, &fakeExt{model: approvableModel()}, "/workers/w1/extensions", "nevzat")
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	got := rec.Body.String()
	const golden = "testdata/extensions_approvable.golden.html"
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		_ = os.MkdirAll("testdata", 0o755)
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("the approvable page differs from %s (UPDATE_GOLDEN=1 rewrites it):\n%s", golden, got)
	}
}

func TestExtensionsPageStates(t *testing.T) {
	cases := []struct {
		name  string
		model ExtensionsModel
		err   error
		code  int
		has   []string
		not   []string
	}{
		{"approvable", approvableModel(), nil, 200,
			[]string{`id="ext-approve"`, `data-worker="w1"`, `data-digest="` + goodDigest + `"`, `<script src="/dashboard-extensions.js"></script>`, "2 new, 1 removed", `data-state="denied"`, "claude.ai Indeed"}, nil},
		{"nothing observed", ExtensionsModel{Account: true}, nil, 200,
			[]string{"No refused start has been recorded", "Nothing to approve: no refused start"}, []string{"ext-approve", "dashboard-extensions.js"}},
		{"opt-in off", ExtensionsModel{Seen: true, Rows: []ExtensionsRow{{Kind: "mcp", Name: "x", State: "new"}}}, nil, 200,
			[]string{"are off for this worker", "harness.claude.worker_account_extensions is off"}, []string{"ext-approve", "dashboard-extensions.js"}},
		{"already equal", ExtensionsModel{Account: true, Seen: true, Rows: []ExtensionsRow{{Kind: "plugin", Name: "a", State: "approved"}}}, nil, 200,
			[]string{"the approved set already matches"}, []string{"ext-approve"}},
		{"only denied is new", ExtensionsModel{Account: true, Seen: true, Rows: []ExtensionsRow{{Kind: "mcp", Name: "claude.ai Indeed", State: "denied"}}}, nil, 200,
			[]string{`data-state="denied"`, "never be approved"}, []string{"ext-approve"}},
		{"source error", ExtensionsModel{}, errors.New("secret path /home/x/.config"), 503,
			[]string{"could not be read just now"}, []string{"ext-approve", "/home/x", "secret"}},
		{"digest not 64 hex", func() ExtensionsModel { m := approvableModel(); m.Digest = "xyz"; return m }(), nil, 200, nil, []string{"ext-approve", "dashboard-extensions.js", "xyz"}},
		{"digest upper case", func() ExtensionsModel { m := approvableModel(); m.Digest = strings.ToUpper(goodDigest); return m }(), nil, 200, nil, []string{"ext-approve"}},
		{"list cut short", func() ExtensionsModel {
			m := approvableModel()
			for len(m.Rows) <= maxExtensionRows {
				m.Rows = append(m.Rows, ExtensionsRow{Kind: "mcp", Name: "n", State: "approved"})
			}
			return m
		}(), nil, 200, nil, []string{"ext-approve"}},
	}
	for _, c := range cases {
		rec := extPage(t, &fakeExt{model: c.model, err: c.err}, "/workers/w1/extensions", "")
		body := rec.Body.String()
		if rec.Code != c.code {
			t.Errorf("%s: status %d, want %d", c.name, rec.Code, c.code)
		}
		for _, w := range c.has {
			if !strings.Contains(body, w) {
				t.Errorf("%s: page lacks %q", c.name, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(body, n) {
				t.Errorf("%s: page has %q", c.name, n)
			}
		}
	}
	// no source configured
	rec := extPage(t, nil, "/workers/w1/extensions", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "not enabled on this Bridge") || strings.Contains(rec.Body.String(), "ext-approve") {
		t.Errorf("no source: %d %s", rec.Code, rec.Body.String())
	}
}

func TestExtensionsPageEscapesEverythingAndDropsUnknownStates(t *testing.T) {
	m := approvableModel()
	m.Rows = []ExtensionsRow{
		{Kind: "mcp", Name: `<script>alert(1)</script>`, State: "new"},
		{Kind: `"><img src=x onerror=alert(1)>`, Name: `a" onmouseover="x`, State: "approved"},
		{Kind: "mcp", Name: "ghost", State: `new" onclick="x`},
	}
	rec := extPage(t, &fakeExt{model: m}, "/workers/w1/extensions", `<b>op</b>`)
	body := rec.Body.String()
	for _, bad := range []string{"<script>alert", "<img", "<b>op", `onmouseover="x`, "ghost", `onclick="x`} {
		if strings.Contains(body, bad) {
			t.Errorf("unescaped or kept: %q", bad)
		}
	}
	if !strings.Contains(body, "&lt;script&gt;alert(1)&lt;/script&gt;") { // the operator is no longer in the header: it is a row of Settings (live_fit_test.go pins it escaped)
		t.Errorf("hostile names are not shown as inert text: %s", body)
	}
	if foreign := foreignScripts(body); len(foreign) != 0 {
		t.Errorf("foreign scripts: %v", foreign)
	}
	for _, a := range htmlAttrs(body) {
		if strings.HasPrefix(a.name, "on") || runsScript(a.value) {
			t.Errorf("attribute %s=%q", a.name, a.value)
		}
	}
}

// Clickjacking (ADR-040 3.1): the approve page is never framed.
func TestExtensionsPageCannotBeFramedOrCached(t *testing.T) {
	rec := extPage(t, &fakeExt{model: approvableModel()}, "/workers/w1/extensions", "")
	h := rec.Header()
	if h.Get("X-Frame-Options") != "DENY" || !strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors 'none'") || !strings.Contains(h.Get("Content-Security-Policy"), "form-action 'none'") ||
		h.Get("Cache-Control") != "no-store" || h.Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers: %v", h)
	}
	if !strings.HasPrefix(h.Get("Content-Type"), "text/html") {
		t.Errorf("content type %q", h.Get("Content-Type"))
	}
}

func TestExtensionsRouteMatchesOnlyThePageAndOnlyGet(t *testing.T) {
	src := &fakeExt{model: approvableModel()}
	for _, p := range []string{"/workers/", "/workers/w1", "/workers/w1/", "/workers/w1/extensions/", "/workers/w1/extensions/approve", "/workers/W1/extensions", "/workers/toolong99/extensions",
		"/workers//extensions", "/workers/w1/extension", "/workers/w1/extensions/x", "/workers/a.b/extensions", "/workers/../extensions"} {
		if rec := extPage(t, src, p, ""); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d", p, rec.Code)
		}
	}
	if len(src.asked) != 0 {
		t.Errorf("the source was asked for %v on a path that is not the page", src.asked)
	}
	h := NewHandlerOptions(NullSource{}, nil, Options{Extensions: src})
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions} {
		for _, p := range []string{"/workers/w1/extensions", "/workers/w1/extensions/approve"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(m, p, strings.NewReader(`{"digest":"`+goodDigest+`"}`)))
			if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
				t.Errorf("%s %s = %d allow=%q", m, p, rec.Code, rec.Header().Get("Allow"))
			}
		}
	}
	if len(src.asked) != 0 {
		t.Errorf("a write method reached the source: %v", src.asked)
	}
	if rec := extPage(t, src, "/workers/w1/extensions", ""); len(src.asked) != 1 || src.asked[0] != "w1" || rec.Code != 200 {
		t.Errorf("asked %v", src.asked)
	}
}

// The script is the one dashboard script that writes: pinned to one POST of one path with the gate's custom header, a digest and a worker name of a
// closed shape, no other request, no markup from data.
func TestExtensionsScriptIsOnePinnedPost(t *testing.T) {
	raw, err := os.ReadFile("assets/" + scriptExtensions)
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	if n := strings.Count(js, "fetch("); n != 1 {
		t.Errorf("%d fetch calls", n)
	}
	for _, want := range []string{"method: 'POST'", "'X-Cirak-Console-Action': '1'", "'Content-Type': 'application/json'", "'/workers/' + worker + '/extensions/approve'",
		"/^[a-z0-9]{1,8}$/.test(worker)", "/^[0-9a-f]{64}$/.test(digest)", "credentials: 'same-origin'", "redirect: 'error'", "{ digest: digest }", "JSON.stringify(body)", "send('/workers/add', body,", "/^[a-z0-9]{1,8}$/.test(name)"} {
		if !strings.Contains(js, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	for _, bad := range []string{"'PUT'", "'PATCH'", "'DELETE'", "innerHTML", "document.write", "eval(", "localStorage", "http:", "https:", "location.href", "location.assign", "window.open",
		"sendBeacon", "WebSocket", "EventSource", "XMLHttpRequest", "importScripts"} {
		if strings.Contains(js, bad) {
			t.Errorf("the script contains %q", bad)
		}
	}
	if m := regexp.MustCompile("['\"`]//").FindString(js); m != "" {
		t.Errorf("the script holds a protocol-relative URL literal: %q", m)
	}
	if m := regexp.MustCompile(`method:\s*'(\w+)'`).FindAllStringSubmatch(js, -1); len(m) != 1 || m[0][1] != "POST" {
		t.Errorf("methods: %v", m)
	}
	// no other script may POST but the profile forms' (pinned in profiles_form_test.go)
	for _, name := range allScripts {
		if name == scriptExtensions || name == scriptProfiles || name == scriptConnections || name == scriptWorkspaces || name == scriptProjects || name == scriptWsActions || name == scriptPublish || name == scriptSignin || name == scriptAgents || name == scriptMerge || name == scriptArchived || name == scriptRemove || name == scriptPublishKey || name == scriptWorkLimits { // the workspace page's script POSTs clear-cache only (workspaces_script_test.go)
			continue
		}
		o, _ := os.ReadFile("assets/" + name)
		if regexp.MustCompile(`POST`).Match(o) {
			t.Errorf("%s mentions POST", name)
		}
	}
	// and no other page loads it
	for target, body := range goldenPages(t) {
		if strings.Contains(body, scriptExtensions) {
			t.Errorf("%s loads the extension script", target)
		}
	}
}

// ADR-040 3.1 "Same-user reach": a deployment where the Bridge refuses console approval shows the request and the reason and offers no approve control, whatever
// the model says about the digest or Approvable.
func TestExtensionsPageOffersNoApproveWhenTheBridgeBlocksIt(t *testing.T) {
	for word, sentence := range map[string]string{
		"same_user":     "runs as the same user",
		"owner_unknown": "could not be determined",
	} {
		m := approvableModel()
		m.Blocked = word
		rec := extPage(t, &fakeExt{model: m}, "/workers/w1/extensions", "")
		body := rec.Body.String()
		if rec.Code != 200 {
			t.Fatalf("%s: %d", word, rec.Code)
		}
		for _, bad := range []string{"ext-approve", "dashboard-extensions.js", "data-digest", goodDigest} {
			if strings.Contains(body, bad) {
				t.Errorf("%s: the page has %q", word, bad)
			}
		}
		for _, want := range []string{sentence, "cirak claude extensions approve w1", `data-state="new"`, "claude.ai Slack"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: the page lacks %q", word, want)
			}
		}
	}
	// an unknown word is treated as blocked too (fail closed), with the generic sentence
	m := approvableModel()
	m.Blocked = "<b>x</b>"
	body := extPage(t, &fakeExt{model: m}, "/workers/w1/extensions", "").Body.String()
	if strings.Contains(body, "ext-approve") || strings.Contains(body, "<b>x</b>") {
		t.Errorf("unknown blocked word: %s", body)
	}
	if !strings.Contains(body, "could not be determined") || !strings.Contains(body, "cirak claude extensions approve w1") {
		t.Errorf("an unknown blocked word gives no reason or no host path: %s", body)
	}
}

// The model's own Approvable flag decides, apart from the digest: a good digest with Approvable false offers nothing.
func TestExtensionsPageApprovableFlagIsNotImpliedByTheDigest(t *testing.T) {
	m := approvableModel()
	m.Approvable = false
	if body := extPage(t, &fakeExt{model: m}, "/workers/w1/extensions", "").Body.String(); strings.Contains(body, "ext-approve") || strings.Contains(body, goodDigest) {
		t.Errorf("a good digest with Approvable false offers the control: %s", body)
	}
}

// Live S4 (rc.14): the builtin plugins are a row state of their own: shown as builtin, with a text label, never as new.
func TestExtensionsPageShowsBuiltinRowsAsBuiltin(t *testing.T) {
	m := approvableModel()
	m.Rows = append(m.Rows, ExtensionsRow{Kind: "plugin", Name: "cc-plugin-privacy", State: "builtin"})
	rec := extPage(t, &fakeExt{model: m}, "/workers/w1/extensions", "")
	body := rec.Body.String()
	if !strings.Contains(body, `<tr data-state="builtin"><td>plugin</td><td><code>cc-plugin-privacy</code></td><td><span class="chip chip--outline">builtin</span></td></tr>`) {
		t.Errorf("the builtin row is missing or drawn as another state:\n%s", body)
	}
	if !strings.Contains(body, "A builtin plugin needs no approval") {
		t.Errorf("the page does not say what builtin means:\n%s", body)
	}
}
