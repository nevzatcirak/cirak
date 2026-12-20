package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/adapters/claudecode"
	"github.com/nevzatcirak/cirak/internal/claudewire"
	"github.com/nevzatcirak/cirak/internal/console"
	"github.com/nevzatcirak/cirak/internal/dashboard"
)

// D85 item 4: the Bridge's extensions socket and the dashboard source over one real store. A fake tree only: no host path, no provider file.

type extTestRig struct {
	svc   *extensionsService
	audit []extensionsAudit
}

func newExtRig(t *testing.T, account bool) *extTestRig {
	t.Helper()
	rig := &extTestRig{}
	rig.svc = &extensionsService{
		store:   claudewire.ExtensionStore{Dir: filepath.Join(t.TempDir(), "claude-worker-extensions"), UID: os.Geteuid()},
		account: account, deny: []string{"Indeed"}, audit: func(a extensionsAudit) { rig.audit = append(rig.audit, a) },
		userGate: func() (string, string) { return "", "" },
	}
	return rig
}

func (r *extTestRig) seed(t *testing.T, approved, observed *claudecode.ExtensionSet) {
	t.Helper()
	if approved != nil {
		if err := r.svc.store.Save("w1", false, *approved); err != nil {
			t.Fatal(err)
		}
	}
	if observed != nil {
		if err := r.svc.store.Save("w1", true, *observed); err != nil {
			t.Fatal(err)
		}
	}
}

func extSet(p, m []string) *claudecode.ExtensionSet {
	return &claudecode.ExtensionSet{Version: 1, Plugins: p, MCP: m}
}

func (r *extTestRig) digest(t *testing.T) string {
	t.Helper()
	m, err := r.svc.Extensions(context.Background(), "w1")
	if err != nil {
		t.Fatal(err)
	}
	return m.Digest
}

