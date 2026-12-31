package console

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ADR-031 amendment for ADR-038 A1 slice CS1 (task #1391): the gate also serves code-server of ONE workspace at a time on the code host(s), at `/w/<workspace id>/...`. The upstream is
// the workspace's Unix socket, resolved from the Bridge's own record by the id alone; no request value ever names a socket or a path of the host (ADR-031 invariant 5).

const codeHost = "code.example.test"

var (
	wsAid = "ws_" + strings.Repeat("a", 26)
	wsBid = "ws_" + strings.Repeat("b", 26)
	sockA = "/var/lib/cirak/ws/" + wsAid + "/code.sock"
	sockB = "/var/lib/cirak/ws/" + wsBid + "/code.sock"
)

// fakeTargets is the Bridge's record: it knows the workspaces it was given, and counts and keeps every question.
type fakeTargets struct {
	mu    sync.Mutex
	known map[string]string
	asked []string
}

func (f *fakeTargets) Resolve(_ context.Context, id string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, id)
	s, ok := f.known[id]
	return s, ok
}

func (f *fakeTargets) questions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

// codeUp is the code-server stand-in: it keeps the socket each transport was made for and every request that went through one.
type codeUp struct {
	mu      sync.Mutex
	sockets []string
	calls   []*http.Request
	resp    func(*http.Request) *http.Response
}

func (c *codeUp) transport(socket string) http.RoundTripper {
	c.mu.Lock()
	c.sockets = append(c.sockets, socket)
	c.mu.Unlock()
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		c.mu.Lock()
		c.calls = append(c.calls, r.Clone(r.Context()))
		c.mu.Unlock()
		if c.resp != nil {
			return c.resp(r), nil
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Set-Cookie": {"planted=1"}, "Server": {"code-server"}, "Cache-Control": {"public, max-age=600"}, "Referrer-Policy": {"unsafe-url"}, "X-Content-Type-Options": {"sniff"}}, Body: io.NopCloser(strings.NewReader("editor")), Request: r}, nil
	})
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (c *codeUp) socketsAsked() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.sockets...)
}
func (c *codeUp) count() int { c.mu.Lock(); defer c.mu.Unlock(); return len(c.calls) }
func (c *codeUp) last(t *testing.T) *http.Request {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) == 0 {
		t.Fatal("no upstream call was made")
	}
	return c.calls[len(c.calls)-1]
}

type codeRig struct {
	g       *Gate
	tg      *fakeTargets
	up      *codeUp
	mu      sync.Mutex
	journal []Access
}

func newCodeRig(t *testing.T, tweak ...func(*Options)) *codeRig {
	t.Helper()
	cr := &codeRig{tg: &fakeTargets{known: map[string]string{wsAid: sockA, wsBid: sockB}}, up: &codeUp{}}
	g, _, _ := newGate(t, append([]func(*Options){func(o *Options) {
		o.Code = &CodeOptions{Hosts: []string{codeHost}, Targets: cr.tg, Transport: cr.up.transport}
		o.Journal = func(a Access) { cr.mu.Lock(); cr.journal = append(cr.journal, a); cr.mu.Unlock() }
	}}, tweak...)...)
	cr.g = g
	return cr
}

func (c *codeRig) lines() []Access {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Access(nil), c.journal...)
}

// creq is req on the code host.
func creq(method, target string, mods ...func(*http.Request)) *http.Request {
	return req(method, target, append([]func(*http.Request){func(r *http.Request) { r.Host = codeHost }}, mods...)...)
}

func origin(o string) func(*http.Request) { return with("Origin", o) }

