package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console/loginstate"
)

// LOGIN-L2: `cirak console login` changes the state of the provider from a shell, and prints closed words only.

const l2Providers = `[{"issuer":"https://id.example.test/realms/cirak","client_id":"cirak-console","client_secret_file":"/etc/cirak/oidc.secret","identities":[{"sub":"abc-123","name":"maintainer"}]}]`

func loginRig(t *testing.T, mode string) (*consoleRig, *loginstate.Store, loginstate.Settings) {
	t.Helper()
	env := goodConsoleEnv()
	state := filepath.Join(t.TempDir(), "console-login.json")
	env["CIRAK_CONSOLE_LOGIN"], env["CIRAK_CONSOLE_LOGIN_PROVIDERS"], env["CIRAK_CONSOLE_LOGIN_STATE_FILE"] = mode, l2Providers, state
	r := newConsoleRig(t, env)
	ps, err := config.ParseConsoleLoginProviders(l2Providers)
	if err != nil {
		t.Fatal(err)
	}
	return r, &loginstate.Store{Path: state}, loginstate.Settings{Digest: ps[0].Digest(), Identities: ps[0].Subs()}
}

func TestLoginCommandWalksDraftTestedOnAndOff(t *testing.T) {
	r, st, set := loginRig(t, "both")
	run := func(sub string) (int, string, string) {
		r.out.Reset()
		r.errb.Reset()
		return runConsoleLogin([]string{sub}, r.deps), r.out.String(), r.errb.String()
	}
	if code, out, _ := run("status"); code != 0 || !strings.Contains(out, "provider state: draft") || !strings.Contains(out, "sign-in: false") {
		t.Fatalf("status: %d %q", code, out)
	}
	if code, _, errs := run("on"); code == 0 || !strings.Contains(errs, "login_not_tested") {
		t.Fatalf("on with no test: %d %q", code, errs)
	}
	code, out, _ := run("test")
	if code != 0 || !strings.Contains(out, "https://console.example.test/login/oidc/test?ticket=") {
		t.Fatalf("test: %d %q", code, out)
	}
	tk := out[strings.Index(out, "ticket=")+7:]
	tk = strings.TrimSpace(tk)
	if err := st.TakeTicket(tk); err != nil { // the ticket printed is the one the gate would spend
		t.Fatalf("the printed ticket does not open the test: %v", err)
	}
	if err := st.Test(set, "abc-123"); err != nil { // what the gate does after a passed test
		t.Fatal(err)
	}
	if code, out, errs := run("on"); code != 0 || !strings.Contains(out, "on") {
		t.Fatalf("on: %d %q %q", code, out, errs)
	}
	if code, out, _ := run("status"); code != 0 || !strings.Contains(out, "provider state: on") || !strings.Contains(out, "sign-in: true") || !strings.Contains(out, "last test:") {
		t.Fatalf("status after on: %q", out)
	}
	if code, _, errs := run("off"); code != 0 {
		t.Fatalf("off under both: %d %q", code, errs)
	}
	for _, o := range []string{r.out.String(), r.errb.String()} {
		for _, bad := range []string{"oidc.secret", "abc-123", "id.example.test"} {
			if strings.Contains(o, bad) {
				t.Fatalf("the output names %q: %q", bad, o)
			}
		}
	}
}

func TestLoginOffIsRefusedWhenItLeavesNoWayInUnderOidc(t *testing.T) {
	r, st, set := loginRig(t, "oidc")
	_ = st.Test(set, "abc-123")
	_ = st.On(set)
	r.errb.Reset()
	if code := runConsoleLogin([]string{"off"}, r.deps); code == 0 || !strings.Contains(r.errb.String(), "login_last_way_in") {
		t.Fatalf("off under oidc: %d %q", code, r.errb.String())
	}
	if rec, _ := st.Read(); !loginstate.SignIn(rec, set) {
		t.Fatal("the refused change was written")
	}
}

func TestLoginResetIsTheWayBackInAndNeedsNothingElse(t *testing.T) {
	r, st, set := loginRig(t, "oidc")
	_ = st.Test(set, "abc-123")
	_ = st.On(set)
	if code := runConsoleLogin([]string{"reset"}, r.deps); code != 0 {
		t.Fatalf("reset: %d %q", code, r.errb.String())
	}
	rec, _ := st.Read()
	if !rec.Forced || loginstate.SignIn(rec, set) || loginstate.ReadAs("oidc", rec) != "proxy" {
		t.Fatalf("after reset: %+v", rec)
	}
	// even a broken file, and no provider in the configuration, do not stop it
	_ = os.WriteFile(st.Path, []byte("garbage"), 0o600)
	env := goodConsoleEnv()
	env["CIRAK_CONSOLE_LOGIN_STATE_FILE"] = st.Path
	r2 := newConsoleRig(t, env)
	if code := runConsoleLogin([]string{"reset"}, r2.deps); code != 0 {
		t.Fatalf("reset over a broken file with no provider: %d %q", code, r2.errb.String())
	}
	if rec, err := st.Read(); err != nil || !rec.Forced {
		t.Fatalf("%+v %v", rec, err)
	}
}

func TestLoginCommandRefusesWhatItCannotDo(t *testing.T) {
	for name, c := range map[string]struct {
		args []string
		env  map[string]string
	}{
		"no subcommand":  {nil, nil},
		"unknown":        {[]string{"enable"}, nil},
		"a stray arg":    {[]string{"status", "x"}, nil},
		"no state file":  {[]string{"status"}, map[string]string{"CIRAK_CONSOLE_LOGIN_STATE_FILE": ""}},
		"test in proxy":  {[]string{"test"}, map[string]string{"CIRAK_CONSOLE_LOGIN": "proxy"}},
		"no provider":    {[]string{"on"}, map[string]string{"CIRAK_CONSOLE_LOGIN_PROVIDERS": ""}},
		"login_state/on": {[]string{"on"}, nil},
	} {
		r, _, _ := loginRig(t, "both")
		env := goodConsoleEnv()
		env["CIRAK_CONSOLE_LOGIN"], env["CIRAK_CONSOLE_LOGIN_PROVIDERS"], env["CIRAK_CONSOLE_LOGIN_STATE_FILE"] = "both", l2Providers, filepath.Join(t.TempDir(), "s.json")
		for k, v := range c.env {
			env[k] = v
		}
		r.deps.env = func(k string) string { return env[k] }
		if code := runConsoleLogin(c.args, r.deps); code == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestConfigCheckRefusesLoginOidcWithoutAWayIn(t *testing.T) {
	env := map[string]string{"CIRAK_CONSOLE_LOGIN": "oidc", "CIRAK_CONSOLE_LOGIN_PROVIDERS": l2Providers, "CIRAK_CONSOLE_LOGIN_STATE_FILE": filepath.Join(t.TempDir(), "s.json")}
	rep := &report{out: &strings.Builder{}}
	checkConsoleLogin(rep, func(k string) string { return env[k] }, os.Getuid())
	if rep.code() == 0 {
		t.Fatalf("oidc with a provider that was never tested passed config check")
	}
}
