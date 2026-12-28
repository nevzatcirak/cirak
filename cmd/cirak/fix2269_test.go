package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// FIX-2269 (review #2271 P2-1): a provider the console will not call is named by `config check`, with the closed word provider_address and the way out.

func privateProvider(host string) string {
	return `[{"issuer":"https://` + host + `/realms/home","client_id":"c","client_secret_file":"/etc/cirak/oidc.secret","identities":[{"sub":"abc-123","name":"maintainer"}]}]`
}

func TestConfigCheckRefusesAKeyProviderAtAnAddressTheConsoleWillNotCallAndSaysWhy(t *testing.T) {
	for _, host := range []string{"10.0.0.5", "192.168.1.9", "[fd12::1]", "127.0.0.1", "169.254.169.254", "localhost", "0x7f000001"} {
		env := map[string]string{"CIRAK_CONSOLE_LOGIN": "both", "CIRAK_CONSOLE_LOGIN_PROVIDERS": privateProvider(host), "CIRAK_CONSOLE_LOGIN_STATE_FILE": filepath.Join(t.TempDir(), "s.json")}
		var sb strings.Builder
		rep := &report{out: &sb}
		checkConsoleLogin(rep, func(k string) string { return env[k] }, os.Getuid())
		if rep.refused != 1 || strings.Contains(sb.String(), "console login provider:") || !strings.Contains(sb.String(), "provider_address") || !strings.Contains(sb.String(), "console.login_allow_private_issuer") {
			t.Errorf("%s: code %d\n%s", host, rep.code(), sb.String())
		}
	}
}

func TestTheKeyThatAllowsAPrivateProviderMakesConfigCheckAcceptItButNeverALinkLocalOne(t *testing.T) {
	look := func(string) ([]net.IP, error) { return nil, errors.New("no") }
	for host, refuse := range map[string]bool{"10.0.0.5": false, "127.0.0.1": false, "[fd12::1]": false, "169.254.169.254": true, "[fe80::1]": true} {
		got, msg := issuerAddressProblem("https://"+host+"/r", true, look)
		if got != refuse || (refuse && !strings.Contains(msg, "provider_address")) || (!refuse && msg != "") {
			t.Errorf("%s: %v %q", host, got, msg)
		}
	}
	if got, _ := issuerAddressProblem("https://10.0.0.5/r", false, look); !got {
		t.Error("a private address without the key")
	}
	if got, msg := issuerAddressProblem("https://id.example.test/r", false, func(string) ([]net.IP, error) { return []net.IP{net.ParseIP("8.8.8.8")}, nil }); got || msg != "" {
		t.Errorf("a public name: %v %q", got, msg)
	}
}

func TestAProviderNameThatResolvesToAPrivateAddressIsAWarningNamingTheReason(t *testing.T) {
	look := func(string) ([]net.IP, error) { return []net.IP{net.ParseIP("8.8.8.8"), net.ParseIP("10.1.2.3")}, nil }
	refuse, msg := issuerAddressProblem("https://id.example.test/r", false, look)
	if refuse || !strings.Contains(msg, "provider_address") || !strings.Contains(msg, "10.1.2.3") {
		t.Fatalf("%v %q", refuse, msg)
	}
	if refuse, msg = issuerAddressProblem("https://id.example.test/r", true, look); refuse || msg != "" {
		t.Fatalf("allowed: %v %q", refuse, msg)
	}
}

func TestTheKeyIsIgnoredWithAWarningWhenTheProviderIsTheOneTypedInTheConsole(t *testing.T) {
	d := t.TempDir()
	env := map[string]string{"CIRAK_CONSOLE_LOGIN": "both", "CIRAK_CONSOLE_LOGIN_SETTINGS_FILE": filepath.Join(d, "set.json"), "CIRAK_CONSOLE_LOGIN_STATE_FILE": filepath.Join(d, "s.json"), "CIRAK_CONSOLE_LOGIN_ALLOW_PRIVATE_ISSUER": "1"}
	var sb strings.Builder
	rep := &report{out: &sb}
	checkConsoleLogin(rep, func(k string) string { return env[k] }, os.Getuid())
	if !strings.Contains(sb.String(), "console.login_allow_private_issuer is ignored") {
		t.Fatalf("no warning:\n%s", sb.String())
	}
}

func TestThePageSourceNamesProviderAddressForAProviderTheConsoleWillNotCall(t *testing.T) {
	get := func(env map[string]string) string {
		m, err := (&loginPage{env: func(k string) string { return env[k] }, now: time.Now}).LoginPage(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return m.Reason
	}
	base := func(host string) map[string]string {
		return map[string]string{"CIRAK_CONSOLE_LOGIN": "both", "CIRAK_CONSOLE_LOGIN_STATE_FILE": filepath.Join(t.TempDir(), "s.json"), "CIRAK_CONSOLE_LOGIN_PROVIDERS": privateProvider(host),
			"CIRAK_CONSOLE_HOSTS": "console.example.test", "CIRAK_CONSOLE_LOGIN_SOCKET": "/run/x"}
	}
	if r := get(base("10.0.0.5")); r != "provider_address" {
		t.Fatalf("private: %q", r)
	}
	if r := get(base("id.example.test")); r != "" {
		t.Fatalf("a name: %q", r)
	}
	e := base("10.0.0.5")
	e["CIRAK_CONSOLE_LOGIN_ALLOW_PRIVATE_ISSUER"] = "1"
	if r := get(e); r != "" {
		t.Fatalf("allowed: %q", r)
	}
	e = base("169.254.169.254")
	e["CIRAK_CONSOLE_LOGIN_ALLOW_PRIVATE_ISSUER"] = "1"
	if r := get(e); r != "provider_address" {
		t.Fatalf("link-local: %q", r)
	}
}
