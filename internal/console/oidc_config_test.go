//go:build unix

package console

import (
	"os"
	"strings"
	"testing"
)

// LOGIN-L1: console.login and console.login_providers reach the gate's configuration, and the client secret file is read under the gate secret file's rules.

const loginProviders = `[{"issuer":"https://id.example.test/realms/cirak","client_id":"cirak-console","client_secret_file":"/etc/cirak/oidc.secret","identities":[{"sub":"abc-123","name":"maintainer"}]}]`

func TestTheDefaultLoginIsTheProxyAndNothingElseIsRead(t *testing.T) {
	c, err := load(goodEnv())
	if err != nil || c.Login != "" || len(c.Providers) != 0 {
		t.Fatalf("%+v %v", c, err)
	}
	e := goodEnv()
	e["CIRAK_CONSOLE_LOGIN"] = "proxy"
	e["CIRAK_CONSOLE_LOGIN_PROVIDERS"] = loginProviders // a provider set while the mode is proxy is kept and not used
	if c, err = load(e); err != nil || c.Login != "proxy" || len(c.Providers) != 1 {
		t.Errorf("%+v %v", c, err)
	}
}

func TestLoginBothNeedsExactlyOneProviderAndAStateFileAndOidcNeedsThemToo(t *testing.T) {
	e := goodEnv()
	e["CIRAK_CONSOLE_LOGIN"] = "both"
	if _, err := load(e); err == nil || !strings.Contains(err.Error(), "console.login_providers") {
		t.Errorf("both with no provider: %v", err)
	}
	e["CIRAK_CONSOLE_LOGIN_PROVIDERS"] = `[]`
	if _, err := load(e); err == nil {
		t.Error("both with an empty list")
	}
	e["CIRAK_CONSOLE_LOGIN_PROVIDERS"] = loginProviders
	if _, err := load(e); err == nil || !strings.Contains(err.Error(), "console.login_state_file") {
		t.Errorf("both with a provider and no state file (LOGIN-L2: the provider is on only after a test): %v", err)
	}
	e["CIRAK_CONSOLE_LOGIN_STATE_FILE"] = "relative/state.json"
	if _, err := load(e); err == nil {
		t.Error("a relative state file")
	}
	e["CIRAK_CONSOLE_LOGIN_STATE_FILE"] = "/var/lib/cirak/console-login.json"
	c, err := load(e)
	if err != nil || c.Login != "both" || c.Providers[0].ClientID != "cirak-console" || c.Providers[0].Identities[0].Sub != "abc-123" {
		t.Errorf("both with one: %+v %v", c, err)
	}
	e["CIRAK_CONSOLE_LOGIN"] = "oidc"
	if c, err := load(e); err != nil || c.Login != "oidc" { // the mode is valid; the way in is checked by CheckWayIn at the start
		t.Errorf("oidc with a provider and a state file: %+v %v", c, err)
	}
	delete(e, "CIRAK_CONSOLE_LOGIN_STATE_FILE")
	if _, err := load(e); err == nil {
		t.Error("oidc with no state file")
	}
	e["CIRAK_CONSOLE_LOGIN_STATE_FILE"] = "/var/lib/cirak/console-login.json"
	for _, mode := range []string{"OIDC", "both ", "github"} {
		e["CIRAK_CONSOLE_LOGIN"] = mode
		if _, err := load(e); err == nil {
			t.Errorf("mode %q accepted", mode)
		}
	}
	e["CIRAK_CONSOLE_LOGIN"] = "both"
	e["CIRAK_CONSOLE_LOGIN_PROVIDERS"] = `[{"issuer":"http://id.example.test"}]`
	if _, err := load(e); err == nil {
		t.Error("a malformed provider")
	}
}

func TestTheClientSecretFileFollowsTheGateSecretRules(t *testing.T) {
	d := secretDir(t)
	good := writeSecret(t, d, 0o600, "a-client-secret-value\n")
	if b, err := ReadClientSecret(good, uid()); err != nil || string(b) != "a-client-secret-value" {
		t.Fatalf("%q %v", b, err)
	}
	bad := map[string]func() string{
		"mode 0640":  func() string { return writeSecret(t, d, 0o640, "a-client-secret-value\n") },
		"too short":  func() string { return writeSecret(t, d, 0o600, "short\n") },
		"too long":   func() string { return writeSecret(t, d, 0o600, strings.Repeat("a", 513)+"\n") },
		"two lines":  func() string { return writeSecret(t, d, 0o600, "a-client-secret\nsecond-line-here\n") },
		"a space":    func() string { return writeSecret(t, d, 0o600, "a client secret\n") },
		"a NUL":      func() string { return writeSecret(t, d, 0o600, "a-client\x00secret\n") },
		"a relative": func() string { return "oidc.secret" },
		"a missing":  func() string { return d + "/nothing" },
		"an unclean": func() string { return d + "/../" + d[strings.LastIndex(d, "/")+1:] + "/gate.secret" },
	}
	for name, mk := range bad {
		p := mk()
		_, err := ReadClientSecret(p, uid())
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), "a-client") || strings.Contains(err.Error(), "secret-value") {
			t.Errorf("%s: the error carries the secret: %v", name, err)
		}
	}
	// a link as the last component, and an owner that is not the service user
	if err := os.Symlink(good, d+"/link.secret"); err == nil {
		if _, err := ReadClientSecret(d+"/link.secret", uid()); err == nil {
			t.Error("a symlink was followed")
		}
	}
	if _, err := ReadClientSecret(good, uid()+1); err == nil {
		t.Error("a foreign owner was accepted")
	}
	// a 16-byte client secret is fine for a provider, and still refused as the gate secret (the two rules are not the same rule)
	short := writeSecret(t, d, 0o600, "0123456789abcdef\n")
	if _, err := ReadClientSecret(short, uid()); err != nil {
		t.Errorf("16 bytes as a client secret: %v", err)
	}
	if _, err := ReadGateSecret(short, uid()); err == nil {
		t.Error("16 bytes as the gate secret")
	}
}
