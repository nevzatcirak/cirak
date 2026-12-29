package console

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testHost   = "console.example.test"
	testSecret = "decoy-gate-secret-0123456789abcdef-DECOY"
	testUser   = "maintainer-decoy"
	testEmail  = "maintainer@example.test"
)

// fakeUpstream is the dashboard stand-in: it counts every upstream call and keeps a copy of each request.
type fakeUpstream struct {
	mu    sync.Mutex
	calls []*http.Request
}

func (f *fakeUpstream) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, r.Clone(r.Context()))
	f.mu.Unlock()
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Security-Policy": {"default-src 'none'"}}, Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
}

func (f *fakeUpstream) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

func (f *fakeUpstream) last(t *testing.T) *http.Request {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.calls) == 0 {
		t.Fatal("no upstream call was made")
	}
	return f.calls[len(f.calls)-1]
}

var peerSeq atomic.Uint32

func newGate(t *testing.T, tweak ...func(*Options)) (*Gate, *fakeUpstream, *time.Time) {
	t.Helper()
	up := &fakeUpstream{}
	clock := time.Unix(1_800_000_000, 0)
	o := Options{Hosts: []string{testHost}, Secret: []byte(testSecret), Identity: Identity{User: testUser, Email: testEmail}, Transport: up, Now: func() time.Time { return clock }}
	for _, f := range tweak {
		f(&o)
	}
	g, err := NewGate(o)
	if err != nil {
		t.Fatal(err)
	}
	return g, up, &clock
}

// req builds an admitted-looking request; mods then break it one way at a time.
func req(method, target string, mods ...func(*http.Request)) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	r.Host = testHost
	// Every request is a new TCP peer unless a test sets one: the failure budget is per peer, and many of the cases
	// below are refusals.
	n := peerSeq.Add(1)
	r.RemoteAddr = fmt.Sprintf("10.%d.%d.%d:4000", (n>>16)&255, (n>>8)&255, n&255)
	r.Header.Set(HeaderGate, testSecret)
	r.Header.Set(HeaderUser, testUser)
	r.Header.Set(HeaderEmail, testEmail)
	for _, m := range mods {
		m(r)
	}
	return r
}

func serve(g *Gate, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w
}

func without(h string) func(*http.Request) { return func(r *http.Request) { r.Header.Del(h) } }
func with(h, v string) func(*http.Request) { return func(r *http.Request) { r.Header.Set(h, v) } }
func add(h, v string) func(*http.Request)  { return func(r *http.Request) { r.Header.Add(h, v) } }

func wantStatus(t *testing.T, name string, w *httptest.ResponseRecorder, up *fakeUpstream, status int) {
	t.Helper()
	if w.Code != status {
		t.Errorf("%s: status %d, want %d (body %q)", name, w.Code, status, w.Body.String())
	}
	if status != http.StatusOK && up.count() != 0 {
		t.Errorf("%s: %d upstream call(s) for a refused request", name, up.count())
	}
}

func TestAdmittedRequestReachesUpstreamOnce(t *testing.T) {
	g, up, _ := newGate(t)
	w := serve(g, req("GET", "/health"))
	wantStatus(t, "admitted", w, up, 200)
	if up.count() != 1 {
		t.Fatalf("upstream calls = %d", up.count())
	}
	for h, want := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff", "Content-Security-Policy": "default-src 'none'"} {
		if got := w.Header().Get(h); got != want {
			t.Errorf("response header %s = %q, want %q", h, got, want)
		}
	}
	if w := serve(g, req("HEAD", "/health")); w.Code != 200 {
		t.Errorf("HEAD = %d", w.Code)
	}
}

func TestSecretGateRefusesBeforeAnyUpstreamCall(t *testing.T) {
	g, up, _ := newGate(t)
	cases := map[string]func(*http.Request){
		"no secret":        without(HeaderGate),
		"empty secret":     with(HeaderGate, ""),
		"wrong secret":     with(HeaderGate, testSecret+"x"),
		"prefix of secret": with(HeaderGate, testSecret[:20]),
		"duplicate secret": add(HeaderGate, testSecret),
	}
	for name, m := range cases {
		wantStatus(t, name, serve(g, req("GET", "/health", m)), up, 403)
	}
	// The secret is checked before the identity: a wrong secret with no identity at all is still the secret refusal,
	// and no identity header is consulted (both are 403, the order is pinned by the observer in the next test).
	wantStatus(t, "secret and identity both bad", serve(g, req("GET", "/health", with(HeaderGate, "x"), without(HeaderUser), without(HeaderEmail))), up, 403)
}

