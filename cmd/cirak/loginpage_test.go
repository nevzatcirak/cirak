package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console/loginsettings"
	"github.com/nevzatcirak/cirak/internal/dashboard"

	"github.com/nevzatcirak/cirak/internal/console/loginstate"
)

// LOGIN-L2b-page: what the Bridge tells the Sign-in page. Closed words, the keys exactly, hashes and never a subject.

func pageOf(t *testing.T, env func(string) string, readOnly bool) (m struct {
	Missing  []string
	State    string
	Linked   []string
	Socket   bool
	Problem  bool
	LinkRoom bool
	TestGood bool
	Issuer   string
	ReadAs   string
}, menu bool) {
	t.Helper()
	p := &loginPage{env: env, readOnly: readOnly, now: time.Now}
	got, err := p.LoginPage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	m.Missing, m.State, m.Linked, m.Socket, m.Problem, m.LinkRoom, m.TestGood, m.Issuer, m.ReadAs = got.Missing, got.State, got.Linked, got.SocketOn, got.Problem, got.LinkRoom, got.TestGood, got.Issuer, got.ReadAs
	return m, p.InMenu()
}

func TestThePageSourceNamesTheMissingKeysAndHasNoMenuEntryWithoutAnyLoginKey(t *testing.T) {
	none := func(string) string { return "" }
	m, menu := pageOf(t, none, false)
	if menu || strings.Join(m.Missing, ",") != "console.login,console.login_providers,console.login_state_file,console.hosts" || m.Socket {
		t.Fatalf("%+v menu=%v", m, menu)
	}
	m, menu = pageOf(t, func(k string) string {
		if k == "CIRAK_CONSOLE_LOGIN_SOCKET" {
			return "/run/x"
		}
		return ""
	}, false)
	if !menu || !m.Socket || len(m.Missing) != 4 {
		t.Fatalf("a socket alone puts the page in the menu and names the keys: %+v menu=%v", m, menu)
	}
	if m, _ = pageOf(t, func(k string) string {
		if k == "CIRAK_CONSOLE_LOGIN_SOCKET" {
			return "/run/x"
		}
		return ""
	}, true); m.Socket {
		t.Error("a read-only process opens no socket")
	}
}

func TestThePageSourceReadsTheStateAndGivesHashesNeverASubject(t *testing.T) {
	r, st, _ := loginRig(t, "both")
	env := func(k string) string {
		if k == "CIRAK_CONSOLE_LOGIN_SOCKET" {
			return "/run/cirak-login.sock"
		}
		return r.deps.env(k)
	}
	m, menu := pageOf(t, env, false)
	if !menu || len(m.Missing) != 0 || m.Problem || m.State != loginstate.Draft || !m.Socket || !m.LinkRoom || m.Issuer == "" || strings.Contains(m.Issuer, "/") || len(m.Linked) != 0 {
		t.Fatalf("%+v", m)
	}
	if err := st.Link("both", []string{"abc-123"}, "second-sub"); err != nil {
		t.Fatal(err)
	}
	m, _ = pageOf(t, env, false)
	if len(m.Linked) != 1 || len(m.Linked[0]) != 12 || strings.Contains(strings.Join(m.Linked, ""), "second") {
		t.Fatalf("%+v", m)
	}
	for _, s := range []string{"b", "c"} {
		_ = st.Link("both", []string{"abc-123"}, s)
	}
	if m, _ = pageOf(t, env, false); m.LinkRoom {
		t.Error("room to link although three are linked")
	}
}

