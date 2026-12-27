package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/console"
)

// ADR-031 S5: the deep-link keys are checked by `config check` (and so by `doctor`) the way the start checks them, and an invalid
// value is a dashboard startup error.
func TestConfigCheckAndStartRefuseAnInvalidDeepLinkConfig(t *testing.T) {
	cases := map[string]map[string]string{
		"an http code_url":     {console.EnvCodeURL: "http://code.example.test/", console.EnvCodeHosts: "code.example.test"},
		"a host not in list":   {console.EnvCodeURL: "https://code.example.test/", console.EnvCodeHosts: "other.example.test"},
		"a url without hosts":  {console.EnvCodeURL: "https://code.example.test/"},
		"hosts without a url":  {console.EnvCodeHosts: "code.example.test"},
		"a url with a path":    {console.EnvCodeURL: "https://code.example.test/x", console.EnvCodeHosts: "code.example.test"},
		"a url with userinfo":  {console.EnvCodeURL: "https://u@code.example.test/", console.EnvCodeHosts: "code.example.test"},
		"an upper-case host":   {console.EnvCodeURL: "https://CODE.example.test/", console.EnvCodeHosts: "code.example.test"},
		"a wildcard code host": {console.EnvCodeURL: "https://code.example.test/", console.EnvCodeHosts: "*.example.test"},
	}
	for name, env := range cases {
		var out strings.Builder
		rep := &report{out: &out}
		checkConsoleCodeLink(rep, func(k string) string { return env[k] })
		if rep.refused != 1 || !strings.Contains(out.String(), "console.code_url / console.code_hosts") {
			t.Errorf("%s: config check refused %d: %q", name, rep.refused, out.String())
		}
		if _, err := openDashboard(func(k string) string { return env[k] }, nil); err == nil {
			t.Errorf("%s: the dashboard started with an invalid deep link", name)
		}
	}
	good := map[string]string{console.EnvCodeURL: "https://code.example.test/", console.EnvCodeHosts: "code.example.test"}
	var out strings.Builder
	rep := &report{out: &out}
	checkConsoleCodeLink(rep, func(k string) string { return good[k] })
	if rep.refused != 0 || !strings.Contains(out.String(), "console deep link") {
		t.Errorf("a valid config: refused %d: %q", rep.refused, out.String())
	}
	out.Reset()
	rep = &report{out: &out}
	checkConsoleCodeLink(rep, func(string) string { return "" })
	if rep.refused != 0 || out.Len() != 0 {
		t.Errorf("an unset link must be silent: %q", out.String())
	}
	// the builder the dashboard receives is nil without a link and builds only an admitted root with one
	if codeLinkFunc(console.CodeLink{}) != nil {
		t.Error("a disabled link produced a builder")
	}
	c, err := console.CodeLinkFromEnv(func(k string) string { return good[k] })
	if err != nil {
		t.Fatal(err)
	}
	f := codeLinkFunc(c)
	if u, ok := f([]string{"/srv/p"}, "/srv/p"); !ok || u != "https://code.example.test/?folder=/srv/p" {
		t.Errorf("builder: %q %v", u, ok)
	}
	if _, ok := f([]string{"/srv/p"}, "/srv/q"); ok {
		t.Error("the builder linked a root that is not admitted")
	}
}

// the real `config check` (and so `doctor`, which runs it) refuses an invalid pair and knows both names.
func TestConfigCheckRunsTheDeepLinkCheckAndKnowsTheNames(t *testing.T) {
	f := newFixture(t)
	f.write(t, cleanConfig)
	out, code := check(t, f, map[string]string{console.EnvCodeURL: "http://code.example.test/", console.EnvCodeHosts: "code.example.test"}, "--config", f.cfg)
	if code != 2 || !strings.Contains(out, "console.code_url / console.code_hosts") {
		t.Errorf("an http code_url: exit %d\n%s", code, out)
	}
	out, code = check(t, f, map[string]string{console.EnvCodeURL: "https://code.example.test/", console.EnvCodeHosts: "code.example.test"}, "--config", f.cfg)
	if code == 2 || strings.Contains(out, "unknown environment name") || !strings.Contains(out, "console deep link") {
		t.Errorf("a valid pair: exit %d\n%s", code, out)
	}
}

// LOGIN-L1: `config check` judges console.login and console.login_providers as the gate's start does.
func TestConfigCheckJudgesTheConsoleLoginKeys(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, "oidc.secret")
	if err := os.WriteFile(secret, []byte("a-client-secret-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prov := func(file string) string {
		return `[{"issuer":"https://id.example.test/realms/cirak","client_id":"cirak-console","client_secret_file":"` + file + `","identities":[{"sub":"abc-123"}]}]`
	}
	run := func(env map[string]string) (int, string) {
		var out strings.Builder
		rep := &report{out: &out}
		checkConsoleLogin(rep, func(k string) string { return env[k] }, os.Getuid())
		return rep.refused, out.String()
	}
	if n, out := run(nil); n != 0 || out != "" {
		t.Errorf("unset must be silent: %d %q", n, out)
	}
	if n, out := run(map[string]string{console.EnvLogin: "proxy"}); n != 0 || out != "" {
		t.Errorf("proxy must be silent: %d %q", n, out)
	}
	state := filepath.Join(dir, "console-login.json")
	if n, out := run(map[string]string{console.EnvLogin: "both", console.EnvLoginProviders: prov(secret), console.EnvLoginStateFile: state}); n != 0 || !strings.Contains(out, "console login through an OIDC provider") {
		t.Errorf("a good setting: %d %q", n, out)
	}
	for name, env := range map[string]map[string]string{
		"oidc with no way in": {console.EnvLogin: "oidc", console.EnvLoginProviders: prov(secret), console.EnvLoginStateFile: state}, // LOGIN-L2: never tested, not on
		"both with no state":  {console.EnvLogin: "both", console.EnvLoginProviders: prov(secret)},
		"both with none":      {console.EnvLogin: "both"},
		"a bad provider":      {console.EnvLogin: "both", console.EnvLoginProviders: `[{"issuer":"http://x"}]`},
		"a missing secret":    {console.EnvLogin: "both", console.EnvLoginProviders: prov(filepath.Join(dir, "none")), console.EnvLoginStateFile: state},
		"a bad list in proxy": {console.EnvLoginProviders: `nonsense`},
	} {
		if n, out := run(env); n != 1 || strings.Contains(out, "a-client-secret-value") {
			t.Errorf("%s: refused %d: %q", name, n, out)
		}
	}
	if err := os.Chmod(secret, 0o644); err != nil {
		t.Fatal(err)
	}
	if n, _ := run(map[string]string{console.EnvLogin: "both", console.EnvLoginProviders: prov(secret), console.EnvLoginStateFile: state}); n != 1 {
		t.Errorf("a secret file of mode 0644: refused %d", n)
	}
}