func TestSecretIsCheckedBeforeIdentity(t *testing.T) {
	var order []string
	g, up, _ := newGate(t, func(o *Options) { o.Observe = func(reason string) { order = append(order, reason) } })
	wantStatus(t, "both bad", serve(g, req("GET", "/health", with(HeaderGate, "x"), without(HeaderUser))), up, 403)
	if len(order) != 1 || order[0] != "secret" {
		t.Fatalf("a wrong secret with a missing identity must refuse as 'secret', got %v", order)
	}
	order = nil
	wantStatus(t, "identity only", serve(g, req("GET", "/health", without(HeaderUser))), up, 403)
	if len(order) != 1 || order[0] != "identity" {
		t.Fatalf("refusal reasons = %v", order)
	}
}

func TestIdentityPairRefusals(t *testing.T) {
	g, up, _ := newGate(t)
	cases := map[string]func(*http.Request){
		"no identity":       func(r *http.Request) { r.Header.Del(HeaderUser); r.Header.Del(HeaderEmail) },
		"only user":         without(HeaderEmail),
		"only email":        without(HeaderUser),
		"empty user":        with(HeaderUser, ""),
		"empty email":       with(HeaderEmail, ""),
		"duplicate user":    add(HeaderUser, testUser),
		"duplicate email":   add(HeaderEmail, testEmail),
		"case-variant twin": func(r *http.Request) { r.Header["X-AUTH-REQUEST-USER"] = []string{testUser} },
		"wrong user":        with(HeaderUser, "someone-else"),
		"wrong email":       with(HeaderEmail, "other@example.test"),
		// A padded user is accepted after the S2 trim (TestIdentityUserIsTrimmed), not refused.
	}
	for name, m := range cases {
		wantStatus(t, name, serve(g, req("GET", "/health", m)), up, 403)
	}
	if up.count() != 0 {
		t.Fatalf("upstream calls = %d", up.count())
	}
}

func TestMethodsOtherThanGetAndHeadAre405(t *testing.T) {
	g, up, _ := newGate(t)
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH", "OPTIONS", "TRACE", "CONNECT"} {
		w := serve(g, req(m, "/health"))
		wantStatus(t, m, w, up, 405)
		if w.Header().Get("Allow") != "GET, HEAD" {
			t.Errorf("%s: Allow = %q", m, w.Header().Get("Allow"))
		}
	}
}

func TestBodiesAreRefusedWith400(t *testing.T) {
	g, up, _ := newGate(t)
	cases := map[string]func(*http.Request){
		"content-length above zero":                func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("x")); r.ContentLength = 1 },
		"live body with content-length 0 (HTTP/1)": func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("x")); r.ContentLength = 0 },
		"unknown length body":                      func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader("x")); r.ContentLength = -1 },
		"transfer-encoding":                        func(r *http.Request) { r.TransferEncoding = []string{"chunked"} },
		"transfer-encoding header":                 with("Transfer-Encoding", "chunked"),
		"expect":                                   with("Expect", "100-continue"),
		"empty expect":                             with("Expect", ""),
	}
	for name, m := range cases {
		wantStatus(t, name, serve(g, req("GET", "/health", m)), up, 400)
	}
	// A zero Content-Length with no body is an ordinary GET.
	wantStatus(t, "content-length 0", serve(g, req("GET", "/health", with("Content-Length", "0"))), up, 200)
}

func TestPathAllowlist(t *testing.T) {
	g, up, _ := newGate(t)
	bad := []string{
		"/nope", "/admin", "/session", "/session/", "/session/opencode", "/session/other/ses_1", "/session/opencode/ses_1/extra",
		"/session/opencode/ses_1/turn", "/api/state/session/opencode", "/health/", "/Health", "//health", "//", "/./health", "/health/.",
		"/session/opencode/../opencode/ses_1", "/a/../health", "/session/opencode/ses_1/turn/../x",
		"/session/opencode/ses%2f1", "/session/opencode/ses%2F1", "/health%2e", "/%2e%2e/health", "/%2E/health",
		"/session%5copencode", "/session%5Copencode", "/health%25", "/health%00", "/health;x", "/health;", `/health\x`, "/session/opencode/ses_1%00",
		"/session/opencode/" + strings.Repeat("a", 129),
	}
	for _, target := range bad {
		r := req("GET", "/health")
		r.RequestURI = target
		wantStatus(t, target, serve(g, r), up, 404)
	}
	for _, target := range []string{"http://console.example.test/health", "https://evil.example/health", "*"} {
		r := req("GET", "/health")
		r.RequestURI = target
		wantStatus(t, "absolute-form "+target, serve(g, r), up, 404)
	}
	r := req("GET", "/health")
	r.RequestURI = ""
	wantStatus(t, "empty target", serve(g, r), up, 404)
}

