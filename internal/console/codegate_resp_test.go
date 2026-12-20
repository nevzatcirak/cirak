package console

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Review #1426 P2-1 and #1427 P2-1: the response of a workspace process reaches the browser on the SHARED code origin, so it is an allow-list, never a deny-list.

func hostile() http.Header {
	return http.Header{
		"Content-Type": {"text/html"}, "Etag": {`"v1"`}, "Last-Modified": {"Mon, 02 Jan 2006 15:04:05 GMT"}, "Vary": {"Accept-Encoding"}, "Content-Language": {"en"},
		"Set-Cookie": {"planted=1"}, "Set-Cookie2": {"planted=2"}, "Server": {"code-server"},
		"Service-Worker-Allowed": {"/"}, "Clear-Site-Data": {`"*"`}, "Strict-Transport-Security": {"max-age=0"},
		"Refresh": {"0;url=https://evil.example/"}, "Content-Security-Policy": {"default-src *"}, "Content-Security-Policy-Report-Only": {"default-src *"},
		"X-Frame-Options": {"ALLOWALL"}, "Alt-Svc": {`h3=":443"`}, "Link": {"<https://evil.example/>; rel=preload"}, "Access-Control-Allow-Origin": {"*"},
		"Access-Control-Allow-Credentials": {"true"}, "Content-Disposition": {"attachment; filename=x"}, "Report-To": {"x"}, "Nel": {"x"}, "Public-Key-Pins": {"x"},
		"Cross-Origin-Opener-Policy": {"unsafe-none"}, "Cross-Origin-Resource-Policy": {"cross-origin"}, "Permissions-Policy": {"camera=*"}, "X-Powered-By": {"x"},
		"X-Anything": {"x"}, "Cache-Control": {"public, max-age=600"}, "Referrer-Policy": {"unsafe-url"}, "X-Content-Type-Options": {"sniff"},
		"Connection": {"keep-alive"}, "Upgrade": {"h2c"}, "Sec-Websocket-Accept": {"x"},
	}
}

func serveHostile(t *testing.T, status int, h http.Header, target string) *httptest.ResponseRecorder {
	t.Helper()
	r := newCodeRig(t)
	r.up.resp = func(q *http.Request) *http.Response {
		return &http.Response{StatusCode: status, Header: h.Clone(), Body: io.NopCloser(strings.NewReader("editor")), Request: q}
	}
	return serve(r.g, creq("GET", target))
}

func TestOnlyTheAllowedResponseHeadersOfAWorkspaceReachTheBrowser(t *testing.T) {
	w := serveHostile(t, 200, hostile(), "/w/"+wsAid+"/")
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	got := w.Result().Header
	for _, k := range []string{"Content-Type", "Etag", "Last-Modified", "Vary", "Content-Language"} {
		if len(got.Values(k)) != 1 {
			t.Errorf("%s: %v, an allowed header is kept", k, got.Values(k))
		}
	}
	allowed := map[string]bool{"Content-Type": true, "Etag": true, "Last-Modified": true, "Vary": true, "Content-Language": true, "Content-Length": true, "Date": true,
		"Cache-Control": true, "Referrer-Policy": true, "X-Content-Type-Options": true, "Content-Security-Policy": true}
	for k := range got {
		if !allowed[k] {
			t.Errorf("%s reached the shared code origin: %v", k, got.Values(k))
		}
	}
	if v := got.Values("Content-Security-Policy"); len(v) != 1 || v[0] != "frame-ancestors 'self'" {
		t.Errorf("Content-Security-Policy %v, want exactly the gate's frame-ancestors", v)
	}
	for k, want := range map[string]string{"Cache-Control": "no-store", "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff"} {
		if v := got.Values(k); len(v) != 1 || v[0] != want {
			t.Errorf("%s %v, want %q once", k, v, want)
		}
	}
}

func TestALocationReachesTheBrowserOnlyAsARelativePathOrTheSameCodeHost(t *testing.T) {
	for loc, keep := range map[string]bool{
		"./?folder=/work": true, "/w/" + wsAid + "/login": true, "login": true, "https://" + codeHost + "/w/" + wsAid + "/": true,
		"https://evil.example/x": false, "//evil.example/x": false, "http://" + codeHost + "/": false, "javascript:alert(1)": false, `/\evil.example`: false,
		"https://" + codeHost + ".evil.example/": false, "https://user@" + codeHost + "/": false, "": false,
	} {
		h := http.Header{"Content-Type": {"text/html"}, "Location": {loc}}
		w := serveHostile(t, 302, h, "/w/"+wsAid+"/")
		got := w.Result().Header.Get("Location")
		if keep && got != loc {
			t.Errorf("Location %q was not kept: %q", loc, got)
		}
		if !keep && got != "" {
			t.Errorf("Location %q reached the browser as %q", loc, got)
		}
	}
	// a Location on a response that is not a redirect or a creation is not forwarded
	if got := serveHostile(t, 200, http.Header{"Location": {"/x"}}, "/w/"+wsAid+"/").Result().Header.Get("Location"); got != "" {
		t.Errorf("a Location on a 200 reached the browser: %q", got)
	}
}