func TestACodeRequestReachesOnlyTheSocketOfTheWorkspaceNamedByTheRecord(t *testing.T) {
	r := newCodeRig(t)
	w := serve(r.g, creq("GET", "/w/"+wsAid+"/stable-x/static/a.js?folder=%2Fwork", with("Cookie", "a=b"), with("Authorization", "Bearer x"), with("X-Forwarded-For", "6.6.6.6"), with("Accept", "text/html")))
	if w.Code != 200 || w.Body.String() != "editor" {
		t.Fatalf("status %d body %q", w.Code, w.Body.String())
	}
	if got := r.up.socketsAsked(); len(got) != 1 || got[0] != sockA {
		t.Fatalf("sockets used %v, want only %s", got, sockA)
	}
	if q := r.tg.questions(); len(q) != 1 || q[0] != wsAid {
		t.Fatalf("the record was asked %v", q)
	}
	u := r.up.last(t)
	if u.URL.Path != "/stable-x/static/a.js" || u.URL.RawQuery != "folder=%2Fwork" {
		t.Errorf("upstream URL %q ? %q: the workspace prefix must be stripped and the query kept", u.URL.Path, u.URL.RawQuery)
	}
	for _, h := range []string{HeaderGate, HeaderUser, HeaderEmail, "Cookie", "Authorization", "X-Forwarded-For", "Forwarded"} {
		if v := u.Header.Values(h); len(v) != 0 {
			t.Errorf("the upstream got %s: %v", h, v)
		}
	}
	if u.Host != codeHost { // unchanged: code-server compares it with the Origin of a WebSocket
		t.Errorf("upstream Host %q, want %q", u.Host, codeHost)
	}
	if u.Header.Get("Accept") != "text/html" {
		t.Errorf("Accept was not forwarded")
	}
	for h, want := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff"} {
		if v := w.Header().Values(h); len(v) != 1 || v[0] != want { // exactly one value: the workspace's own Cache-Control, Referrer-Policy or nosniff cannot ride beside ours
			t.Errorf("%s = %q", h, v)
		}
	}
	// a workspace's own process cannot plant a cookie on the shared code host or name itself
	if w.Header().Get("Set-Cookie") != "" || w.Header().Get("Server") != "" {
		t.Errorf("response leaks Set-Cookie %q / Server %q", w.Header().Get("Set-Cookie"), w.Header().Get("Server"))
	}
}

func TestTheQueryIsBoundedAndPrintable(t *testing.T) {
	r := newCodeRig(t)
	for name, q := range map[string]string{"too long": strings.Repeat("a", maxCodeQuery+1), "escaped NUL": "a=%00", "escaped NUL upper": "a=%00x", "control byte": "a=\x01", "non-ASCII": "a=\xc3\xa9"} {
		rq := creq("GET", "/w/"+wsAid+"/")
		rq.URL.RawQuery = q
		if w := serve(r.g, rq); w.Code != 404 {
			t.Errorf("%s: status %d, want 404", name, w.Code)
		}
	}
	if r.up.count() != 0 {
		t.Errorf("a refused query reached code-server")
	}
	rq := creq("GET", "/w/"+wsAid+"/")
	rq.URL.RawQuery = strings.Repeat("a", maxCodeQuery)
	if w := serve(r.g, rq); w.Code != 200 {
		t.Errorf("a query at the bound: status %d", w.Code)
	}
}

func TestAWorkspaceTheRecordDoesNotKnowIsNotFoundAndNothingIsDialled(t *testing.T) {
	r := newCodeRig(t)
	other := "ws_" + strings.Repeat("c", 26)
	for _, id := range []string{other, "ws_short", "WS_" + strings.Repeat("a", 26), wsAid + "x", "ws_" + strings.Repeat("a", 25) + "1", "ws_" + strings.Repeat("a", 25) + "8", "x" + wsAid[1:]} {
		w := serve(r.g, creq("GET", "/w/"+id+"/"))
		if w.Code != 404 {
			t.Errorf("%q: status %d, want 404", id, w.Code)
		}
	}
	if len(r.up.socketsAsked()) != 0 || r.up.count() != 0 {
		t.Errorf("a transport was made or a call went upstream: %v %d", r.up.socketsAsked(), r.up.count())
	}
	for _, q := range r.tg.questions() {
		if !isWorkspaceID(q) {
			t.Errorf("the record was asked %q, which is not the shape of an id", q)
		}
	}
}