func TestAllowedPathsAreBuiltFromTheRoute(t *testing.T) {
	g, up, _ := newGate(t)
	cases := []struct{ target, path, query string }{
		{"/", "/", ""},
		{"/health", "/health", ""},
		{"/health?x=1&y=2", "/health", ""},
		{"/health?archived=1", "/health", "archived=1"},
		{"/health?archived=0", "/health", ""},
		{"/health?archived=1&archived=0", "/health", "archived=1"},
		{"/audit?page=3", "/audit", "page=3"},
		{"/api/audit?page=12&evil=%00", "/api/audit", "page=12"},
		{"/audit?page=abc", "/audit", ""},
		{"/health?page=3", "/health", ""},
		{"/session/opencode/ses_abc", "/session/opencode/ses_abc", ""},
		{"/session/claudecode/0a1b2c3d-0000-4000-8000-000000000000?archived=1", "/session/claudecode/0a1b2c3d-0000-4000-8000-000000000000", "archived=1"},
		{"/session/opencode/ses_abc/turn/msg_1", "/session/opencode/ses_abc/turn/msg_1", ""},
		{"/api/state/session/opencode/ses_abc", "/api/state/session/opencode/ses_abc", ""},
		{"/dashboard.css", "/dashboard.css", ""},
		{"/theme.js", "/theme.js", ""},
		{"/fonts/schibsted-grotesk-latin.woff2", "/fonts/schibsted-grotesk-latin.woff2", ""}, // CONSOLE-S1: the typeface passes the gate like the stylesheet
		{"/fonts/OFL.txt?x=1", "/fonts/OFL.txt", ""},
	}
	for _, c := range cases {
		before := up.count()
		w := serve(g, req("GET", c.target))
		if w.Code != 200 {
			t.Errorf("%s: status %d", c.target, w.Code)
			continue
		}
		if up.count() != before+1 {
			t.Errorf("%s: upstream calls %d", c.target, up.count()-before)
			continue
		}
		got := up.last(t)
		if got.URL.Path != c.path || got.URL.RawQuery != c.query {
			t.Errorf("%s: upstream path %q query %q, want %q %q", c.target, got.URL.Path, got.URL.RawQuery, c.path, c.query)
		}
	}
}

func TestOriginRule(t *testing.T) {
	g, up, _ := newGate(t)
	for _, m := range []string{"GET", "HEAD"} {
		wantStatus(t, m+" absent origin", serve(g, req(m, "/health")), up, 200)
		wantStatus(t, m+" same origin", serve(g, req(m, "/health", with("Origin", "https://"+testHost))), up, 200)
	}
	before := up.count()
	for name, m := range map[string]func(*http.Request){
		"foreign":     with("Origin", "https://evil.example"),
		"null":        with("Origin", "null"),
		"http scheme": with("Origin", "http://"+testHost),
		"with port":   with("Origin", "https://"+testHost+":8443"),
		"second header": func(r *http.Request) {
			r.Header.Set("Origin", "https://"+testHost)
			r.Header.Add("Origin", "https://"+testHost)
		},
		"empty value":    with("Origin", ""),
		"upper-case":     with("Origin", "HTTPS://"+testHost),
		"trailing slash": with("Origin", "https://"+testHost+"/"),
		"subdomain":      with("Origin", "https://x."+testHost),
	} {
		w := serve(g, req("GET", "/health", m))
		if w.Code != 403 {
			t.Errorf("origin %s: status %d", name, w.Code)
		}
	}
	if up.count() != before {
		t.Fatalf("a refused origin reached the upstream (%d calls)", up.count()-before)
	}
}