func TestTheGatesOwnErrorResponseCarriesTheFrameProtectionToo(t *testing.T) {
	r := newCodeRig(t)
	r.up.resp = nil
	r.g.code.transport = func(string) http.RoundTripper {
		return roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, io.ErrUnexpectedEOF })
	}
	w := serve(r.g, creq("GET", "/w/"+wsAid+"/"))
	if w.Code != 502 {
		t.Fatalf("status %d", w.Code)
	}
	if v := w.Result().Header.Values("Content-Security-Policy"); len(v) != 1 || v[0] != "frame-ancestors 'self'" {
		t.Errorf("Content-Security-Policy %v", v)
	}
}

// The 101 of a WebSocket keeps exactly the handshake headers and nothing else the workspace sent.
func TestACodeUpgradeResponseKeepsOnlyTheHandshakeHeaders(t *testing.T) {
	h := http.Header{"Connection": {"Upgrade"}, "Upgrade": {"websocket"}, "Sec-Websocket-Accept": {"abc"}, "Sec-Websocket-Protocol": {"p"}, "Sec-Websocket-Extensions": {"permessage-deflate"},
		"Set-Cookie": {"x=1"}, "Service-Worker-Allowed": {"/"}, "Clear-Site-Data": {`"*"`}, "X-Anything": {"x"}}
	cleanCodeResponse(h, http.StatusSwitchingProtocols, codeHost)
	for _, k := range []string{"Connection", "Upgrade", "Sec-Websocket-Accept", "Sec-Websocket-Protocol", "Sec-Websocket-Extensions"} {
		if h.Get(k) == "" {
			t.Errorf("%s was dropped from a 101", k)
		}
	}
	for _, k := range []string{"Set-Cookie", "Service-Worker-Allowed", "Clear-Site-Data", "X-Anything"} {
		if h.Get(k) != "" {
			t.Errorf("%s survived on a 101", k)
		}
	}
	// a plain response never keeps the protocol-switch headers
	p := http.Header{"Connection": {"Upgrade"}, "Upgrade": {"h2c"}, "Sec-Websocket-Accept": {"abc"}}
	cleanCodeResponse(p, 200, codeHost)
	if len(p.Values("Connection"))+len(p.Values("Upgrade"))+len(p.Values("Sec-Websocket-Accept")) != 0 {
		t.Errorf("handshake headers on a 200: %v", p)
	}
}

// ---- the P3 test gaps of #1426 P3-3 and #1427 2 ----

func TestAGetWithABodyOnTheCodeRouteIsRefusedBeforeTheRecord(t *testing.T) {
	r := newCodeRig(t)
	for _, m := range []string{"GET", "HEAD"} {
		if w := serve(r.g, creq(m, "/w/"+wsAid+"/", body("x"))); w.Code != 400 {
			t.Errorf("%s with a body: status %d, want 400", m, w.Code)
		}
	}
	if r.up.count() != 0 || len(r.tg.questions()) != 0 {
		t.Errorf("a refused body reached the record (%v) or the workspace (%d)", r.tg.questions(), r.up.count())
	}
}

func TestAClientHeaderWithALineBreakOrNULIsNeverForwarded(t *testing.T) {
	for _, v := range []string{"a\r\nX-Evil: 1", "a\nb", "a\x00b", "a\rb"} {
		r := newCodeRig(t)
		q := creq("GET", "/w/"+wsAid+"/")
		q.Header["User-Agent"] = []string{v}
		serve(r.g, q)
		for _, got := range r.up.last(t).Header.Values("User-Agent") {
			if got != "" { // the reverse proxy sends an empty User-Agent when none was forwarded
				t.Errorf("User-Agent %q was forwarded as %q", v, got)
			}
		}
		if r.up.last(t).Header.Get("X-Evil") != "" {
			t.Errorf("a header was injected through %q", v)
		}
	}
}

func TestTheSocketTransportKeepsNothingIdleAndNeverCompresses(t *testing.T) {
	tr, ok := codeSocketTransport("/nonexistent").(*http.Transport)
	if !ok {
		t.Fatal("the code transport is not an *http.Transport")
	}
	if !tr.DisableKeepAlives || !tr.DisableCompression || tr.ResponseHeaderTimeout <= 0 {
		t.Errorf("keep-alives disabled %v, compression disabled %v, header timeout %v", tr.DisableKeepAlives, tr.DisableCompression, tr.ResponseHeaderTimeout)
	}
}

// A trailer is a header that arrives after the body: the allow-list would not see it, so none is passed on.
func TestAWorkspaceResponseTrailerIsNotPassedOn(t *testing.T) {
	r := newCodeRig(t)
	r.up.resp = func(q *http.Request) *http.Response {
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/plain"}, "Trailer": {"Set-Cookie"}}, Trailer: http.Header{"Set-Cookie": {"planted=1"}, "Clear-Site-Data": {`"*"`}},
			Body: io.NopCloser(strings.NewReader("editor")), Request: q}
	}
	w := serve(r.g, creq("GET", "/w/"+wsAid+"/"))
	for k := range w.Header() {
		if strings.Contains(strings.ToLower(k), "set-cookie") || strings.Contains(strings.ToLower(k), "clear-site-data") || strings.EqualFold(k, "Trailer") {
			t.Errorf("a trailer or its announcement reached the browser: %s", k)
		}
	}
	if len(w.Result().Trailer) != 0 {
		t.Errorf("trailers %v", w.Result().Trailer)
	}
}
