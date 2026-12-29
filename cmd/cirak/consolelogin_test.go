package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console"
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
	return r, &loginstate.Store{Path: state}, console.LoginSettings(ps[0], "console.example.test")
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

// FIX-2197 (R2201 P2-1, D144): the commands that change the way in leave an audit line.
func readAudit(t *testing.T, st *loginstate.Store) []map[string]any {
	t.Helper()
	b, err := os.ReadFile(st.Path + ".audit")
	if err != nil {
		t.Fatalf("no audit file: %v", err)
	}
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("%q: %v", l, err)
		}
		out = append(out, m)
	}
	return out
}

func TestEveryCommandThatChangesTheWayInWritesOneAuditLine(t *testing.T) {
	r, st, _ := loginRig(t, "oidc")
	run := func(sub string) string {
		r.out.Reset()
		r.errb.Reset()
		runConsoleLogin([]string{sub}, r.deps)
		return r.out.String()
	}
	run("status")
	if _, err := os.Stat(st.Path + ".audit"); err == nil {
		t.Fatal("status wrote an audit line: it changes nothing")
	}
	run("on") // refused: no test
	out := run("test")
	run("off") // refused too (nothing is on: still no way... it is allowed under oidc? the provider is not on), whatever the outcome it is audited
	run("reset")
	lines := readAudit(t, st)
	if len(lines) != 4 {
		t.Fatalf("lines: %v", lines)
	}
	want := []struct{ action, outcome, reason string }{{"on", "refused", "login_not_tested"}, {"ticket", "done", ""}, {"", "", ""}, {"reset", "done", ""}}
	for i, w := range want {
		if i == 2 {
			if lines[i]["action"] != "off" || lines[i]["event"] != "console_login" {
				t.Errorf("line 2: %v", lines[i])
			}
			continue
		}
		if lines[i]["action"] != w.action || lines[i]["outcome"] != w.outcome || (w.reason != "" && lines[i]["reason"] != w.reason) || lines[i]["event"] != "console_login" {
			t.Errorf("line %d: %v, want %+v", i, lines[i], w)
		}
		if int(lines[i]["uid"].(float64)) != os.Geteuid() {
			t.Errorf("line %d uid %v", i, lines[i]["uid"])
		}
	}
	b, _ := os.ReadFile(st.Path + ".audit")
	tk := out[strings.Index(out, "ticket=")+7:]
	if strings.Contains(string(b), strings.TrimSpace(tk)) || strings.Contains(string(b), "ticket=") {
		t.Fatal("the ticket is in the audit file")
	}
}

func TestAnAuditLineThatCannotBeWrittenIsSaidAndNeverStopsTheReset(t *testing.T) {
	r, st, _ := loginRig(t, "oidc")
	if err := os.Mkdir(st.Path+".audit", 0o700); err != nil { // the audit file cannot be opened
		t.Fatal(err)
	}
	if code := runConsoleLogin([]string{"reset"}, r.deps); code != 0 {
		t.Fatalf("reset: %d %q", code, r.errb.String())
	}
	if !strings.Contains(r.errb.String(), "WARNING: the audit line could not be written") {
		t.Fatalf("stderr: %q", r.errb.String())
	}
	if rec, _ := st.Read(); !rec.Forced {
		t.Fatal("reset not done")
	}
}

func TestTheLoginCommandsRefuseRootButStatus(t *testing.T) {
	r, st, _ := loginRig(t, "both")
	r.deps.uid = 0
	for _, sub := range []string{"on", "off", "test", "reset"} {
		if code := runConsoleLogin([]string{sub}, r.deps); code == 0 || !strings.Contains(r.errb.String(), "not as root") {
			t.Errorf("%s as root: %d %q", sub, code, r.errb.String())
		}
	}
	if _, err := os.Stat(st.Path); err == nil {
		t.Fatal("root wrote the state file")
	}
	if code := runConsoleLogin([]string{"status"}, r.deps); code != 0 {
		t.Fatalf("status as root: %d", code)
	}
}

func TestStatusSaysWhetherThePlaceOfTheStateFileIsRefused(t *testing.T) {
	r, st, _ := loginRig(t, "both")
	runConsoleLogin([]string{"status"}, r.deps)
	if !strings.Contains(r.out.String(), "place: ok") {
		t.Fatalf("%q", r.out.String())
	}
	if err := os.Chmod(filepath.Dir(st.Path), 0o777); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(filepath.Dir(st.Path), 0o700)
	r.out.Reset()
	if code := runConsoleLogin([]string{"status"}, r.deps); code != 0 || !strings.Contains(r.out.String(), "place: REFUSED") {
		t.Fatalf("%d %q", code, r.out.String())
	}
}

func TestStatusSaysThePlaceFirstEvenWhenTheFileCannotBeReadAndNothingInProxy(t *testing.T) {
	r, st, _ := loginRig(t, "both")
	if err := os.Symlink("/nonexistent", st.Path); err != nil {
		t.Fatal(err)
	}
	r.out.Reset()
	if code := runConsoleLogin([]string{"status"}, r.deps); code == 0 || !strings.Contains(r.out.String(), "place: REFUSED") || !strings.Contains(r.out.String(), "not a regular file") {
		t.Fatalf("%d %q", code, r.out.String())
	}
	p, _, _ := loginRig(t, "proxy")
	p.out.Reset()
	runConsoleLogin([]string{"status"}, p.deps)
	if strings.Contains(p.out.String(), "place:") {
		t.Fatalf("proxy mode prints a place line: %q", p.out.String())
	}
}

// GUARDS (task #2327, table of #2323): `console login on|off|reset` act on a console that is running, without a restart and without asking; each says so, and `off` and `reset` say that the people
// signed in through the provider are signed out at the console's next request. Nothing is asked: `reset` is the way back in and must work whatever else is wrong.
func TestLoginOnOffAndResetSayThatARunningConsoleAppliesThemAtOnce(t *testing.T) {
	r, st, set := loginRig(t, "both")
	if err := st.Test(set, "abc-123"); err != nil {
		t.Fatal(err)
	}
	say := func(sub string) string {
		r.out.Reset()
		r.errb.Reset()
		if code := runConsoleLogin([]string{sub}, r.deps); code != 0 {
			t.Fatalf("%s: %d %q", sub, code, r.errb.String())
		}
		return r.out.String()
	}
	on := say("on")
	if !strings.Contains(on, "the provider is on") || !strings.Contains(on, "A running console applies this at its next request") || strings.Contains(on, "signed out") {
		t.Errorf("on: %q", on)
	}
	off := say("off")
	if !strings.Contains(off, "the provider is off") || !strings.Contains(off, "A running console applies this at its next request") || !strings.Contains(off, "signed in through the provider is signed out") {
		t.Errorf("off: %q", off)
	}
	reset := say("reset")
	if !strings.Contains(reset, "Restart is not needed") || !strings.Contains(reset, "A running console applies this at its next request") || !strings.Contains(reset, "signed in through the provider is signed out") {
		t.Errorf("reset: %q", reset)
	}
	// a refused command says none of it
	r2, _, _ := loginRig(t, "oidc")
	if code := runConsoleLogin([]string{"off"}, r2.deps); code == 0 || strings.Contains(r2.out.String()+r2.errb.String(), "applies this") {
		t.Errorf("a refused off says it applied: %q %q", r2.out.String(), r2.errb.String())
	}
	// and nothing asks: no input is read (the rig has no stdin)
}