func TestHostRule(t *testing.T) {
	g, up, _ := newGate(t)
	wantStatus(t, "upper-case host", serve(g, req("GET", "/health", func(r *http.Request) { r.Host = strings.ToUpper(testHost) })), up, 200)
	before := up.count()
	for name, m := range map[string]func(*http.Request){
		"with port":      func(r *http.Request) { r.Host = testHost + ":443" },
		"trailing dot":   func(r *http.Request) { r.Host = testHost + "." },
		"unknown":        func(r *http.Request) { r.Host = "evil.example" },
		"empty":          func(r *http.Request) { r.Host = "" },
		"duplicate":      func(r *http.Request) { r.Header["Host"] = []string{testHost, testHost} },
		"subdomain":      func(r *http.Request) { r.Host = "x." + testHost },
		"suffix":         func(r *http.Request) { r.Host = testHost + ".evil.example" },
		"ip literal":     func(r *http.Request) { r.Host = "10.0.0.1" },
		"userinfo style": func(r *http.Request) { r.Host = "evil@" + testHost },
	} {
		if w := serve(g, req("GET", "/health", m)); w.Code != 403 {
			t.Errorf("host %s: status %d", name, w.Code)
		}
	}
	if up.count() != before {
		t.Fatalf("a refused host reached the upstream")
	}
}

func TestSpoofedHeadersAreNotForwardedAndTheOperatorHeaderIsTheGatesOwn(t *testing.T) {
	g, up, _ := newGate(t)
	r := req("GET", "/health?archived=1",
		with(HeaderOperator, "attacker"), with("Cookie", "session=SPOOF"), with("Authorization", "Bearer SPOOF"), with("Proxy-Authorization", "Basic SPOOF"),
		with("X-Real-IP", "6.6.6.6"), with("X-Original-URL", "/admin"), with("X-Rewrite-URL", "/admin"), with("X-Forwarded-For", "6.6.6.6"),
		with("X-Forwarded-Host", "evil.example"), with("Forwarded", "for=6.6.6.6"), with("Origin", "https://"+testHost), with("Accept", "text/html"),
		with("If-None-Match", `"abc"`), with("X-Cirak-Other", "x"), with("X-Auth-Request-Groups", "admin"), with("X-Auth-Request-Access-Token", "TOK"))
	if w := serve(g, r); w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	got := up.last(t)
	for _, h := range []string{"Cookie", "Authorization", "Proxy-Authorization", "X-Real-Ip", "X-Original-Url", "X-Rewrite-Url", "X-Forwarded-For", "X-Forwarded-Host", "Forwarded",
		"Origin", HeaderGate, HeaderUser, HeaderEmail, "X-Cirak-Other", "X-Auth-Request-Groups", "X-Auth-Request-Access-Token"} {
		if v := got.Header.Values(h); len(v) != 0 {
			t.Errorf("header %s reached the upstream: %v", h, v)
		}
	}
	if v := got.Header.Values(HeaderOperator); len(v) != 1 || v[0] != testUser {
		t.Errorf("X-Cirak-Operator = %v, want exactly the allowlisted login", v)
	}
	if got.Header.Get("Accept") != "text/html" || got.Header.Get("If-None-Match") != `"abc"` {
		t.Errorf("Accept/If-None-Match were not forwarded: %v", got.Header)
	}
}

func TestHostileConnectionHeaderCannotDeleteTheGatesOwnHeader(t *testing.T) {
	g, up, _ := newGate(t)
	r := req("GET", "/health", with("Connection", "X-Cirak-Operator, X-Auth-Request-User, Cookie"), with("Cookie", "c=1"), with(HeaderOperator, "attacker"))
	if w := serve(g, r); w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	got := up.last(t)
	if v := got.Header.Values(HeaderOperator); len(v) != 1 || v[0] != testUser {
		t.Fatalf("a hostile Connection header changed the gate's own header: %v", v)
	}
	if got.Header.Get("Cookie") != "" {
		t.Fatal("cookie forwarded")
	}
}

