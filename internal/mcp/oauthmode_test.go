package mcp

import (
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-039 S0 (task #1219, D75): the server in the three auth modes. The metadata documents exist only in both and oauth; bearer is today's server.

const staticToken = "0123456789abcdef0123456789abcdef0123456789abcdef"

type authFixture struct {
	s   *Server
	ts  *httptest.Server
	rem *security.Remote
}

func newAuth(t *testing.T, mode security.AuthMode, token string) *authFixture {
	t.Helper()
	s := &Server{Token: token}
	ts := httptest.NewTLSServer(s)
	t.Cleanup(ts.Close)
	exp := time.Now().Add(time.Hour)
	if mode == security.ModeOAuth {
		exp = time.Time{}
	}
	rem, err := security.NewRemoteWithMode(ts.URL, "operator", exp, security.DefaultTokenMaxLifetime, mode)
	if err != nil {
		t.Fatal(err)
	}
	s.Remote = rem
	return &authFixture{s: s, ts: ts, rem: rem}
}

func (f *authFixture) do(t *testing.T, method, path, bearer, body string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequest(method, f.ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	c := f.ts.Client()
	if tr, ok := c.Transport.(*http.Transport); ok {
		tr.Proxy = nil
		tr.TLSClientConfig.MinVersion = tls.VersionTLS12
	}
	res, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, string(b)
}

func TestBearerModeIsTodaysServerByteForByte(t *testing.T) {
	f := newAuth(t, security.ModeBearer, staticToken)
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server", "/authorize", "/token"} {
		code, h, body := f.do(t, "GET", path, "", "")
		if code != 400 || strings.TrimSpace(body) != "remote request denied" || h.Get("Cache-Control") != "no-store" {
			t.Errorf("bearer GET %s: %d %q %q", path, code, body, h.Get("Cache-Control"))
		}
	}
	code, h, body := f.do(t, "POST", "/mcp", "", "{}")
	if code != 401 || h.Get("WWW-Authenticate") != `Bearer realm="cirak"` || strings.TrimSpace(body) != "unauthorized" {
		t.Errorf("bearer without a token: %d %q %q", code, h.Get("WWW-Authenticate"), body)
	}
	if code, _, _ = f.do(t, "POST", "/mcp", "wrong-token-wrong-token-wrong-token-xx", "{}"); code != 401 {
		t.Errorf("a wrong token: %d", code)
	}
	if code, _, body = f.do(t, "POST", "/mcp", staticToken, "not json"); code != 400 || !strings.Contains(body, "invalid JSON body") {
		t.Errorf("the right token reaches the body check: %d %q", code, body)
	}
	empty := newAuth(t, security.ModeBearer, "")
	if code, _, body = empty.do(t, "POST", "/mcp", staticToken, "{}"); code != 500 || !strings.Contains(body, "server misconfigured") {
		t.Errorf("bearer with no token stays a 500: %d %q", code, body)
	}
}

func TestOAuthModesServeTheTwoDocuments(t *testing.T) {
	for _, mode := range []security.AuthMode{security.ModeBoth, security.ModeOAuth} {
		f := newAuth(t, mode, staticToken)
		for path, want := range map[string][]byte{
			"/.well-known/oauth-protected-resource":   security.ProtectedResourceMetadata(f.ts.URL),
			"/.well-known/oauth-authorization-server": security.AuthorizationServerMetadata(f.ts.URL),
		} {
			code, h, body := f.do(t, "GET", path, "", "")
			if code != 200 || body != string(want) {
				t.Errorf("%s GET %s: %d %q", mode, path, code, body)
			}
			if !strings.HasPrefix(h.Get("Content-Type"), "application/json") || h.Get("Cache-Control") != "no-store" || h.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("%s GET %s: headers %v", mode, path, h)
			}
			// no credential is needed or looked at for a public document
			if code, _, _ = f.do(t, "GET", path, "garbage", ""); code != 200 {
				t.Errorf("%s GET %s with a bad bearer: %d", mode, path, code)
			}
			// GET only
			for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
				code, h, _ := f.do(t, m, path, "", "{}")
				if code != 405 || h.Get("Allow") != "GET" {
					t.Errorf("%s %s %s: %d Allow %q", mode, m, path, code, h.Get("Allow"))
				}
			}
		}
	}
}

// S2 and S3 build /authorize and /token; the boundary admits them already, and until they exist they answer 404 (not the boundary's 400).
func TestTheAuthorizeAndTokenPathsAreAdmittedButNotBuiltYet(t *testing.T) {
	for _, mode := range []security.AuthMode{security.ModeBoth, security.ModeOAuth} {
		f := newAuth(t, mode, staticToken)
		for _, c := range []struct{ method, path string }{{"GET", "/authorize?client_id=a"}, {"POST", "/authorize"}, {"POST", "/token"}, {"GET", "/token"}} {
			if code, _, _ := f.do(t, c.method, c.path, "", "{}"); code != 404 {
				t.Errorf("%s %s %s: %d, want 404 (admitted, not built)", mode, c.method, c.path, code)
			}
		}
		if code, _, _ := f.do(t, "GET", "/other", "", ""); code != 400 {
			t.Errorf("%s /other: %d, want 400", mode, code)
		}
	}
}

