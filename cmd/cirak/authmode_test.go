package main

import (
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/security"
)

// ADR-039 S0 (task #1219, D75): auth.mode is a guarded configuration key (CIRAK_AUTH_MODE); bearer is the default and changes nothing; both and oauth need remote mode;
// oauth starts without a static token and without token.expires.

func authEnv(extra map[string]string) func(string) string {
	m := map[string]string{
		"CIRAK_LISTEN": "172.18.0.1:8443", "CIRAK_PUBLIC_ORIGIN": "https://bridge.example", "CIRAK_PRINCIPAL": "operator",
		"CIRAK_TOKEN_EXPIRES": time.Now().Add(time.Hour).Format(time.RFC3339), "CIRAK_TLS_CERT": "/not-opened/server.crt", "CIRAK_TLS_KEY": "/not-opened/server.key",
	}
	for k, v := range extra {
		m[k] = v
	}
	return func(k string) string { return m[k] }
}

func TestTheAuthModeKeyIsInTheSchema(t *testing.T) {
	var found *config.Key
	for i := range config.Keys {
		if config.Keys[i].Path == "auth.mode" {
			found = &config.Keys[i]
		}
	}
	if found == nil || found.Env != "CIRAK_AUTH_MODE" || !found.Guarded || found.Default != "bearer" {
		t.Fatalf("auth.mode: %+v", found)
	}
	if _, err := config.Parse([]byte(`{"auth":{"mode":"oauth"}}`)); err != nil {
		t.Fatalf("the documented shape: %v", err)
	}
	for _, bad := range []string{`{"auth":{"mode":1}}`, `{"auth":{"mode":true}}`, `{"auth":{"other":"x"}}`, `{"auth":"oauth"}`} {
		if _, err := config.Parse([]byte(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
}

func TestBearerIsTheDefaultModeAndChangesNothing(t *testing.T) {
	for _, mode := range []string{"", "bearer"} {
		cfg, err := readIngress(authEnv(map[string]string{"CIRAK_AUTH_MODE": mode}))
		if err != nil || cfg.remote == nil || cfg.remote.Mode() != security.ModeBearer {
			t.Fatalf("mode %q: %v %+v", mode, err, cfg)
		}
		if _, err := readIngress(authEnv(map[string]string{"CIRAK_AUTH_MODE": mode, "CIRAK_TOKEN_EXPIRES": ""})); err == nil {
			t.Errorf("mode %q: remote mode without token.expires was accepted", mode)
		}
	}
}

func TestBothNeedsAnExpiryAndOAuthDoesNot(t *testing.T) {
	cfg, err := readIngress(authEnv(map[string]string{"CIRAK_AUTH_MODE": "both"}))
	if err != nil || cfg.remote.Mode() != security.ModeBoth {
		t.Fatalf("both: %v", err)
	}
	if _, err := readIngress(authEnv(map[string]string{"CIRAK_AUTH_MODE": "both", "CIRAK_TOKEN_EXPIRES": ""})); err == nil || !strings.Contains(err.Error(), "CIRAK_TOKEN_EXPIRES") {
		t.Errorf("both without an expiry: %v", err)
	}
	cfg, err = readIngress(authEnv(map[string]string{"CIRAK_AUTH_MODE": "oauth", "CIRAK_TOKEN_EXPIRES": ""}))
	if err != nil || cfg.remote == nil || cfg.remote.Mode() != security.ModeOAuth {
		t.Fatalf("oauth without an expiry: %v", err)
	}
	// an expiry that is given is still validated, not ignored
	if _, err := readIngress(authEnv(map[string]string{"CIRAK_AUTH_MODE": "oauth", "CIRAK_TOKEN_EXPIRES": "not a time"})); err == nil {
		t.Error("oauth accepted a malformed token.expires")
	}
}

func TestBothAndOAuthNeedRemoteMode(t *testing.T) {
	for _, mode := range []string{"both", "oauth"} {
		local := func(k string) string {
			if k == "CIRAK_AUTH_MODE" {
				return mode
			}
			return ""
		}
		if _, err := readIngress(local); err == nil || !strings.Contains(err.Error(), "CIRAK_AUTH_MODE") {
			t.Errorf("%s in local mode: %v", mode, err)
		}
	}
}

func TestAnUnknownAuthModeIsRefused(t *testing.T) {
	for _, mode := range []string{"OAuth", "yes", "oauth2", "bearer,oauth", " both"} {
		_, err := readIngress(authEnv(map[string]string{"CIRAK_AUTH_MODE": mode}))
		if err == nil || !strings.Contains(err.Error(), "CIRAK_AUTH_MODE") {
			t.Errorf("mode %q: %v", mode, err)
		}
	}
}

// oauth has no static token: the start needs none (and the 32-character rule is for a token that exists); bearer and both need it as before.
func TestOAuthStartsWithNoStaticToken(t *testing.T) {
	env := authEnv(map[string]string{"CIRAK_AUTH_MODE": "oauth", "CIRAK_TOKEN_EXPIRES": ""})
	if _, cfg, err := loadStartup(env); err != nil || cfg.remote == nil || cfg.remote.Mode() != security.ModeOAuth {
		t.Fatalf("oauth with no CIRAK_TOKEN: %v", err)
	}
	for _, mode := range []string{"", "bearer", "both"} {
		if _, _, err := loadStartup(authEnv(map[string]string{"CIRAK_AUTH_MODE": mode})); err == nil || !strings.Contains(err.Error(), "CIRAK_TOKEN must be at least") {
			t.Errorf("mode %q with no token: %v", mode, err)
		}
	}
	short := authEnv(map[string]string{"CIRAK_AUTH_MODE": "both", "CIRAK_TOKEN": "short"})
	if _, _, err := loadStartup(short); err == nil {
		t.Error("both accepted a short token")
	}
	if _, err := ingressWithToken(authEnv(map[string]string{"CIRAK_AUTH_MODE": "oauth", "CIRAK_TOKEN_EXPIRES": ""}), "", time.Now()); err != nil {
		t.Errorf("config check in oauth mode with no token: %v", err)
	}
}
