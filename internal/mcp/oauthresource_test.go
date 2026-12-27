package mcp

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/oauthstore"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-039 S4 (task #2190): /mcp takes an access token of the store in `oauth` and `both`; the expiry gate is per credential; a revoke needs no restart; the token never goes on.

func (f *tokFixture) accessToken(t *testing.T) (gid string, p oauthstore.Pair) {
	t.Helper()
	gid, p, err := f.st.NewGrant("operator", f.cid, cbURL, f.ts.URL+"/mcp")
	if err != nil {
		t.Fatal(err)
	}
	return gid, p
}

// passes reports whether a request got past authentication: the body check ("not json") is the next thing /mcp does, so 400 there means the credential was accepted.
func passes(code int) bool { return code == 400 }

func (f *tokFixture) mcp(t *testing.T, tok string) (int, http.Header, string) {
	t.Helper()
	return f.do(t, "POST", "/mcp", tok, "not json")
}

func invalidToken(h http.Header, f *tokFixture) bool {
	return h.Get("WWW-Authenticate") == `Bearer realm="cirak", error="invalid_token", resource_metadata="`+f.ts.URL+`/.well-known/oauth-protected-resource"`
}

func TestAValidAccessTokenIsAcceptedInOAuthAndBothModes(t *testing.T) {
	for _, mode := range []security.AuthMode{security.ModeOAuth, security.ModeBoth} {
		f := newTokFixture(t, mode)
		_, p := f.accessToken(t)
		if code, h, body := f.mcp(t, p.Access); !passes(code) {
			t.Errorf("%s: a valid access token: %d %q %v", mode, code, body, h)
		}
	}
}

func TestAnExpiredRevokedUnknownOrForeignAudienceAccessTokenGets401WithTheChallenge(t *testing.T) {
	for _, mode := range []security.AuthMode{security.ModeOAuth, security.ModeBoth} {
		f := newTokFixture(t, mode)
		_, live := f.accessToken(t)
		gidRev, revoked := f.accessToken(t)
		_, foreign, err := f.st.NewGrant("operator", f.cid, cbURL, "https://elsewhere.example/mcp")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.st.Revoke(gidRev); err != nil {
			t.Fatal(err)
		}
		cases := map[string]string{
			"revoked":          revoked.Access,
			"foreign audience": foreign.Access,
			"unknown":          "cat_" + strings.Repeat("a", 52),
			"refresh token":    live.Refresh,
		}
		for name, tok := range cases {
			code, h, _ := f.mcp(t, tok)
			if code != 401 {
				t.Errorf("%s %s: %d, want 401", mode, name, code)
			}
			if name != "refresh token" && !invalidToken(h, f) {
				t.Errorf("%s %s: challenge %q", mode, name, h.Get("WWW-Authenticate"))
			}
		}
		f.advance(oauthstore.AccessLife + time.Second)
		for _, tok := range []string{live.Access} {
			if code, h, _ := f.mcp(t, tok); code != 401 || !invalidToken(h, f) {
				t.Errorf("%s expired: %d %q", mode, code, h.Get("WWW-Authenticate"))
			}
		}
	}
}

func TestNoCredentialGetsThePlainChallengeNotAnErrorCode(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	code, h, _ := f.mcp(t, "")
	want := `Bearer realm="cirak", resource_metadata="` + f.ts.URL + `/.well-known/oauth-protected-resource"`
	if code != 401 || h.Get("WWW-Authenticate") != want {
		t.Errorf("no token: %d %q", code, h.Get("WWW-Authenticate"))
	}
}

func TestTheStaticTokenIsRefusedInOAuthModeAndAcceptedInBoth(t *testing.T) {
	o := newTokFixture(t, security.ModeOAuth)
	if code, _, _ := o.mcp(t, staticToken); code != 401 {
		t.Errorf("oauth with the static token: %d, want 401", code)
	}
	b := newTokFixture(t, security.ModeBoth)
	if code, _, _ := b.mcp(t, staticToken); !passes(code) {
		t.Errorf("both with the static token: %d, want it accepted", code)
	}
}