func TestFailureBudgetKeysOnTheTCPPeer(t *testing.T) {
	g, up, clock := newGate(t)
	bad := func(peer string) *http.Request {
		return req("GET", "/health", with(HeaderGate, "wrong"), func(r *http.Request) { r.RemoteAddr = peer })
	}
	for i := 0; i < 10; i++ {
		if w := serve(g, bad("10.0.0.5:1000")); w.Code != 403 {
			t.Fatalf("refusal %d = %d", i, w.Code)
		}
	}
	// The eleventh request from the same host (any port) that brings no proof is 429 and never reaches the upstream; one that carries the secret is not stopped by the count (D148).
	if w := serve(g, req("GET", "/health", func(r *http.Request) { r.RemoteAddr = "10.0.0.5:2222" })); w.Code != 200 {
		t.Fatalf("the secret is never stopped by the count = %d", w.Code)
	}
	if w := serve(g, req("GET", "/health", with(HeaderGate, "wrong"), func(r *http.Request) { r.RemoteAddr = "10.0.0.5:2223" })); w.Code != 429 {
		t.Fatalf("over budget = %d", w.Code)
	} else if w.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After on the 429")
	}
	if up.count() != 1 {
		t.Fatalf("upstream calls = %d", up.count())
	}
	// Another peer is untouched, and X-Forwarded-For plays no part in the key.
	if w := serve(g, req("GET", "/health", with("X-Forwarded-For", "10.0.0.5"), func(r *http.Request) { r.RemoteAddr = "10.0.0.6:1" })); w.Code != 200 {
		t.Fatalf("other peer = %d", w.Code)
	}
	if w := serve(g, bad("10.0.0.5:1000")); w.Code != 429 {
		t.Fatalf("the blocked peer = %d", w.Code)
	}
	*clock = clock.Add(61 * time.Second)
	if w := serve(g, req("GET", "/health", func(r *http.Request) { r.RemoteAddr = "10.0.0.5:3333" })); w.Code != 200 {
		t.Fatalf("after the block = %d", w.Code)
	}
}

func TestOnlyAuthenticationRefusalsCountAgainstTheBudget(t *testing.T) {
	g, up, _ := newGate(t)
	samePeer := func(r *http.Request) { r.RemoteAddr = "10.9.9.9:4000" }
	for i := 0; i < 30; i++ {
		serve(g, req("GET", "/nope", samePeer))
		serve(g, req("POST", "/health", samePeer))
		r := req("GET", "/health", samePeer)
		r.TransferEncoding = []string{"chunked"}
		serve(g, r)
		serve(g, req("GET", "/health", samePeer))
	}
	if w := serve(g, req("GET", "/health", samePeer)); w.Code != 200 {
		t.Fatalf("path, method and body refusals and successes must not exhaust the budget: %d", w.Code)
	}
	if up.count() != 31 {
		t.Fatalf("upstream calls = %d", up.count())
	}
	// Authentication refusals from the same peer do.
	for i := 0; i < 10; i++ {
		serve(g, req("GET", "/health", samePeer, with(HeaderGate, "wrong")))
	}
	if w := serve(g, req("GET", "/health", samePeer, with(HeaderGate, "wrong"))); w.Code != 429 {
		t.Fatalf("ten authentication refusals must block the peer for what brings no proof: %d", w.Code)
	}
	if w := serve(g, req("GET", "/health", samePeer)); w.Code != 200 {
		t.Fatalf("and never for the secret (D148): %d", w.Code)
	}
}

func TestBudgetWindowResets(t *testing.T) {
	g, _, clock := newGate(t)
	bad := func() *http.Request { return req("GET", "/health", with(HeaderGate, "wrong")) }
	for i := 0; i < 9; i++ {
		serve(g, bad())
	}
	*clock = clock.Add(61 * time.Second)
	for i := 0; i < 9; i++ {
		if w := serve(g, bad()); w.Code != 403 {
			t.Fatalf("a refusal in a new window = %d", w.Code)
		}
	}
	if w := serve(g, req("GET", "/health")); w.Code != 200 {
		t.Fatalf("nine refusals per window are within the budget: %d", w.Code)
	}
}

func TestRefusalBodiesAreFixedAndEchoNothing(t *testing.T) {
	g, _, _ := newGate(t)
	for name, r := range map[string]*http.Request{
		"secret":   req("GET", "/health?q=ECHOME", with(HeaderGate, "ECHOME")),
		"identity": req("GET", "/health", with(HeaderUser, "ECHOME")),
		"host":     req("GET", "/health", func(r *http.Request) { r.Host = "echome.example" }),
		"origin":   req("GET", "/health", with("Origin", "https://echome.example")),
		"path":     req("GET", "/echome"),
	} {
		w := serve(g, r)
		if strings.Contains(strings.ToLower(w.Body.String()), "echome") || strings.Contains(w.Body.String(), testSecret) {
			t.Errorf("%s: the body echoes the request: %q", name, w.Body.String())
		}
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: the refusal lacks the security headers", name)
		}
	}
}