// Nothing in a request can name another workspace's socket or a path of the host: every hostile value is dropped or refused, and the one socket ever used is the named workspace's.
func TestNoRequestValueNamesASocketOrAnotherWorkspace(t *testing.T) {
	r := newCodeRig(t)
	hostile := []struct {
		name string
		req  *http.Request
	}{
		{"socket in the query", creq("GET", "/w/"+wsAid+"/?socket="+sockB)},
		{"workspace in the query", creq("GET", "/w/"+wsAid+"/?workspace="+wsBid+"&id="+wsBid+"&target="+sockB)},
		{"socket header", creq("GET", "/w/"+wsAid+"/", with("X-Cirak-Socket", sockB))},
		{"workspace header", creq("GET", "/w/"+wsAid+"/", with("X-Cirak-Workspace", wsBid), with("X-Forwarded-Host", wsBid), with("X-Original-URL", "/w/"+wsBid+"/"))},
		{"dot-dot into another workspace", creq("GET", "/w/"+wsAid+"/../"+wsBid+"/")},
		{"encoded dot-dot", creq("GET", "/w/"+wsAid+"/%2e%2e/"+wsBid+"/")},
		{"encoded slash", creq("GET", "/w/"+wsAid+"%2f..%2f"+wsBid+"/")},
		{"encoded backslash", creq("GET", "/w/"+wsAid+"/..%5c"+wsBid)},
		{"double slash", creq("GET", "/w//"+wsBid+"/")},
		{"second prefix", creq("GET", "/w/"+wsAid+"/w/"+wsBid+"/")},
		{"NUL in the id", creq("GET", "/w/"+wsAid+"%00/")},
	}
	for _, h := range hostile {
		before := len(r.up.socketsAsked())
		serve(r.g, h.req)
		for _, s := range r.up.socketsAsked()[before:] {
			if s != sockA {
				t.Errorf("%s: the socket %s was used", h.name, s)
			}
		}
	}
	for _, q := range r.tg.questions() {
		if q != wsAid && q != wsBid {
			t.Errorf("asked about %q", q)
		}
	}
	// the cases that name workspace B in the PATH are refused outright: B is never asked about, whoever is admitted
	r2 := newCodeRig(t)
	for _, target := range []string{"/w/" + wsAid + "/x%2f..%2f..%2fy/", "/w/" + wsAid + "/x%5c..%5cy/", "/w/" + wsAid + "/x%2E%2E/", "/w/" + wsAid + "/x%252e/", "/w/" + wsAid + "/../" + wsBid + "/", "/w/" + wsAid + "/%2e%2e/" + wsBid + "/", "/w/" + wsAid + "%2f..%2f" + wsBid + "/", "/w//" + wsBid + "/"} {
		if w := serve(r2.g, creq("GET", target)); w.Code != 404 {
			t.Errorf("%s: status %d, want 404", target, w.Code)
		}
	}
	if r2.up.count() != 0 || len(r2.up.socketsAsked()) != 0 {
		t.Errorf("a traversal reached an upstream: %v", r2.up.socketsAsked())
	}
}

// The three gates come first, as on every route: the record is not even asked until the host, the origin, the secret and the identity have passed.
func TestTheRecordIsNotAskedBeforeTheThreeGatesPass(t *testing.T) {
	target := "/w/" + wsAid + "/"
	for name, rq := range map[string]*http.Request{
		"unknown host":   creq("GET", target, func(r *http.Request) { r.Host = "evil.example.test" }),
		"console host":   creq("GET", target, func(r *http.Request) { r.Host = testHost }),
		"host with port": creq("GET", target, func(r *http.Request) { r.Host = codeHost + ":443" }),
		"no secret":      creq("GET", target, without(HeaderGate)),
		"wrong secret":   creq("GET", target, with(HeaderGate, "x"+testSecret)),
		"no identity":    creq("GET", target, without(HeaderUser)),
		"wrong identity": creq("GET", target, with(HeaderEmail, "other@example.test")),
		"foreign origin": creq("GET", target, origin("https://evil.example.test")),
		"console origin": creq("GET", target, origin("https://"+testHost)),
		"null origin":    creq("GET", target, origin("null")),
		"two origins":    creq("GET", target, origin("https://"+codeHost), add("Origin", "https://"+codeHost)),
		"duplicate host": creq("GET", target, add("Host", codeHost), add("Host", codeHost)),
		"secret twice":   creq("GET", target, add(HeaderGate, testSecret)),
	} {
		r := newCodeRig(t)
		w := serve(r.g, rq)
		// a host that is not a code host never reaches the code surface at all (the console's routes answer 404 for the path); every other case is a 403 of the gates
		notCodeHost := name == "unknown host" || name == "console host" || name == "host with port"
		if w.Code != 403 && !(notCodeHost && w.Code == 404) {
			t.Errorf("%s: status %d, want 403", name, w.Code)
		}
		if n := len(r.tg.questions()); n != 0 || len(r.up.socketsAsked()) != 0 || r.up.count() != 0 {
			t.Errorf("%s: the record was asked %d time(s) or a transport was made", name, n)
		}
	}
}

