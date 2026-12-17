package security

import (
	"bytes"
	"crypto/tls"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// ADR-039 S0 (task #1219, D75): auth.mode and the boundary rows of section 5.1 that belong to S0. The bearer mode is today's behaviour byte for byte; the other two
// admit the OAuth paths, a query only on GET /authorize, and move the static token's expiry gate off every other path.

const origin = "https://bridge.example"

func remoteIn(t *testing.T, mode AuthMode) *Remote {
	t.Helper()
	exp := time.Now().Add(time.Hour)
	if mode == ModeOAuth {
		exp = time.Time{}
	}
	p, err := NewRemoteWithMode(origin, "operator", exp, DefaultTokenMaxLifetime, mode)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func request(method, path, query string) *http.Request {
	r := httptest.NewRequest(method, origin+path, nil)
	r.URL.RawQuery = query
	r.TLS = &tls.ConnectionState{}
	return r
}

func check(p *Remote, r *http.Request) (bool, int) {
	w := httptest.NewRecorder()
	ok := p.Check(w, r)
	return ok, w.Code
}

func TestParseAuthMode(t *testing.T) {
	for in, want := range map[string]AuthMode{"": ModeBearer, "bearer": ModeBearer, "both": ModeBoth, "oauth": ModeOAuth} {
		got, err := ParseAuthMode(in)
		if err != nil || got != want {
			t.Errorf("ParseAuthMode(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"OAuth", "BEARER", "Both", "yes", "0", "oauth ", " bearer", "bearer,oauth", "none", "oauth2", "\x00"} {
		if got, err := ParseAuthMode(in); err == nil {
			t.Errorf("ParseAuthMode(%q) = %q, nil: a typo must not silently pick a mode", in, got)
		}
	}
}

// The default is bearer, and a Remote made the old way is a bearer Remote.
func TestARemoteMadeTheOldWayIsABearerRemote(t *testing.T) {
	p, err := NewRemote(origin, "operator", time.Now().Add(time.Hour))
	if err != nil || p.Mode() != ModeBearer {
		t.Fatalf("%v %q", err, p.Mode())
	}
}

// Section 5.1, row "Every path but /mcp is refused": in bearer mode the new paths stay 400, byte for byte as today.
func TestBearerModeServesNoNewPath(t *testing.T) {
	p := remoteIn(t, ModeBearer)
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-authorization-server", "/authorize", "/token", "/other", "/mcp/", "/", ""} {
		for _, m := range []string{"GET", "POST"} {
			ok, code := check(p, request(m, path, ""))
			if ok || code != http.StatusBadRequest {
				t.Errorf("bearer %s %q: ok %v code %d, want a refusal with 400", m, path, ok, code)
			}
		}
	}
	if ok, code := check(p, request("POST", "/mcp", "")); !ok || code != 200 {
		t.Errorf("bearer POST /mcp: %v %d", ok, code)
	}
	if ok, code := check(p, request("GET", "/authorize", "client_id=x")); ok || code != http.StatusBadRequest {
		t.Errorf("bearer GET /authorize?client_id=x: %v %d", ok, code)
	}
}

func TestOAuthModesAdmitTheOAuthPathsAndNothingElse(t *testing.T) {
	for _, mode := range []AuthMode{ModeBoth, ModeOAuth} {
		p := remoteIn(t, mode)
		for _, c := range []struct{ method, path string }{
			{"POST", "/mcp"}, {"GET", "/mcp"},
			{"GET", "/.well-known/oauth-protected-resource"}, {"GET", "/.well-known/oauth-authorization-server"},
			{"GET", "/authorize"}, {"POST", "/authorize"}, {"POST", "/token"},
		} {
			if ok, code := check(p, request(c.method, c.path, "")); !ok || code != 200 {
				t.Errorf("%s %s %s: ok %v code %d, want admitted", mode, c.method, c.path, ok, code)
			}
		}
		for _, path := range []string{"/other", "/mcp/", "/authorize/", "/token/", "/.well-known/", "/.well-known/oauth-protected-resource/mcp", "/.well-known/openid-configuration",
			"/.well-known/oauth-authorization-server/", "//token", "/Authorize", "/TOKEN", "/token%2f", "/%61uthorize", "/", ""} {
			if ok, code := check(p, request("GET", path, "")); ok || code != http.StatusBadRequest {
				t.Errorf("%s GET %q: ok %v code %d, want 400", mode, path, ok, code)
			}
		}
	}
}

// Section 5.1, row "Any query string is refused": admitted only on GET /authorize with the known parameters, each once, size-bounded.
func TestAQueryIsAdmittedOnlyOnGetAuthorize(t *testing.T) {
	known := "response_type=code&client_id=abc&redirect_uri=https%3A%2F%2Fclaude.ai%2Fapi%2Fmcp%2Fauth_callback&code_challenge=xyz&code_challenge_method=S256&resource=https%3A%2F%2Fbridge.example%2Fmcp&state=s+1%2F2&scope=offline_access"
	for _, mode := range []AuthMode{ModeBoth, ModeOAuth} {
		p := remoteIn(t, mode)
		if ok, code := check(p, request("GET", "/authorize", known)); !ok {
			t.Errorf("%s: GET /authorize with the known parameters: %d", mode, code)
		}
		for _, c := range []struct{ name, method, path, query string }{
			{"a query on /mcp", "POST", "/mcp", "access_token=x"},
			{"a query on GET /mcp", "GET", "/mcp", "a=b"},
			{"a query on /token", "POST", "/token", "grant_type=authorization_code"},
			{"a query on the PRM document", "GET", "/.well-known/oauth-protected-resource", "a=b"},
			{"a query on the AS document", "GET", "/.well-known/oauth-authorization-server", "a=b"},
			{"a query on the consent POST", "POST", "/authorize", "client_id=abc"},
			{"a bare question mark on /mcp", "POST", "/mcp", "?"},
			{"a repeated parameter", "GET", "/authorize", "client_id=a&client_id=b"},
			{"a repeated parameter, different case of value", "GET", "/authorize", "state=a&state=a"},
			{"an unknown parameter", "GET", "/authorize", "client_id=a&evil=1"},
			{"a parameter name in another case", "GET", "/authorize", "Client_Id=a"},
			{"an escaped name of a known parameter used twice", "GET", "/authorize", "client_id=a&client%5Fid=b"},
			{"an empty name", "GET", "/authorize", "=a"},
			{"a bad escape", "GET", "/authorize", "state=%zz"},
			{"a semicolon separator", "GET", "/authorize", "client_id=a;state=b"},
			{"a query over the size bound", "GET", "/authorize", "state=" + strings.Repeat("a", 5000)},
			{"a query over the size bound made of small values", "GET", "/authorize", "state=" + strings.Repeat("a", 1000) + "&client_id=" + strings.Repeat("b", 1000) + "&redirect_uri=" + strings.Repeat("c", 1000) +
				"&code_challenge=" + strings.Repeat("d", 1000) + "&resource=" + strings.Repeat("e", 1000)},
			{"a value over the value bound", "GET", "/authorize", "state=" + strings.Repeat("a", 2100)},
		} {
			if ok, code := check(p, request(c.method, c.path, c.query)); ok || code != http.StatusBadRequest {
				t.Errorf("%s: %s: ok %v code %d, want 400", mode, c.name, ok, code)
			}
		}
	}
}

// Section 5.1, last row: Origin, Host and TLS are unchanged for every path.
func TestOriginHostAndTLSStayForTheNewPaths(t *testing.T) {
	for _, mode := range []AuthMode{ModeBoth, ModeOAuth} {
		p := remoteIn(t, mode)
		for _, c := range []struct{ method, path string }{{"GET", "/authorize"}, {"POST", "/authorize"}, {"POST", "/token"}, {"GET", "/.well-known/oauth-protected-resource"}, {"GET", "/.well-known/oauth-authorization-server"}} {
			r := request(c.method, c.path, "")
			r.Header.Set("Origin", "https://evil.example")
			if ok, code := check(p, r); ok || code != http.StatusForbidden {
				t.Errorf("%s %s %s: a foreign Origin: ok %v code %d", mode, c.method, c.path, ok, code)
			}
			r = request(c.method, c.path, "")
			r.Header.Add("Origin", origin)
			r.Header.Add("Origin", origin)
			if ok, code := check(p, r); ok || code != http.StatusForbidden {
				t.Errorf("%s %s %s: two Origin headers: ok %v code %d", mode, c.method, c.path, ok, code)
			}
			r = request(c.method, c.path, "")
			r.Host = "evil.example"
			if ok, code := check(p, r); ok || code != http.StatusForbidden {
				t.Errorf("%s %s %s: a second Host: ok %v code %d", mode, c.method, c.path, ok, code)
			}
			r = request(c.method, c.path, "")
			r.TLS = nil
			if ok, code := check(p, r); ok || code != http.StatusForbidden {
				t.Errorf("%s %s %s: plaintext: ok %v code %d", mode, c.method, c.path, ok, code)
			}
			r = request(c.method, c.path, "")
			r.Header.Set("Origin", origin) // absent or equal: equal passes
			if ok, _ := check(p, r); !ok {
				t.Errorf("%s %s %s: the configured Origin was refused", mode, c.method, c.path)
			}
		}
	}
}

// Section 5.1, row "After the static token's expiry every request gets 401": bearer keeps it; in both and oauth the gate is per credential kind, so a lapsed static token
// stops neither the OAuth endpoints nor the metadata documents (the static token itself is refused where it is checked, internal/mcp).
func TestTheExpiryGateIsPerCredentialKind(t *testing.T) {
	b := remoteIn(t, ModeBearer)
	b.expires = time.Now().Add(-time.Second)
	if ok, code := check(b, request("POST", "/mcp", "")); ok || code != http.StatusUnauthorized {
		t.Fatalf("bearer after the expiry: ok %v code %d, want 401 as today", ok, code)
	}
	both := remoteIn(t, ModeBoth)
	both.expires = time.Now().Add(-time.Second)
	if !both.StaticExpired() {
		t.Fatal("StaticExpired is false after the expiry")
	}
	for _, c := range []struct{ method, path string }{{"POST", "/mcp"}, {"GET", "/.well-known/oauth-protected-resource"}, {"GET", "/.well-known/oauth-authorization-server"}, {"GET", "/authorize"}, {"POST", "/authorize"}, {"POST", "/token"}} {
		if ok, code := check(both, request(c.method, c.path, "")); !ok || code != 200 {
			t.Errorf("both after the static expiry: %s %s: ok %v code %d, want admitted", c.method, c.path, ok, code)
		}
	}
	if b2 := remoteIn(t, ModeBearer); b2.StaticExpired() {
		t.Fatal("a fresh bearer remote reads as expired")
	}
	if remoteIn(t, ModeOAuth).StaticExpired() {
		t.Fatal("oauth has no static expiry")
	}
}

// Section 5.1, row "Startup needs a future static expiry": oauth does not; bearer and both do, as today.
func TestOnlyOAuthStartsWithoutAStaticExpiry(t *testing.T) {
	if _, err := NewRemoteWithMode(origin, "operator", time.Time{}, DefaultTokenMaxLifetime, ModeOAuth); err != nil {
		t.Fatalf("oauth without an expiry: %v", err)
	}
	if _, err := NewRemoteWithMode(origin, "operator", time.Now().Add(time.Hour), DefaultTokenMaxLifetime, ModeOAuth); err != nil {
		t.Fatalf("oauth with an expiry: %v", err)
	}
	for _, mode := range []AuthMode{ModeBearer, ModeBoth} {
		for _, exp := range []time.Time{{}, time.Now().Add(-time.Second), time.Now().Add(25 * time.Hour)} {
			if _, err := NewRemoteWithMode(origin, "operator", exp, DefaultTokenMaxLifetime, mode); err == nil {
				t.Errorf("%s accepted the expiry %v", mode, exp)
			}
		}
		if _, err := NewRemoteWithMode(origin, "operator", time.Now().Add(time.Hour), DefaultTokenMaxLifetime, mode); err != nil {
			t.Errorf("%s with a good expiry: %v", mode, err)
		}
	}
	// the origin and the principal are checked in every mode
	for _, mode := range []AuthMode{ModeBearer, ModeBoth, ModeOAuth} {
		for _, o := range []string{"http://bridge.example", "https://u:p@bridge.example", "https://bridge.example/", "https://bridge.example?", ""} {
			if _, err := NewRemoteWithMode(o, "operator", time.Now().Add(time.Hour), DefaultTokenMaxLifetime, mode); err == nil {
				t.Errorf("%s accepted the origin %q", mode, o)
			}
		}
		if _, err := NewRemoteWithMode(origin, "bad name", time.Now().Add(time.Hour), DefaultTokenMaxLifetime, mode); err == nil {
			t.Errorf("%s accepted a bad principal", mode)
		}
	}
	if _, err := NewRemoteWithMode(origin, "operator", time.Now().Add(time.Hour), DefaultTokenMaxLifetime, AuthMode("magic")); err == nil {
		t.Error("an unknown mode was accepted")
	}
}

func TestTheMetadataURLIsTheOriginAndTheWellKnownPath(t *testing.T) {
	if got := remoteIn(t, ModeBoth).MetadataURL(); got != origin+"/.well-known/oauth-protected-resource" {
		t.Fatalf("%q", got)
	}
}

// ADR-039 is ACCEPTED by D75; the status and the decided answers are in the text, and the contract says what changes.
func TestADR039IsAcceptedAndTheContractNamesTheModes(t *testing.T) {
	a, err := os.ReadFile("../../docs/adr/ADR-039-connector-oauth.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(a)
	head := s[:strings.Index(s, "\n## 1.")]
	for _, want := range []string{"Status: **ACCEPTED**", "D75"} {
		if !strings.Contains(head, want) {
			t.Errorf("the ADR header lacks %q", want)
		}
	}
	if strings.Contains(head, "Status: **PROPOSED**") {
		t.Error("the ADR is still PROPOSED")
	}
	nine := s[strings.Index(s, "## 9."):strings.Index(s, "## 10.")]
	for _, want := range []string{"Decided (D75", "pre-registered", "pairing code", "60 s"} {
		if !strings.Contains(nine, want) {
			t.Errorf("section 9 lacks %q", want)
		}
	}
	c, err := os.ReadFile("../../docs/CONTRACTS.md")
	if err != nil {
		t.Fatal(err)
	}
	cs := string(c)
	for _, want := range []string{"`auth.mode`", "`bearer`", "`oauth`", "`both`", "/.well-known/oauth-protected-resource", "mode-dependent", "ADR-039"} {
		if !strings.Contains(cs, want) {
			t.Errorf("CONTRACTS lacks %q", want)
		}
	}
}

// Review #1230 P3-2: in oauth there is no static token, so the startup line must not print a zero time as its expiry.
func TestTheStartupLineOfOAuthNamesNoStaticExpiry(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	for mode, wantExpiry := range map[AuthMode]bool{ModeBearer: true, ModeBoth: true, ModeOAuth: false} {
		buf.Reset()
		exp := time.Now().Add(time.Hour)
		if mode == ModeOAuth {
			exp = time.Time{}
		}
		r, err := NewRemoteWithMode("https://bridge.example", "operator", exp, 24*time.Hour, mode)
		if err != nil {
			t.Fatal(err)
		}
		r.LogConfig()
		out := buf.String()
		if strings.Contains(out, "0001-01-01") {
			t.Errorf("%s: a zero time was logged: %s", mode, out)
		}
		if got := strings.Contains(out, "token_expires"); got != wantExpiry {
			t.Errorf("%s: token_expires logged=%v, want %v: %s", mode, got, wantExpiry, out)
		}
		if mode != ModeBearer && !strings.Contains(out, "auth_mode="+string(mode)) {
			t.Errorf("%s: the mode is not logged: %s", mode, out)
		}
	}
}