func TestThePageSourceSaysProblemForAnUnreadableStateAndNotAnError(t *testing.T) {
	r, st, _ := loginRig(t, "both")
	if err := os.WriteFile(st.Path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, _ := pageOf(t, func(k string) string { return r.deps.env(k) }, false)
	if !m.Problem || m.State != "" {
		t.Fatalf("%+v", m)
	}
}

func TestThePageSourceSaysATestIsGoodOnlyWithinTenMinutes(t *testing.T) {
	r, st, set := loginRig(t, "both")
	env := func(k string) string { return r.deps.env(k) }
	for age, want := range map[time.Duration]bool{2 * time.Minute: true, 9 * time.Minute: true, 11 * time.Minute: false, time.Hour: false} {
		rec := loginstate.Record{Version: 1, State: loginstate.Tested, Digest: set.Digest, TestedAt: time.Now().UTC().Add(-age), TestedSub: "abc-123"}
		b, _ := json.Marshal(rec)
		if err := os.WriteFile(st.Path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		m, _ := pageOf(t, env, false)
		if m.State != loginstate.Tested || m.TestGood != want {
			t.Errorf("age %v: state %q good %v, want good %v", age, m.State, m.TestGood, want)
		}
	}
}

// LOGIN-L2b-3 (task #2262): the page source with the settings file as the source.

func TestThePageSourceKnowsTheSettingsFileAsASourceAndTheFirstSetup(t *testing.T) {
	d := t.TempDir()
	env := map[string]string{"CIRAK_CONSOLE_LOGIN": "both", "CIRAK_CONSOLE_LOGIN_STATE_FILE": filepath.Join(d, "state.json"), "CIRAK_CONSOLE_LOGIN_SETTINGS_FILE": filepath.Join(d, "settings.json"),
		"CIRAK_CONSOLE_HOSTS": "console.example.test", "CIRAK_CONSOLE_LOGIN_SOCKET": "/run/x"}
	get := func() dashboard.LoginPageModel {
		m, err := (&loginPage{env: func(k string) string { return env[k] }, now: time.Now}).LoginPage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := get()
	if m.RedirectURI != "https://console.example.test/login/oidc/callback" { // LOGIN-KEYCLOAK: the address to register at the provider, from the first console host
		t.Fatalf("redirect address %q", m.RedirectURI)
	}
	if len(m.Missing) != 0 || !m.Setup || !m.SettingsOn || m.Problem || m.HasSettings || m.Mode != "both" {
		t.Fatalf("first setup: %+v", m)
	}
	pl, err := loginsettings.Prepare(loginsettings.Input{Issuer: "https://id.example.test", ClientID: "c1", ClientSecret: "Canary-Secret-123", Sub: "s1"}, config.ConsoleLoginProvider{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := loginsettings.Commit(env["CIRAK_CONSOLE_LOGIN_SETTINGS_FILE"], pl); err != nil {
		t.Fatal(err)
	}
	m = get()
	if m.RedirectURI != "https://console.example.test/login/oidc/callback" {
		t.Fatalf("redirect address with settings %q", m.RedirectURI)
	}
	if m.Setup || !m.SettingsOn || !m.HasSettings || m.ClientID != "c1" || m.Issuer != "id.example.test" || m.State != "draft" || m.Problem {
		t.Fatalf("with settings: %+v", m)
	}
	if fmt.Sprintf("%+v", m) != strings.ReplaceAll(fmt.Sprintf("%+v", m), "Canary-Secret-123", "") {
		t.Fatal("the model holds the secret")
	}
	// both sources: the page says so and offers nothing
	env["CIRAK_CONSOLE_LOGIN_PROVIDERS"] = l2Providers
	if m = get(); !m.TwoSources || !m.Problem || m.SettingsOn {
		t.Fatalf("two sources: %+v", m)
	}
	// the key alone: not the page's to write
	delete(env, "CIRAK_CONSOLE_LOGIN_SETTINGS_FILE")
	if m = get(); m.SettingsOn || m.TwoSources || m.Setup {
		t.Fatalf("the key as the source: %+v", m)
	}
	// neither source: the exact keys
	delete(env, "CIRAK_CONSOLE_LOGIN_PROVIDERS")
	if m = get(); strings.Join(m.Missing, ",") != "console.login_providers" {
		t.Fatalf("%+v", m)
	}
}

// NITS-26 (review #2260 P3-1): the source says there is room to link only under `both`; under `oidc` it never does, whatever the count (the view checks the mode too, the source must not rely on it).
func TestThePageSourceSaysThereIsNoRoomToLinkUnderOidc(t *testing.T) {
	r, _, _ := loginRig(t, "oidc")
	env := func(k string) string {
		if k == "CIRAK_CONSOLE_LOGIN_SOCKET" {
			return "/run/cirak-login.sock"
		}
		return r.deps.env(k)
	}
	m, _ := pageOf(t, env, false)
	if m.LinkRoom {
		t.Errorf("room to link under oidc: %+v", m)
	}
	if m.State == "" || m.Problem || len(m.Missing) != 0 {
		t.Fatalf("the rig did not give a readable oidc state: %+v", m)
	}
}
