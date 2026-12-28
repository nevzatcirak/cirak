//go:build unix

package console

import (
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console/loginsettings"
)

// LOGIN-L2b-3 (task #2262, D161 items 1, 2, 4, 5): the settings file as the second source, the two sources refused, the first setup, and the provider's address.

func settingsEnv(t *testing.T) (map[string]string, string) {
	t.Helper()
	d := filepath.Join(t.TempDir(), "d")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	e := goodEnv()
	e["CIRAK_CONSOLE_LOGIN"] = "both"
	e["CIRAK_CONSOLE_LOGIN_STATE_FILE"] = filepath.Join(d, "state.json")
	sd := filepath.Join(filepath.Dir(d), "s")
	if err := os.Mkdir(sd, 0o700); err != nil {
		t.Fatal(err)
	}
	e["CIRAK_CONSOLE_LOGIN_SETTINGS_FILE"] = filepath.Join(sd, "settings.json")
	return e, sd
}

func writeSettings(t *testing.T, path string) {
	t.Helper()
	pl, err := loginsettings.Prepare(loginsettings.Input{Issuer: "https://id.example.test/realms/a", ClientID: "cirak-console", ClientSecret: "Canary-Secret-0123", Sub: "abc-123"}, config.ConsoleLoginProvider{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := loginsettings.Commit(path, pl); err != nil {
		t.Fatal(err)
	}
}

func TestTheSettingsFileIsASourceAndTheKeyIsTheOtherAndNeverBoth(t *testing.T) {
	e, _ := settingsEnv(t)
	// the first setup: both, a settings file named, none written: the gate starts with the proxy path alone
	c, err := load(e)
	if err != nil || len(c.Providers) != 0 || c.LoginSettingsFile == "" {
		t.Fatalf("first setup: %+v %v", c, err)
	}
	writeSettings(t, e["CIRAK_CONSOLE_LOGIN_SETTINGS_FILE"])
	c, err = load(e)
	if err != nil || len(c.Providers) != 1 || c.ProvidersFromKey || c.Providers[0].ClientSecretFile != loginsettings.SecretPath(e["CIRAK_CONSOLE_LOGIN_SETTINGS_FILE"]) || c.Providers[0].SecretID == "" {
		t.Fatalf("the settings file: %+v %v", c, err)
	}
	// both sources: refused, and the sentence names both keys and the way from one to the other
	e["CIRAK_CONSOLE_LOGIN_PROVIDERS"] = loginProviders
	_, err = load(e)
	if err == nil || !strings.Contains(err.Error(), "console.login_providers") || !strings.Contains(err.Error(), "console.login_settings_file") || !strings.Contains(err.Error(), "remove console.login_providers") || !strings.Contains(err.Error(), "client secret") {
		t.Fatalf("two sources: %v", err)
	}
	for _, mode := range []string{"", "proxy", "both", "oidc"} { // whatever the mode: two sources are one too many
		e["CIRAK_CONSOLE_LOGIN"] = mode
		if _, err := ConfigFromEnv(func(k string) string { return e[k] }); err == nil {
			t.Errorf("two sources with console.login=%q", mode)
		}
	}
	// the key with a settings file that does not exist yet is fine: the key is the source
	e["CIRAK_CONSOLE_LOGIN"] = "both"
	if err := os.Remove(e["CIRAK_CONSOLE_LOGIN_SETTINGS_FILE"]); err != nil {
		t.Fatal(err)
	}
	if c, err := load(e); err != nil || !c.ProvidersFromKey || len(c.Providers) != 1 {
		t.Fatalf("the key and no file: %+v %v", c, err)
	}
}

func TestTheFirstSetupNeedsBothAndNeverOidcAloneAndAFileOfAnotherVersionIsRefused(t *testing.T) {
	e, _ := settingsEnv(t)
	e["CIRAK_CONSOLE_LOGIN"] = "oidc"
	if _, err := load(e); err == nil {
		t.Error("oidc with no provider and a settings file that is not written")
	}
	e["CIRAK_CONSOLE_LOGIN"] = "both"
	delete(e, "CIRAK_CONSOLE_LOGIN_SETTINGS_FILE")
	if _, err := load(e); err == nil {
		t.Error("both with no source at all")
	}
	e["CIRAK_CONSOLE_LOGIN_SETTINGS_FILE"] = "relative/settings.json"
	if _, err := load(e); err == nil {
		t.Error("a relative settings file")
	}
	e, _ = settingsEnv(t)
	if err := os.WriteFile(e["CIRAK_CONSOLE_LOGIN_SETTINGS_FILE"], []byte(`{"version":9}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := load(e); err == nil || strings.Contains(err.Error(), "version") && strings.Contains(err.Error(), "9") {
		t.Errorf("a file of another version: %v", err)
	}
}

func TestTheStartReadsTheSettingsFileAndRefusesTwoSourcesAndABadPlace(t *testing.T) {
	e, d := settingsEnv(t)
	writeSettings(t, e["CIRAK_CONSOLE_LOGIN_SETTINGS_FILE"])
	c, err := load(e)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckWayIn(c, uint32(os.Geteuid())); err != nil {
		t.Fatalf("a settings file in a private place: %v", err)
	}
	if err := os.Chmod(d, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := CheckWayIn(c, uint32(os.Geteuid())); err == nil || !strings.Contains(err.Error(), "console.login_settings_file") {
		t.Fatalf("a writable directory: %v", err)
	}
	if err := os.Chmod(d, 0o700); err != nil {
		t.Fatal(err)
	}
	// the secret file beside it is read under the secret's own rules at Open
	if _, err := ReadClientSecret(c.Providers[0].ClientSecretFile, uint32(os.Geteuid())); err != nil {
		t.Fatalf("the secret file: %v", err)
	}
	if err := os.Chmod(c.Providers[0].ClientSecretFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadClientSecret(c.Providers[0].ClientSecretFile, uint32(os.Geteuid())); err == nil {
		t.Fatal("a world-readable secret file was read")
	}
}

func TestTheProviderClientCallsNoNonPublicAddressWhateverTheNameResolvedTo(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) { // a connection that is made at all, whatever happens to it after (the certificate is not trusted, so no request ever arrives)
		if s == http.StateNew {
			hits.Add(1)
		}
	}
	srv.TLS = &tls.Config{}
	srv.StartTLS()
	defer srv.Close()
	l, err := newOIDCLogin(OIDCOptions{Issuer: "https://id.example.test", ClientID: "c", ClientSecret: []byte("sssssssss"), Identities: []config.ConsoleLoginIdentity{{Sub: "a"}}, LoginHost: testHost})
	if err != nil {
		t.Fatal(err)
	}
	// the server is on 127.0.0.1: the default client refuses the connection itself, so the server sees none
	rq, _ := http.NewRequest("GET", srv.URL, nil)
	if _, err := l.do(t.Context(), rq); err == nil || hits.Load() != 0 {
		t.Fatalf("a loopback address was connected to (%d connections): %v", hits.Load(), err)
	}
	// the same with a name: localhost resolves to loopback and is refused at the dial
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	rq, _ = http.NewRequest("GET", "https://localhost:"+port, nil)
	if _, err := l.do(t.Context(), rq); err == nil || hits.Load() != 0 {
		t.Fatalf("a name that resolves to loopback was connected to (%d connections): %v", hits.Load(), err)
	}
	if tr, ok := l.client.Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Fatal("the default client uses a proxy of the environment or another transport")
	}
	if l.client.Timeout <= 0 || l.client.Timeout > 10*time.Second {
		t.Fatalf("timeout %v", l.client.Timeout)
	}
}

// FIX-2269 (review #2271 P2-1): a provider at a private address says why, and the operator's own key may allow it.

func TestARefusedProviderAddressIsSaidAsProviderAddressNotAsUnreachable(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.TLS = &tls.Config{}
	srv.StartTLS()
	defer srv.Close()
	l, err := newOIDCLogin(OIDCOptions{Issuer: "https://id.example.test", ClientID: "c", ClientSecret: []byte("sssssssss"), Identities: []config.ConsoleLoginIdentity{{Sub: "a"}}, LoginHost: testHost})
	if err != nil {
		t.Fatal(err)
	}
	rq, _ := http.NewRequest("GET", srv.URL, nil)
	_, err = l.do(t.Context(), rq)
	if !errors.Is(err, errProviderAddress) || reasonOf(err, reasonDown) != "provider_address" || reasonOf(errors.New("x"), reasonDown) != reasonDown {
		t.Fatalf("%v %q", err, reasonOf(err, reasonDown))
	}
}

func TestAnOperatorsOwnPrivateProviderIsCalledWhenTheKeyAllowsItButNeverALinkLocalOne(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			hits.Add(1)
		}
	}
	srv.StartTLS()
	defer srv.Close()
	l, err := newOIDCLogin(OIDCOptions{Issuer: "https://id.example.test", ClientID: "c", ClientSecret: []byte("sssssssss"), Identities: []config.ConsoleLoginIdentity{{Sub: "a"}}, LoginHost: testHost, AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	rq, _ := http.NewRequest("GET", srv.URL, nil)
	_, _ = l.do(t.Context(), rq) // the certificate is not trusted: the connection itself is what counts
	if hits.Load() == 0 {
		t.Fatal("the allowed private provider was not connected to")
	}
	tr := l.client.Transport.(*http.Transport)
	for _, a := range []string{"169.254.169.254:443", "[fe80::1]:443", "224.0.0.1:443"} {
		if c, err := tr.DialContext(t.Context(), "tcp", a); err == nil {
			c.Close()
			t.Fatalf("%s was dialed", a)
		} else if !errors.Is(err, errProviderAddress) && !strings.Contains(err.Error(), errProviderAddress.Error()) {
			t.Fatalf("%s: %v", a, err)
		}
	}
}

func TestThePrivateIssuerKeyCountsOnlyForAProviderOfTheOperatorsOwnKey(t *testing.T) {
	c := Config{LoginAllowPrivate: true, ProvidersFromKey: true}
	if !c.AllowPrivate() {
		t.Fatal("the key was ignored")
	}
	if (Config{LoginAllowPrivate: true}).AllowPrivate() || (Config{ProvidersFromKey: true}).AllowPrivate() {
		t.Fatal("a provider typed in the console, or no key, may be private")
	}
	for v, want := range map[string]bool{"": false, "0": false, "1": true, "true": true} {
		cfg, err := ConfigFromEnv(func(k string) string {
			if k == EnvLoginAllowPrivateIssuer {
				return v
			}
			return ""
		})
		if err != nil || cfg.LoginAllowPrivate != want {
			t.Errorf("%q: %v %v", v, cfg.LoginAllowPrivate, err)
		}
	}
	if _, err := ConfigFromEnv(func(k string) string {
		if k == EnvLoginAllowPrivateIssuer {
			return "yes"
		}
		return ""
	}); err == nil {
		t.Error("a bad value was accepted")
	}
}

func TestTheGateIsBuiltWithThePrivateKeyOnlyForAProviderOfTheOperatorsOwnKey(t *testing.T) {
	p := config.ConsoleLoginProvider{Issuer: "https://10.0.0.5/realms/home", ClientID: "c", Identities: []config.ConsoleLoginIdentity{{Sub: "a"}}}
	cfg := Config{Hosts: []string{testHost}, LoginAllowPrivate: true, ProvidersFromKey: true}
	if !oidcOptionsOf(cfg, p, []byte("sssssssss")).AllowPrivate {
		t.Fatal("the key did not reach the client")
	}
	cfg.ProvidersFromKey = false
	if oidcOptionsOf(cfg, p, []byte("sssssssss")).AllowPrivate {
		t.Fatal("a provider of the settings file was allowed a private address")
	}
}
