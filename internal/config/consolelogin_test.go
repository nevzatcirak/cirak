package config

import (
	"strings"
	"testing"
)

// LOGIN-L1 (ADR-031 A4, D141/D144): console.login and console.login_providers. One generic OIDC provider, at most four identities, and every field strict.

const goodProviders = `[{"issuer":"https://id.example.com/realms/cirak","client_id":"cirak-console","client_secret_file":"/etc/cirak/oidc.secret","identities":[{"sub":"f1c2-3d4e","name":"maintainer"}]}]`

func TestConsoleLoginModeIsClosed(t *testing.T) {
	for _, ok := range []string{"", "proxy", "both"} {
		if err := ValidateConsoleLoginMode(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	// oidc alone is not built: the way back in (L2) does not exist yet, so the console never closes the proxy path
	for _, bad := range []string{"oidc", "OIDC", "Proxy", "both ", "none", "github"} {
		if ValidateConsoleLoginMode(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestAGoodProviderParses(t *testing.T) {
	ps, err := ParseConsoleLoginProviders(goodProviders)
	if err != nil || len(ps) != 1 {
		t.Fatalf("%v %v", ps, err)
	}
	p := ps[0]
	if p.Issuer != "https://id.example.com/realms/cirak" || p.ClientID != "cirak-console" || p.ClientSecretFile != "/etc/cirak/oidc.secret" || len(p.Identities) != 1 || p.Identities[0].Sub != "f1c2-3d4e" || p.Identities[0].Name != "maintainer" {
		t.Errorf("%+v", p)
	}
}

func TestAProviderListIsStrict(t *testing.T) {
	with := func(old, new string) string { return strings.Replace(goodProviders, old, new, 1) }
	four := `{"sub":"a"},{"sub":"b"},{"sub":"c"},{"sub":"d"}`
	cases := map[string]string{
		"not json":              `nonsense`,
		"an object":             `{"issuer":"https://x.example"}`,
		"trailing data":         goodProviders + `[]`,
		"an unknown field":      with(`"client_id"`, `"extra":1,"client_id"`),
		"a duplicate field":     with(`"client_id":"cirak-console"`, `"client_id":"a","client_id":"b"`),
		"two providers":         `[` + goodProviders[1:len(goodProviders)-1] + `,` + goodProviders[1:len(goodProviders)-1] + `]`,
		"http issuer":           with(`https://id.example.com`, `http://id.example.com`),
		"issuer with query":     with(`/realms/cirak"`, `/realms/cirak?x=1"`),
		"issuer with fragment":  with(`/realms/cirak"`, `/realms/cirak#f"`),
		"issuer with userinfo":  with(`https://id.`, `https://u:p@id.`),
		"issuer trailing slash": with(`/realms/cirak"`, `/realms/cirak/"`),
		"issuer with space":     with(`/realms/cirak"`, `/realms/ci rak"`),
		"no client id":          with(`"client_id":"cirak-console",`, ``),
		"client id with space":  with(`cirak-console`, `cirak console`),
		"secret path relative":  with(`/etc/cirak/oidc.secret`, `oidc.secret`),
		"secret path unclean":   with(`/etc/cirak/oidc.secret`, `/etc/cirak/../cirak/oidc.secret`),
		"no identities":         with(`[{"sub":"f1c2-3d4e","name":"maintainer"}]`, `[]`),
		"five identities":       with(`{"sub":"f1c2-3d4e","name":"maintainer"}`, four+`,{"sub":"e"}`),
		"empty sub":             with(`"f1c2-3d4e"`, `""`),
		"sub with a control":    with(`"f1c2-3d4e"`, `"a\u0000b"`),
		"sub too long":          with(`"f1c2-3d4e"`, `"`+strings.Repeat("a", 256)+`"`),
		"a duplicate sub":       with(`{"sub":"f1c2-3d4e","name":"maintainer"}`, `{"sub":"x"},{"sub":"x"}`),
		"a bad name":            with(`"maintainer"`, `"main tainer"`),
		"an email as sub field": with(`"sub":"f1c2-3d4e"`, `"email":"a@b.example"`),
	}
	for name, raw := range cases {
		if _, err := ParseConsoleLoginProviders(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if ps, err := ParseConsoleLoginProviders(`[]`); err != nil || len(ps) != 0 {
		t.Errorf("an empty list is no provider: %v %v", ps, err)
	}
	if _, err := ParseConsoleLoginProviders(with(`https://id.example.com/realms/cirak`, `https://127.0.0.1:8443`)); err != nil {
		t.Errorf("an https issuer with a port: %v", err)
	}
	if _, err := ParseConsoleLoginProviders(with(`,"name":"maintainer"`, ``)); err != nil {
		t.Errorf("the name is optional: %v", err)
	}
}

func TestTheLoginKeysAreGuardedAndHookedIntoTheParse(t *testing.T) {
	var login, providers bool
	for _, k := range Keys {
		switch k.Path {
		case "console.login":
			login = k.Guarded && k.Env == "CIRAK_CONSOLE_LOGIN" && k.Default == "proxy"
		case "console.login_providers":
			providers = k.Guarded && k.Env == "CIRAK_CONSOLE_LOGIN_PROVIDERS" && !k.Secret
		}
	}
	if !login || !providers {
		t.Errorf("login %v providers %v", login, providers)
	}
}