func TestACodeWriteNeedsTheSameOriginAndAnUpgradeNeedsAnOrigin(t *testing.T) {
	target := "/w/" + wsAid + "/"
	r := newCodeRig(t)
	for name, rq := range map[string]*http.Request{
		"POST without Origin":    creq("POST", target, body("x")),
		"POST foreign Origin":    creq("POST", target, body("x"), origin("https://evil.example.test")),
		"PUT without Origin":     creq("PUT", target, body("x")),
		"DELETE without Origin":  creq("DELETE", target),
		"upgrade without Origin": creq("GET", target, with("Upgrade", "websocket"), with("Connection", "Upgrade")),
		"upgrade foreign Origin": creq("GET", target, with("Upgrade", "websocket"), with("Connection", "Upgrade"), origin("https://evil.example.test")),
	} {
		if w := serve(r.g, rq); w.Code != 403 {
			t.Errorf("%s: status %d, want 403", name, w.Code)
		}
	}
	if r.up.count() != 0 {
		t.Fatalf("%d call(s) went upstream", r.up.count())
	}
	if w := serve(r.g, creq("POST", target+"x", body("payload"), origin("https://"+codeHost))); w.Code != 200 {
		t.Fatalf("a same-origin POST: status %d", w.Code)
	}
	if o := r.up.last(t).Header.Get("Origin"); o != "https://"+codeHost {
		t.Errorf("the validated Origin was not forwarded: %q", o)
	}
	got, _ := io.ReadAll(r.up.last(t).Body)
	if string(got) != "payload" {
		t.Errorf("the upstream got body %q", got)
	}
	// a GET without Origin is a navigation
	if w := serve(r.g, creq("GET", target)); w.Code != 200 {
		t.Errorf("a GET without Origin: status %d", w.Code)
	}
}

// Only the WebSocket upgrade is served: any other protocol switch, or two Upgrade values, is refused before the record is asked.
func TestAnyOtherUpgradeIsRefusedBeforeTheRecordIsAsked(t *testing.T) {
	r := newCodeRig(t)
	for name, rq := range map[string]*http.Request{
		"h2c":        creq("GET", "/w/"+wsAid+"/", with("Upgrade", "h2c"), with("Connection", "Upgrade"), origin("https://"+codeHost)),
		"two values": creq("GET", "/w/"+wsAid+"/", with("Upgrade", "websocket"), add("Upgrade", "websocket"), origin("https://"+codeHost)),
		"tls":        creq("GET", "/w/"+wsAid+"/", with("Upgrade", "TLS/1.2"), origin("https://"+codeHost)),
	} {
		if w := serve(r.g, rq); w.Code != 403 {
			t.Errorf("%s: status %d, want 403", name, w.Code)
		}
	}
	if len(r.tg.questions()) != 0 || r.up.count() != 0 {
		t.Errorf("the record was asked or an upstream was called")
	}
}

func body(s string) func(*http.Request) {
	return func(r *http.Request) { r.Body = io.NopCloser(strings.NewReader(s)); r.ContentLength = int64(len(s)) }
}

func TestOnlyTheCodeMethodsAreServedAndABodyIsBounded(t *testing.T) {
	r := newCodeRig(t)
	for _, m := range []string{"TRACE", "CONNECT", "PATCH", "OPTIONS", "PROPFIND", "get"} {
		if w := serve(r.g, creq(m, "/w/"+wsAid+"/", origin("https://"+codeHost))); w.Code != 405 {
			t.Errorf("%s: status %d, want 405", m, w.Code)
		}
	}
	big := creq("POST", "/w/"+wsAid+"/", origin("https://"+codeHost))
	big.ContentLength = maxCodeBody + 1
	big.Body = io.NopCloser(strings.NewReader("x"))
	if w := serve(r.g, big); w.Code != 413 {
		t.Errorf("an over-long body: status %d, want 413", w.Code)
	}
	chunked := creq("POST", "/w/"+wsAid+"/", origin("https://"+codeHost))
	chunked.ContentLength = -1
	chunked.Body = io.NopCloser(strings.NewReader("x"))
	if w := serve(r.g, chunked); w.Code != 411 && w.Code != 400 && w.Code != 413 {
		t.Errorf("a body of unknown length: status %d", w.Code)
	}
	if r.up.count() != 0 {
		t.Errorf("%d call(s) went upstream", r.up.count())
	}
}