func TestSecretCompareUsesTheConstantTimePrimitive(t *testing.T) {
	src, err := os.ReadFile("gate.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	i := strings.Index(s, "func (g *Gate) secretOK(")
	if i < 0 {
		t.Fatal("secretOK not found")
	}
	body := s[i:]
	if j := strings.Index(body, "\n}\n"); j > 0 {
		body = body[:j]
	}
	if !strings.Contains(body, "subtle.ConstantTimeCompare(") {
		t.Fatal("the shared secret must be compared with crypto/subtle.ConstantTimeCompare inside secretOK")
	}
	for _, bad := range []string{"== string(", "string(g.secretHash", "bytes.Equal(", " == g.secretHash", "!= g.secretHash", "== v[0]", "== g.secret"} {
		if strings.Contains(body, bad) {
			t.Errorf("secretOK compares the secret with %q", bad)
		}
	}
}

func TestGateSourceUsesRewriteNotDirector(t *testing.T) {
	src, err := os.ReadFile("gate.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(src), "Director:") || strings.Contains(string(src), "Director =") {
		t.Fatal("the proxy must use Rewrite, not the deprecated Director")
	}
	if !strings.Contains(string(src), "Rewrite:") {
		t.Fatal("the proxy must set Rewrite")
	}
}

func TestNewGateRefusesAWeakOrIncompleteConfiguration(t *testing.T) {
	up := &fakeUpstream{}
	ok := Options{Hosts: []string{testHost}, Secret: []byte(testSecret), Identity: Identity{User: testUser, Email: testEmail}, Transport: up}
	if _, err := NewGate(ok); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*Options){
		"no hosts":        func(o *Options) { o.Hosts = nil },
		"star host":       func(o *Options) { o.Hosts = []string{"*"} },
		"host with port":  func(o *Options) { o.Hosts = []string{testHost + ":443"} },
		"trailing dot":    func(o *Options) { o.Hosts = []string{testHost + "."} },
		"short secret":    func(o *Options) { o.Secret = []byte("short") },
		"no secret":       func(o *Options) { o.Secret = nil },
		"no user":         func(o *Options) { o.Identity.User = "" },
		"no email":        func(o *Options) { o.Identity.Email = "" },
		"no upstream":     func(o *Options) { o.Transport = nil; o.SocketPath = "" },
		"relative socket": func(o *Options) { o.Transport = nil; o.SocketPath = "dash.sock" },
	} {
		o := ok
		mut(&o)
		if _, err := NewGate(o); err == nil {
			t.Errorf("%s: NewGate accepted it", name)
		}
	}
	_ = filepath.Join
}

// A direct table for the path.Clean guard (R763 C P3-4): the character loop alone accepts
// "//", "/./" and a trailing slash; only the path.Clean(p) == p test refuses them.
func TestCleanPathTable(t *testing.T) {
	valid := []string{"/", "/health", "/session/opencode/ses_a", "/api/state/session/opencode/ses_a", "/dashboard.css"}
	for _, p := range valid {
		if !cleanPath(p) {
			t.Errorf("%q must be valid", p)
		}
	}
	invalid := []string{"", "health", "//", "/./", "/../x", "/session/opencode/ses_a/..",
		"/session/opencode/ses_a/", "/%2e", "/a%2fb", "/a b", "/a\\b", "/a;b", "/a?b", "/a#b", "/a%00", "/sé"}
	for _, p := range invalid {
		if cleanPath(p) {
			t.Errorf("%q must be refused", p)
		}
	}
}

// R769 P3-1 (#772), sharpened by D148: the identity class is pinned on its own. The secret is right and the identity is wrong: the request is refused 403 every time, but it carries the
// proxy's secret, so it is never counted and never answered 429, and the next good request is let in.
func TestIdentityRefusalsOfTheSecretNeverCountAgainstTheBudget(t *testing.T) {
	g, up, _ := newGate(t)
	peer := func(r *http.Request) { r.RemoteAddr = "10.7.7.7:5000" }
	for i := 0; i < 30; i++ {
		if w := serve(g, req("GET", "/health", peer, with(HeaderUser, "someone-else"))); w.Code != 403 {
			t.Fatalf("identity refusal %d = %d", i, w.Code)
		}
	}
	if w := serve(g, req("GET", "/health", peer)); w.Code != 200 {
		t.Fatalf("thirty identity refusals of the secret must not block the peer: %d", w.Code)
	}
	if up.count() != 1 {
		t.Fatalf("upstream calls = %d", up.count())
	}
}