func TestInBothAfterTheStaticExpiryOnlyTheStaticTokenStops(t *testing.T) {
	f := newTokFixture(t, security.ModeBoth)
	_, p := f.accessToken(t)
	f.rem.SetStaticExpiryForTesting(time.Now().Add(-time.Minute))
	if code, h, _ := f.mcp(t, staticToken); code != 401 || !invalidToken(h, f) {
		t.Errorf("a lapsed static token: %d %q", code, h.Get("WWW-Authenticate"))
	}
	if code, _, _ := f.mcp(t, p.Access); !passes(code) {
		t.Errorf("an access token after the static expiry: %d, want accepted", code)
	}
}

func TestOAuthModeWithNoStaticTokenIs401NotA500(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	f.s.Token = ""
	_, p := f.accessToken(t)
	if code, _, _ := f.mcp(t, ""); code != 401 {
		t.Errorf("no token and no static token: %d, want 401", code)
	}
	if code, _, _ := f.mcp(t, p.Access); !passes(code) {
		t.Errorf("an access token with no static token: %d, want accepted", code)
	}
	if code, _, _ := f.mcp(t, staticToken); code != 401 {
		t.Errorf("a static-token-shaped value: %d, want 401", code)
	}
}

func TestOAuthModeWithNoStoreIs401NotA500(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	f.s.OAuth = nil
	f.s.Token = ""
	if code, _, _ := f.mcp(t, "cat_"+strings.Repeat("a", 52)); code != 401 {
		t.Errorf("no store: %d, want 401", code)
	}
}

func TestARevokeTakesEffectWithoutARestart(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	gid, p := f.accessToken(t)
	if code, _, _ := f.mcp(t, p.Access); !passes(code) {
		t.Fatalf("before the revoke: %d", code)
	}
	// the command line is another process: its own Store over the same file
	other, err := oauthstore.Open(f.storePath(), []string{"operator"})
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Revoke(gid); err != nil {
		t.Fatal(err)
	}
	if code, h, _ := f.mcp(t, p.Access); code != 401 || !invalidToken(h, f) {
		t.Errorf("after the revoke: %d %q", code, h.Get("WWW-Authenticate"))
	}
}

func TestAStoreThatCannotBeReadRefusesEveryAccessToken(t *testing.T) {
	f := newTokFixture(t, security.ModeOAuth)
	_, p := f.accessToken(t)
	if err := os.Chmod(f.storePath(), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := f.mcp(t, p.Access); passes(code) || code < 401 {
		t.Errorf("a store that is not private: %d, want it refused", code)
	}
}

func (f *tokFixture) storePath() string { return filepath.Join(f.dir, "oauth.json") }

// The token is checked here and goes nowhere else: what the handler passes on (the SDK, and from it the tool handlers and the native harness) carries no Authorization header, and the access
// token appears in no other part of the request.
func TestTheAccessTokenIsNeverPassedOn(t *testing.T) {
	for _, mode := range []security.AuthMode{security.ModeOAuth, security.ModeBoth} {
		f := newTokFixture(t, mode)
		_, p := f.accessToken(t)
		var seen *http.Request
		f.s.afterAuth = func(r *http.Request) { seen = r }
		if code, _, _ := f.mcp(t, p.Access); !passes(code) {
			t.Fatalf("%s: %d", mode, code)
		}
		if seen == nil {
			t.Fatalf("%s: the hook never ran", mode)
		}
		for k, vs := range seen.Header {
			for _, v := range vs {
				if strings.Contains(v, p.Access) || strings.EqualFold(k, "Authorization") {
					t.Errorf("%s: header %s still carries the credential", mode, k)
				}
			}
		}
		if strings.Contains(seen.URL.String(), p.Access) {
			t.Errorf("%s: the URL carries the token", mode)
		}
	}
}