// The two surfaces never share a host: the console's routes are not served on the code host, the code surface is not served on the console host, and the console host is as it was.
func TestTheTwoHostsServeTheirOwnSurfaceOnly(t *testing.T) {
	r := newCodeRig(t)
	for _, p := range []string{"/", "/health", "/sessions", "/api/sessions", "/session/claudecode/x", "/workers/", "/w", "/w/", "/w/" + wsAid} {
		if w := serve(r.g, creq("GET", p)); w.Code != 404 {
			t.Errorf("code host %s: status %d, want 404", p, w.Code)
		}
	}
	if r.up.count() != 0 {
		t.Errorf("a console route reached code-server")
	}
	if w := serve(r.g, req("GET", "/w/"+wsAid+"/")); w.Code != 404 {
		t.Errorf("console host /w/...: status %d, want 404", w.Code)
	}
	if len(r.tg.questions()) != 0 {
		t.Errorf("the console host asked the record: %v", r.tg.questions())
	}
	if w := serve(r.g, req("POST", "/health")); w.Code == 200 {
		t.Errorf("a POST on the console host was served")
	}
}

func TestTheCodeJournalNamesTheTemplateAndNeverACodeServerPathOrAQuery(t *testing.T) {
	r := newCodeRig(t)
	serve(r.g, creq("GET", "/w/"+wsAid+"/secret/path/x.go?folder=%2Fwork%2Fprivate"))
	serve(r.g, creq("GET", "/w/"+wsAid+"/", without(HeaderGate)))
	serve(r.g, creq("GET", "/w/"+wsBid+"/", func(rq *http.Request) { rq.Host = "nope.example.test" }))
	var allowed, refused int
	for _, a := range r.lines() {
		raw := fmt.Sprintf("%+v", a)
		for _, bad := range []string{"secret/path", "private", "x.go", "folder", sockA, sockB} {
			if strings.Contains(raw, bad) {
				t.Errorf("a journal line carries %q: %s", bad, raw)
			}
		}
		switch a.Outcome {
		case "allowed":
			allowed++
			if a.Route != codeRouteTemplate || a.SessionID != wsAid || a.Operator != testUser {
				t.Errorf("allowed line %+v", a)
			}
		case "refused":
			refused++
			if strings.Contains(raw, wsAid) || strings.Contains(raw, wsBid) || a.Operator != "" || a.SessionID != "" {
				t.Errorf("a refusal carries an operator or a workspace: %+v", a)
			}
		}
	}
	if allowed != 1 || refused != 2 {
		t.Errorf("allowed %d refused %d", allowed, refused)
	}
}