func TestTheChallengeNamesTheResourceMetadata(t *testing.T) {
	for _, mode := range []security.AuthMode{security.ModeBoth, security.ModeOAuth} {
		f := newAuth(t, mode, staticToken)
		want := `Bearer realm="cirak", resource_metadata="` + f.ts.URL + `/.well-known/oauth-protected-resource"`
		for _, tok := range []string{"", "wrong-token-wrong-token-wrong-token-xx"} {
			code, h, _ := f.do(t, "POST", "/mcp", tok, "{}")
			if code != 401 || h.Get("WWW-Authenticate") != want {
				t.Errorf("%s token %q: %d %q, want %q", mode, tok, code, h.Get("WWW-Authenticate"), want)
			}
		}
	}
}

// Section 5.1, row "An empty static token answers 500": in oauth the empty static token is the normal state: 401, never 500.
func TestOAuthModeWithNoStaticTokenAnswers401Not500(t *testing.T) {
	f := newAuth(t, security.ModeOAuth, "")
	code, h, _ := f.do(t, "POST", "/mcp", "", "{}")
	if code != 401 || !strings.Contains(h.Get("WWW-Authenticate"), "resource_metadata=") {
		t.Fatalf("%d %q", code, h.Get("WWW-Authenticate"))
	}
	// the static token is refused in oauth mode even when the process has one
	g := newAuth(t, security.ModeOAuth, staticToken)
	if code, _, _ = g.do(t, "POST", "/mcp", staticToken, "{}"); code != 401 {
		t.Fatalf("the static token was accepted in oauth mode: %d", code)
	}
	// both and bearer keep the 500 for a missing static token
	b := newAuth(t, security.ModeBoth, "")
	if code, _, _ = b.do(t, "POST", "/mcp", staticToken, "{}"); code != 500 {
		t.Fatalf("both with no static token: %d, want 500", code)
	}
}

func TestBothAcceptsTheStaticTokenUntilItLapses(t *testing.T) {
	f := newAuth(t, security.ModeBoth, staticToken)
	if code, _, body := f.do(t, "POST", "/mcp", staticToken, "not json"); code != 400 || !strings.Contains(body, "invalid JSON body") {
		t.Fatalf("the static token in both mode: %d %q", code, body)
	}
	f.rem.SetStaticExpiryForTesting(time.Now().Add(-time.Second))
	code, h, _ := f.do(t, "POST", "/mcp", staticToken, "{}")
	if code != 401 || !strings.Contains(h.Get("WWW-Authenticate"), `error="invalid_token"`) || !strings.Contains(h.Get("WWW-Authenticate"), "resource_metadata=") {
		t.Fatalf("a lapsed static token: %d %q", code, h.Get("WWW-Authenticate"))
	}
	// the lapse stops only the static token: the documents and the OAuth paths still answer
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"} {
		if code, _, _ := f.do(t, "GET", path, "", ""); code != 200 {
			t.Errorf("%s after the static expiry: %d", path, code)
		}
	}
	if code, _, _ := f.do(t, "POST", "/token", "", "{}"); code != 404 {
		t.Errorf("/token after the static expiry: %d, want 404 (admitted, not built)", code)
	}
	// and a bearer remote that lapsed still refuses everything with 401 as today
	b := newAuth(t, security.ModeBearer, staticToken)
	b.rem.SetStaticExpiryForTesting(time.Now().Add(-time.Second))
	if code, _, _ := b.do(t, "POST", "/mcp", staticToken, "{}"); code != 401 {
		t.Errorf("bearer after the expiry: %d", code)
	}
}

// Review #1230 P3-1: the guard `mode != bearer` before serveOAuthPath is not redundant. A Server in local mode has no Remote, and the production mux hands it /mcp only today
// but a mux that mounts "/" must never push another path into the OAuth dispatcher (a nil Remote would be dereferenced, and bearer mode would answer 404 where it answers
// 401). Pinned directly on ServeHTTP.
func TestALocalOrBearerServerNeverRunsTheOAuthDispatcher(t *testing.T) {
	local := &Server{Token: strings.Repeat("t", 32)}
	for _, p := range []string{"/other", "/authorize", "/token", "/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server"} {
		rec := httptest.NewRecorder()
		local.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != 401 || rec.Header().Get("WWW-Authenticate") != `Bearer realm="cirak"` || rec.Body.String() == "404 page not found\n" {
			t.Errorf("local %s: %d %q", p, rec.Code, rec.Header().Get("WWW-Authenticate"))
		}
	}
}