func extPost(h http.Handler, path, body string, mods ...func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Cirak-Operator", "nevzatcirak")
	for _, m := range mods {
		m(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func approvedNames(t *testing.T, r *extTestRig) string {
	t.Helper()
	a, _, err := r.svc.store.Load("w1", false)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(a.Plugins, ",") + "|" + strings.Join(a.MCP, ",")
}

func TestExtensionsSocketApprovesExactlyTheShownNames(t *testing.T) {
	rig := newExtRig(t, true)
	rig.seed(t, extSet([]string{"old"}, nil), extSet([]string{"p"}, []string{"claude.ai Slack", "claude.ai Indeed", "CIRAK MCP"}))
	d := rig.digest(t)
	w := extPost(rig.svc, "/workers/w1/extensions/approve", `{"digest":"`+d+`"}`)
	if w.Code != 200 || w.Body.String() != `{"approved":true,"names":2}` || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %q %v", w.Code, w.Body.String(), w.Header())
	}
	if got := approvedNames(t, rig); got != "p|claude.ai Slack" {
		t.Errorf("approved after: %q", got)
	}
	if len(rig.audit) != 1 || rig.audit[0] != (extensionsAudit{Operator: "nevzatcirak", Worker: "w1", Outcome: "accepted", Names: 2}) {
		t.Errorf("audit %+v", rig.audit)
	}
	// the same request again: the files are now equal, the old digest is stale
	w = extPost(rig.svc, "/workers/w1/extensions/approve", `{"digest":"`+d+`"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), `"reason":"stale"`) {
		t.Errorf("replay: %d %q", w.Code, w.Body.String())
	}
}

func TestExtensionsSocketRefusalsWriteNothingAndAreAudited(t *testing.T) {
	good := func(d string) string { return `{"digest":"` + d + `"}` }
	type tc struct {
		name   string
		setup  func(*extTestRig)
		path   string
		body   func(*extTestRig) string
		mods   []func(*http.Request)
		status int
		reason string
	}
	seedNew := func(r *extTestRig) {}
	cases := []tc{
		{"stale digest", seedNew, "/workers/w1/extensions/approve", func(*extTestRig) string { return good(strings.Repeat("0", 64)) }, nil, 409, "stale"},
		{"observed changed after the page", func(r *extTestRig) {}, "/workers/w1/extensions/approve", nil, nil, 409, "stale"},
		{"no operator header", seedNew, "/workers/w1/extensions/approve", nil, []func(*http.Request){func(r *http.Request) { r.Header.Del("X-Cirak-Operator") }}, 403, "operator"},
		{"a bad operator", seedNew, "/workers/w1/extensions/approve", nil, []func(*http.Request){func(r *http.Request) { r.Header.Set("X-Cirak-Operator", "a b;c") }}, 403, "operator"},
		{"form content type", seedNew, "/workers/w1/extensions/approve", nil, []func(*http.Request){func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }}, 400, "content_type"},
		{"a query", seedNew, "/workers/w1/extensions/approve?x=1", nil, nil, 404, "path"},
		{"another worker name shape", seedNew, "/workers/W1/extensions/approve", nil, nil, 404, "path"},
		{"too long worker", seedNew, "/workers/abcdefghi/extensions/approve", nil, nil, 404, "path"},
		{"another template", seedNew, "/workers/w1/extensions", nil, nil, 404, "path"},
		{"the projects template", seedNew, "/projects", nil, nil, 404, "path"},
		{"a worker with nothing observed", seedNew, "/workers/w2/extensions/approve", nil, nil, 409, "no_observed_set"},
	}
	for _, c := range cases {
		rig := newExtRig(t, true)
		rig.seed(t, extSet([]string{"a"}, nil), extSet([]string{"a", "b"}, nil))
		c.setup(rig)
		body := good(rig.digest(t))
		if c.body != nil {
			body = c.body(rig)
		}
		if c.name == "observed changed after the page" {
			d := rig.digest(t)
			rig.seed(t, nil, extSet([]string{"a", "b", "c"}, nil))
			body = good(d)
		}
		w := extPost(rig.svc, c.path, body, c.mods...)
		if w.Code != c.status || !strings.Contains(w.Body.String(), `"reason":"`+c.reason+`"`) {
			t.Errorf("%s: %d %q", c.name, w.Code, w.Body.String())
		}
		if got := approvedNames(t, rig); got != "a|" {
			t.Errorf("%s: a refusal wrote: %q", c.name, got)
		}
		if len(rig.audit) != 1 || rig.audit[0].Outcome != "refused" || rig.audit[0].Reason != c.reason || rig.audit[0].Names != 0 {
			t.Errorf("%s: audit %+v", c.name, rig.audit)
		}
		if strings.Contains(w.Body.String(), "/tmp") || strings.Contains(w.Body.String(), "claude-worker-extensions") {
			t.Errorf("%s: the answer names a path: %q", c.name, w.Body.String())
		}
	}
}

func TestExtensionsSocketBodyAndMethodRefusals(t *testing.T) {
	rig := newExtRig(t, true)
	rig.seed(t, nil, extSet([]string{"a"}, nil))
	d := rig.digest(t)
	for name, body := range map[string]string{
		"unknown field": `{"digest":"` + d + `","x":1}`, "duplicate": `{"digest":"` + d + `","digest":"` + d + `"}`, "trailing": `{"digest":"` + d + `"}{}`, "array": `[]`, "null": `null`,
		"escaped duplicate": `{"digest":"` + d + `","dig\u0065st":"` + strings.Repeat("1", 64) + `"}`, "escaped key": `{"dig\u0065st":"` + d + `"}`, "escaped value": `{"digest":"\u0030` + d[1:] + `"}`,
		"empty": ``, "short": `{"digest":"abc"}`, "upper": `{"digest":"` + strings.ToUpper(d) + `"}`, "number": `{"digest":1}`, "names": `{"names":["a"]}`, "big": `{"digest":"` + d + `","pad":"` + strings.Repeat("x", 5000) + `"}`,
	} {
		w := extPost(rig.svc, "/workers/w1/extensions/approve", body)
		if w.Code != 400 {
			t.Errorf("%s: %d %q", name, w.Code, w.Body.String())
		}
	}
	// F3: a body that is valid but larger than the socket's own 4 KiB cap is refused by the cap, not decoded (the gate caps it first; this is the socket's own line)
	padded := `{"digest":"` + d + `"}` + strings.Repeat(" ", 5000)
	if w := extPost(rig.svc, "/workers/w1/extensions/approve", padded); w.Code != 400 || !strings.Contains(w.Body.String(), `"reason":"body"`) {
		t.Errorf("a padded body: %d %q", w.Code, w.Body.String())
	}
	if len(rig.audit) == 0 || rig.audit[len(rig.audit)-1].Reason != "body" {
		t.Errorf("the cap refusal is not audited as body: %+v", rig.audit)
	}
	for _, m := range []string{"GET", "HEAD", "PUT", "DELETE", "PATCH"} {
		r := httptest.NewRequest(m, "/workers/w1/extensions/approve", nil)
		r.Header.Set("X-Cirak-Operator", "nevzatcirak")
		w := httptest.NewRecorder()
		rig.svc.ServeHTTP(w, r)
		if w.Code != 405 || w.Header().Get("Allow") != "POST" {
			t.Errorf("%s: %d allow=%q", m, w.Code, w.Header().Get("Allow"))
		}
	}
	if _, found, _ := rig.svc.store.Load("w1", false); found {
		t.Error("a refused request wrote the approved file")
	}
}

func TestExtensionsSocketRefusesWhenTheOptInIsOffOrTheStoreIsUnusable(t *testing.T) {
	rig := newExtRig(t, false)
	rig.seed(t, nil, extSet([]string{"a"}, nil))
	d := rig.digest(t)
	if w := extPost(rig.svc, "/workers/w1/extensions/approve", `{"digest":"`+d+`"}`); w.Code != 403 || !strings.Contains(w.Body.String(), "account_extensions_off") {
		t.Errorf("opt-in off: %d %q", w.Code, w.Body.String())
	}
	if _, found, _ := rig.svc.store.Load("w1", false); found {
		t.Error("an approval was written with the opt-in off")
	}
	on := newExtRig(t, true)
	on.seed(t, nil, extSet([]string{"a"}, nil))
	if err := os.Chmod(filepath.Join(on.svc.store.Dir, "w1.observed.json"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := extPost(on.svc, "/workers/w1/extensions/approve", `{"digest":"`+strings.Repeat("0", 64)+`"}`)
	if w.Code != 500 || !strings.Contains(w.Body.String(), "store_unusable") || strings.Contains(w.Body.String(), on.svc.store.Dir) {
		t.Errorf("unusable store: %d %q", w.Code, w.Body.String())
	}
}

// The dashboard source reads; its model matches the store and carries the digest the approval checks.
func TestExtensionsSourceModelMatchesTheStore(t *testing.T) {
	rig := newExtRig(t, true)
	rig.seed(t, extSet([]string{"keep"}, nil), extSet([]string{"keep", "fresh"}, []string{"claude.ai Indeed", "claude.ai Slack"}))
	m, err := rig.svc.Extensions(context.Background(), "w1")
	if err != nil || !m.Account || !m.Seen || !m.Approvable || m.New != 2 || m.Removed != 0 || len(m.Digest) != 64 {
		t.Fatalf("%+v %v", m, err)
	}
	got := ""
	for _, r := range m.Rows {
		got += r.Kind + ":" + r.Name + "=" + r.State + ";"
	}
	if got != "plugin:fresh=new;plugin:keep=approved;mcp:claude.ai Indeed=denied;mcp:claude.ai Slack=new;" {
		t.Errorf("rows %s", got)
	}
	if _, err := rig.svc.Extensions(context.Background(), "../x"); err == nil {
		t.Error("a bad worker name was read")
	}
	var _ dashboard.ExtensionsSource = rig.svc
}

func TestOpenExtensionsSocketRefusalsAndSilence(t *testing.T) {
	rig := newExtRig(t, true)
	d := sockDir(t)
	p := filepath.Join(d, "e.sock")
	key := console.EnvExtensionsSocket
	if s, err := openExtensionsSocket(psEnv(nil), rig.svc, false); s != nil || err != nil {
		t.Fatalf("unset: %v %v", s, err)
	}
	if _, err := openExtensionsSocket(psEnv(map[string]string{key: p}), nil, false); err == nil || !strings.Contains(err.Error(), "unusable") {
		t.Errorf("no service: %v", err)
	}
	if s, err := openExtensionsSocket(psEnv(map[string]string{key: p}), rig.svc, true); s != nil || err != nil {
		t.Errorf("read-only: %v %v", s, err)
	}
	if _, err := os.Lstat(p); err == nil {
		t.Error("a read-only process created the socket")
	}
	for _, other := range []string{"CIRAK_ADMIN_SOCKET", "CIRAK_DASHBOARD_SOCKET", console.EnvProjectsSocket} {
		if _, err := openExtensionsSocket(psEnv(map[string]string{key: p, other: p}), rig.svc, false); err == nil || !strings.Contains(err.Error(), "own socket") {
			t.Errorf("shared with %s: %v", other, err)
		}
	}
	if _, err := openExtensionsSocket(psEnv(map[string]string{key: "rel.sock"}), rig.svc, false); err == nil {
		t.Error("a relative path was accepted")
	}
	loose := t.TempDir()
	_ = os.Chmod(loose, 0o755)
	if _, err := openExtensionsSocket(psEnv(map[string]string{key: filepath.Join(loose, "e.sock")}), rig.svc, false); err == nil {
		t.Error("a 0755 directory was accepted")
	}
}

// The whole path with no fake between the pieces: dashboard page (real handler, real store) -> the digest on the page -> the console gate (real Unix-socket transport)
// -> the Bridge's real socket -> the real atomic store. Then the page, read again, shows the approved set.
func TestPageGateSocketStoreEndToEnd(t *testing.T) {
	rig := newExtRig(t, true)
	rig.seed(t, extSet([]string{"old"}, nil), extSet([]string{"p"}, []string{"claude.ai Slack", "claude.ai Indeed"}))
	p := filepath.Join(sockDir(t), "e.sock")
	s, err := openExtensionsSocket(psEnv(map[string]string{console.EnvExtensionsSocket: p}), rig.svc, false)
	if err != nil || s == nil {
		t.Fatalf("open: %v %v", s, err)
	}
	defer s.Close()
	fi, err := os.Lstat(p)
	if err != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("socket: %v %v", fi, err)
	}
	page := dashboard.NewHandlerOptions(dashboard.NullSource{}, nil, dashboard.Options{Extensions: rig.svc})
	get := func() string {
		w := httptest.NewRecorder()
		page.ServeHTTP(w, httptest.NewRequest("GET", "/workers/w1/extensions", nil))
		if w.Code != 200 {
			t.Fatalf("page: %d", w.Code)
		}
		return w.Body.String()
	}
	body := get()
	m := regexp.MustCompile(`data-digest="([0-9a-f]{64})"`).FindStringSubmatch(body)
	if m == nil || !strings.Contains(body, `data-state="denied"`) || !strings.Contains(body, "2 new, 1 removed") {
		t.Fatalf("the page does not offer the approval: %s", body)
	}
	gate, err := console.NewGate(console.Options{
		Hosts: []string{"console.example.test"}, Secret: []byte(strings.Repeat("s", 40)), Identity: console.Identity{User: "nevzatcirak", Email: "n@example.test"},
		SocketPath: filepath.Join(sockDir(t), "no-dashboard.sock"), ExtensionsSocketPath: p,
	})
	if err != nil {
		t.Fatal(err)
	}
	post := func(target, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", target, strings.NewReader(body))
		r.Host = "console.example.test"
		r.RemoteAddr = "10.0.0.1:1000"
		for k, v := range map[string]string{console.HeaderGate: strings.Repeat("s", 40), console.HeaderUser: "nevzatcirak", console.HeaderEmail: "n@example.test",
			"Origin": "https://console.example.test", console.HeaderAction: "1", "Content-Type": "application/json", "Sec-Fetch-Site": "same-origin"} {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		gate.ServeHTTP(w, r)
		return w
	}
	// a refusal at the gate never reaches the Bridge; a wrong digest comes back as the Bridge's closed word
	if w := post("/workers/w1/extensions/approve", `{"digest":"`+m[1]+`","x":1}`); w.Code != 400 {
		t.Errorf("unknown field: %d", w.Code)
	}
	if w := post("/workers/w1/extensions/approve", `{"digest":"`+strings.Repeat("0", 64)+`"}`); w.Code != 409 || !strings.Contains(w.Body.String(), "stale") {
		t.Errorf("stale: %d %q", w.Code, w.Body.String())
	}
	if got := approvedNames(t, rig); got != "old|" {
		t.Fatalf("a refusal wrote: %q", got)
	}
	if w := post("/workers/w1/extensions/approve", `{"digest":"`+m[1]+`"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"names":2`) {
		t.Fatalf("approve: %d %q", w.Code, w.Body.String())
	}
	if got := approvedNames(t, rig); got != "p|claude.ai Slack" {
		t.Errorf("approved: %q", got)
	}
	if after := get(); strings.Contains(after, "ext-approve") || !strings.Contains(after, "the approved set already matches") {
		t.Errorf("the page after the approval: %s", after)
	}
	if last := rig.audit[len(rig.audit)-1]; last.Outcome != "accepted" || last.Names != 2 || last.Worker != "w1" || last.Operator != "nevzatcirak" {
		t.Errorf("audit %+v", rig.audit)
	}
	// a direct dial of the socket answers the one template only
	c := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", p)
	}}, Timeout: 5 * time.Second}
	for _, path := range []string{"/projects", "/", "/workers/w1/extensions", "/mcp"} {
		resp, err := c.Post("http://x.invalid"+path, "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Errorf("POST %s on the extensions socket: %d", path, resp.StatusCode)
		}
	}
}

// No approval through MCP, ever (D85 item 4): nothing outside the host CLI, the console socket and the store itself calls the approving functions.
func TestNoMCPOrDashboardCodeCanApprove(t *testing.T) {
	for _, dir := range []string{"../../internal/mcp", "../../internal/dashboard", "../../internal/mcpclient", "../../internal/console"} {
		_ = filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			b, _ := os.ReadFile(path)
			for _, bad := range []string{"ApproveObserved", "ExtensionStore"} {
				if strings.Contains(string(b), bad) {
					t.Errorf("%s mentions %s", path, bad)
				}
			}
			return nil
		})
	}
}