func TestTheCodeSurfaceIsOptInAndItsConfigurationIsStrict(t *testing.T) {
	up := &fakeUpstream{}
	base := func() Options {
		return Options{Hosts: []string{testHost}, Secret: []byte(testSecret), Identity: Identity{User: testUser, Email: testEmail}, Transport: up}
	}
	tg := &fakeTargets{}
	for name, c := range map[string]*CodeOptions{
		"no hosts":           {Targets: tg},
		"no targets":         {Hosts: []string{codeHost}},
		"the console's host": {Hosts: []string{testHost}, Targets: tg},
		"an invalid host":    {Hosts: []string{"*.example.test"}, Targets: tg},
		"a host with a port": {Hosts: []string{codeHost + ":443"}, Targets: tg},
		"an upper-case host": {Hosts: []string{"Code.example.test"}, Targets: tg},
	} {
		o := base()
		o.Code = c
		if _, err := NewGate(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	o := base()
	o.Code = &CodeOptions{Hosts: []string{codeHost}, Targets: tg}
	if _, err := NewGate(o); err != nil {
		t.Errorf("a valid code surface: %v", err)
	}
	// without the option the code host is just an unknown host
	g, up2, _ := newGate(t)
	if w := serve(g, creq("GET", "/w/"+wsAid+"/")); w.Code == 200 || up2.count() != 0 {
		t.Errorf("no code surface: status %d, %d upstream", w.Code, up2.count())
	}
}

// The route of the code surface is one template; the dashboard's route table is untouched (the exact-route pin of routes_test.go still holds).
func TestTheCodeRouteIsOneTemplateAndNotInTheDashboardTable(t *testing.T) {
	if codeRouteTemplate != "/w/{workspace}/{path}" {
		t.Errorf("template %q", codeRouteTemplate)
	}
	exact, prefixes := routeTemplates()
	for _, p := range append(exact, prefixes...) {
		if strings.HasPrefix(p, "/w/") || strings.Contains(p, "{workspace}") {
			t.Errorf("the dashboard table names %q", p)
		}
	}
}

// ---- over a real Unix socket: the WebSocket upgrade --------------------------------------------------------------------------------------------------------------------------

func shortSock(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "cg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return filepath.Join(d, "c.sock")
}

func TestAWebSocketUpgradeReachesTheWorkspacesSocketAndBytesFlowBothWays(t *testing.T) {
	sock := shortSock(t)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var seen struct {
		sync.Mutex
		hdr http.Header
		url string
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Lock()
		seen.hdr, seen.url = r.Header.Clone(), r.URL.String()
		seen.Unlock()
		hj, ok := w.(http.Hijacker)
		if !ok {
			return
		}
		c, rw, _ := hj.Hijack()
		defer c.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
		_ = rw.Flush()
		b := make([]byte, 5)
		if _, err := io.ReadFull(rw, b); err == nil {
			_, _ = rw.Write([]byte("echo:" + string(b)))
			_ = rw.Flush()
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()
	tg := &fakeTargets{known: map[string]string{wsAid: sock}}
	g, _, _ := newGate(t, func(o *Options) { o.Code = &CodeOptions{Hosts: []string{codeHost}, Targets: tg} })
	front := httptest.NewServer(g)
	defer front.Close()
	c, err := net.Dial("tcp", strings.TrimPrefix(front.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	fmt.Fprintf(c, "GET /w/%s/stable-x/?reconnectionToken=1 HTTP/1.1\r\nHost: %s\r\nOrigin: https://%s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n%s: %s\r\n%s: %s\r\n%s: %s\r\nCookie: a=b\r\n\r\n",
		wsAid, codeHost, codeHost, HeaderGate, testSecret, HeaderUser, testUser, HeaderEmail, testEmail)
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 101 {
		t.Fatalf("status %d, want 101", resp.StatusCode)
	}
	_, _ = c.Write([]byte("hello"))
	got := make([]byte, 10)
	if _, err := io.ReadFull(br, got); err != nil || string(got) != "echo:hello" {
		t.Fatalf("read %q, %v", got, err)
	}
	seen.Lock()
	defer seen.Unlock()
	if seen.hdr.Get("Sec-Websocket-Key") == "" || !strings.EqualFold(seen.hdr.Get("Upgrade"), "websocket") || seen.url != "/stable-x/?reconnectionToken=1" {
		t.Errorf("upstream saw upgrade %q key %q url %q", seen.hdr.Get("Upgrade"), seen.hdr.Get("Sec-Websocket-Key"), seen.url)
	}
	for _, h := range []string{HeaderGate, HeaderUser, HeaderEmail, "Cookie"} {
		if seen.hdr.Get(h) != "" {
			t.Errorf("the upstream got %s", h)
		}
	}
	if errors.Is(nil, nil) && len(tg.questions()) == 0 {
		t.Error("the record was not asked")
	}
}

// ---- the record --------------------------------------------------------------------------------------------------------------------------------------------------------

type fakeRecords struct {
	mu   sync.Mutex
	recs []TargetRecord
	err  error
	n    int
}

func (f *fakeRecords) Records(context.Context) ([]TargetRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n++
	return f.recs, f.err
}

func okSocket(string) (SocketInfo, error) { return SocketInfo{IsSocket: true, UID: 1000}, nil }

func TestTheRecordResolvesARunningCodeServerWorkspaceToItsOwnSocketOnly(t *testing.T) {
	src := &fakeRecords{recs: []TargetRecord{
		{ID: wsAid, CodeServer: true, Running: true},
		{ID: wsBid, CodeServer: true, Running: false},
		{ID: "ws_" + strings.Repeat("c", 26), CodeServer: false, Running: true},
	}}
	var statted []string
	tg := NewRecordTargets("/var/lib/cirak/ws", 1000, src, func(p string) (SocketInfo, error) { statted = append(statted, p); return okSocket(p) })
	if s, ok := tg.Resolve(context.Background(), wsAid); !ok || s != "/var/lib/cirak/ws/"+wsAid+"/code.sock" {
		t.Fatalf("resolved %q %v", s, ok)
	}
	for _, id := range []string{wsBid, "ws_" + strings.Repeat("c", 26), "ws_" + strings.Repeat("d", 26)} {
		if s, ok := tg.Resolve(context.Background(), id); ok || s != "" {
			t.Errorf("%s resolved to %q", id, s)
		}
	}
	if len(statted) != 1 || statted[0] != "/var/lib/cirak/ws/"+wsAid+"/code.sock" {
		t.Errorf("the file system was asked about %v", statted)
	}
}

func TestTheRecordRefusesAnIdThatIsNotAnIdWithoutReadingIt(t *testing.T) {
	src := &fakeRecords{recs: []TargetRecord{{ID: wsAid, CodeServer: true, Running: true}}}
	tg := NewRecordTargets("/var/lib/cirak/ws", 1000, src, okSocket)
	for _, id := range []string{"", "../" + wsAid, wsAid + "/..", wsAid + "\x00", strings.ToUpper(wsAid), wsAid + " ", "/etc/passwd", wsAid[:10]} {
		if _, ok := tg.Resolve(context.Background(), id); ok {
			t.Errorf("%q resolved", id)
		}
	}
	if src.n != 0 {
		t.Errorf("the record was read %d time(s) for ids that are not ids", src.n)
	}
}

func TestTheSocketMustBeThePrivateOneOfTheBridgesUid(t *testing.T) {
	src := &fakeRecords{recs: []TargetRecord{{ID: wsAid, CodeServer: true, Running: true}}}
	for name, st := range map[string]func(string) (SocketInfo, error){
		"a link":       func(string) (SocketInfo, error) { return SocketInfo{IsSocket: true, IsLink: true, UID: 1000}, nil },
		"not a socket": func(string) (SocketInfo, error) { return SocketInfo{UID: 1000}, nil },
		"another uid":  func(string) (SocketInfo, error) { return SocketInfo{IsSocket: true, UID: 1001}, nil },
		"root's":       func(string) (SocketInfo, error) { return SocketInfo{IsSocket: true, UID: 0}, nil },
		"missing":      func(string) (SocketInfo, error) { return SocketInfo{}, os.ErrNotExist },
	} {
		if _, ok := NewRecordTargets("/var/lib/cirak/ws", 1000, src, st).Resolve(context.Background(), wsAid); ok {
			t.Errorf("%s: resolved", name)
		}
	}
	// a record that cannot be read, and a state directory that is not a clean absolute path
	if _, ok := NewRecordTargets("/var/lib/cirak/ws", 1000, &fakeRecords{err: errors.New("x")}, okSocket).Resolve(context.Background(), wsAid); ok {
		t.Error("an unreadable record resolved")
	}
	for _, dir := range []string{"", "ws", "/var/lib/../cirak", "/var/lib/cirak/", "/"} {
		if _, ok := NewRecordTargets(dir, 1000, src, okSocket).Resolve(context.Background(), wsAid); ok {
			t.Errorf("state dir %q accepted", dir)
		}
	}
	if _, ok := NewRecordTargets("/var/lib/cirak/ws", 0, src, okSocket).Resolve(context.Background(), wsAid); ok {
		t.Error("uid 0 accepted")
	}
}

// ---- the deep link -----------------------------------------------------------------------------------------------------------------------------------------------------

func TestTheWorkspaceDeepLinkIsBuiltFromAnAdmittedIdOnly(t *testing.T) {
	c, err := ParseCodeLink("https://"+codeHost, []string{codeHost})
	if err != nil {
		t.Fatal(err)
	}
	got, ok := c.BuildWorkspace([]string{wsAid, wsBid}, wsAid)
	if !ok || got != "https://"+codeHost+"/w/"+wsAid+"/?folder=/work" {
		t.Fatalf("link %q %v", got, ok)
	}
	for name, id := range map[string]string{"not admitted": "ws_" + strings.Repeat("c", 26), "empty": "", "a path": "../" + wsAid, "upper": strings.ToUpper(wsAid), "query": wsAid + "?x=1", "short": "ws_a"} {
		if l, ok := c.BuildWorkspace([]string{wsAid, wsBid, "../" + wsAid, "ws_a", wsAid + "?x=1", ""}, id); ok {
			t.Errorf("%s: built %q", name, l)
		}
	}
	if _, ok := (CodeLink{}).BuildWorkspace([]string{wsAid}, wsAid); ok {
		t.Error("a disabled link built")
	}
	if l, _ := c.BuildWorkspace([]string{wsAid}, wsAid); strings.Contains(l, sockA) || strings.Contains(l, "sock") || strings.Contains(l, testSecret) {
		t.Errorf("the link carries a socket or a secret: %s", l)
	}
}

// The same table is in internal/workspace/codeid_test.go against workspace.ValidID: the two shapes cannot drift apart.
var idShapeCases = map[string]bool{
	"ws_" + strings.Repeat("a", 26): true, "ws_" + strings.Repeat("z", 26): true, "ws_" + strings.Repeat("2", 26): true, "ws_" + strings.Repeat("7", 26): true,
	"ws_" + strings.Repeat("a", 25): false, "ws_" + strings.Repeat("a", 27): false, "ws_" + strings.Repeat("1", 26): false, "ws_" + strings.Repeat("8", 26): false,
	"ws_" + strings.Repeat("A", 26): false, "WS_" + strings.Repeat("a", 26): false, "xs_" + strings.Repeat("a", 26): false, "": false, "ws_": false,
	"ws_" + strings.Repeat("a", 25) + "/": false, "ws_" + strings.Repeat("a", 25) + "\x00": false, "ws_" + strings.Repeat("a", 25) + " ": false, "../ws_" + strings.Repeat("a", 26): false,
	"ws_" + strings.Repeat("a", 25) + "é": false,
}

func TestTheWorkspaceIDShapeIsTheProvidersShape(t *testing.T) {
	for id, want := range idShapeCases {
		if got := isWorkspaceID(id); got != want {
			t.Errorf("isWorkspaceID(%q) = %v, want %v", id, got, want)
		}
	}
}

// D212: where the editor cannot open (the relay is off, the template has no editor) the address, opened anyway, says one sentence in the person's language and not "bad gateway".
func TestTheEditorThatCannotOpenSaysOneSentenceInsteadOfBadGateway(t *testing.T) {
	down := func(o *Options) {
		o.Code.Transport = func(string) http.RoundTripper {
			return roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("dial: no relay") })
		}
	}
	for _, c := range []struct {
		name   string
		mods   []func(*http.Request)
		method string
		page   bool
		want   string
	}{
		{"a page in English", []func(*http.Request){with("Accept", "text/html,application/xhtml+xml")}, "GET", true, "The editor is not set up for this workspace."},
		{"a HEAD of a page has the status and no body", []func(*http.Request){with("Accept", "text/html")}, "HEAD", false, ""},
		{"a script file is not a page", []func(*http.Request){with("Accept", "*/*")}, "GET", false, ""},
		{"no Accept is not a page", nil, "GET", false, ""},
		{"two Accept headers are not a page", []func(*http.Request){add("Accept", "text/html"), add("Accept", "text/html")}, "GET", false, ""},
		{"a POST is not a page", []func(*http.Request){with("Accept", "text/html"), origin("https://" + codeHost), body("x")}, "POST", false, ""},
		{"a websocket upgrade is not a page", []func(*http.Request){with("Accept", "text/html"), with("Upgrade", "websocket"), with("Connection", "Upgrade"), origin("https://" + codeHost)}, "GET", false, ""},
	} {
		r := newCodeRig(t, down)
		w := serve(r.g, creq(c.method, "/w/"+wsAid+"/?folder=%2Fwork", c.mods...))
		if w.Code != http.StatusBadGateway {
			t.Errorf("%s: status %d, want 502", c.name, w.Code)
		}
		b := w.Body.String()
		if c.page {
			if !strings.Contains(b, c.want) || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") || strings.Contains(strings.ToLower(b), "bad gateway") || strings.Contains(b, "no relay") {
				t.Errorf("%s: %q (%s)", c.name, b, w.Header().Get("Content-Type"))
			}
			if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'") || w.Header().Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s: the page lacks the code surface's security headers: %v", c.name, w.Header())
			}
		} else if c.method == "HEAD" {
			if b != "" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
				t.Errorf("%s: body %q type %q", c.name, b, w.Header().Get("Content-Type"))
			}
		} else if strings.TrimSpace(b) != "bad gateway" {
			t.Errorf("%s: %q, want the plain bad gateway", c.name, b)
		}
	}
}
