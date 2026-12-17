package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Task #1185 (rc.8 live finding): the attach extension's settings were unset on the live host. `cirak console install-extension --print-settings` prints the
// code-server settings.json keys of the extension from the effective configuration: never a secret value (the OpenCode password stays a file path), never a URL
// with userinfo, and never a consoleUrl that is not loopback. What it cannot print is a note on stderr and exit 1.

const settingsPwCanary = "PW-CANARY-7f3a91"

func settingsRig(t *testing.T, env map[string]string, onPath map[string]string) (consoleDeps, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	d := t.TempDir()
	old := systemConfigPath
	systemConfigPath = filepath.Join(d, "no-system-config.json")
	t.Cleanup(func() { systemConfigPath = old })
	var out, errb bytes.Buffer
	home := filepath.Join(d, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	deps := consoleDeps{ctx: context.Background(), uid: uint32(os.Geteuid()), home: func() (string, error) { return home, nil }, stdout: &out, stderr: &errb,
		env: func(k string) string { return env[k] },
		lookPath: func(n string) (string, error) {
			if p, ok := onPath[n]; ok {
				return p, nil
			}
			return "", errors.New("not found")
		}}
	return deps, &out, &errb
}

func printedSettings(t *testing.T, out *bytes.Buffer) map[string]string {
	t.Helper()
	got := map[string]string{}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout is not one JSON object of strings: %v\n%s", err, out.String())
	}
	return got
}

func TestPrintSettingsPrintsTheExtensionKeysFromTheEffectiveConfiguration(t *testing.T) {
	env := map[string]string{
		"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090", "OPENCODE_URL": "http://127.0.0.1:4096", "OPENCODE_SERVER_USERNAME": "cirak-oc",
		"OPENCODE_SERVER_PASSWORD_FILE": "/home/cirak/.secrets/opencode.password", "CIRAK_CLAUDE_COMMAND": "/opt/claude/bin/claude",
	}
	d, out, errb := settingsRig(t, env, map[string]string{"opencode": "/usr/local/bin/opencode"})
	if code := runConsole([]string{"install-extension", "--print-settings"}, d); code != 0 {
		t.Fatalf("exit %d, stderr %s", code, errb)
	}
	want := map[string]string{
		"cirakAttach.consoleUrl": "http://127.0.0.1:8090", "cirakAttach.opencodeBinary": "/usr/local/bin/opencode", "cirakAttach.opencodeUrl": "http://127.0.0.1:4096",
		"cirakAttach.opencodeUsername": "cirak-oc", "cirakAttach.opencodePasswordFile": "/home/cirak/.secrets/opencode.password", "cirakAttach.claudeBinary": "/opt/claude/bin/claude",
	}
	got := printedSettings(t, out)
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s = %q, want %q (all: %v)", k, got[k], v, got)
		}
	}
	if !strings.Contains(errb.String(), "cirakAttach.claudeConfigDir") {
		t.Fatalf("the worker profile's CLAUDE_CONFIG_DIR is not in the configuration: a note must say so, got %q", errb)
	}
}

func TestPrintSettingsUsesTheDefaultOpenCodeURLAndLeavesTheDefaultUsernameOut(t *testing.T) {
	d, out, errb := settingsRig(t, map[string]string{"CIRAK_DASHBOARD_ADDR": "[::1]:8090", "OPENCODE_SERVER_USERNAME": "opencode", "OPENCODE_SERVER_PASSWORD_FILE": "/p/pw"},
		map[string]string{"opencode": "/bin/opencode"})
	if code := runConsole([]string{"install-extension", "--print-settings"}, d); code != 0 {
		t.Fatalf("exit %d, stderr %s", code, errb)
	}
	got := printedSettings(t, out)
	if got["cirakAttach.opencodeUrl"] != "http://127.0.0.1:4096" || got["cirakAttach.consoleUrl"] != "http://[::1]:8090" {
		t.Fatalf("%v", got)
	}
	if _, ok := got["cirakAttach.opencodeUsername"]; ok {
		t.Fatalf("the default username is not printed: %v", got)
	}
}

func TestPrintSettingsPrintsTheDashboardSocketAsConsoleSocket(t *testing.T) {
	// task #1201 (D72 item 2, ADR-037 DESIGN-QUESTION 2 option (a)): the rc.8 host's dashboard is a Unix socket; the extension reads it directly, so the
	// socket's path is printed as cirakAttach.consoleSocket and no consoleUrl is printed (the extension takes exactly one of the two)
	d, out, errb := settingsRig(t, map[string]string{"CIRAK_DASHBOARD_SOCKET": "/run/user/1000/cirak/dash.sock", "OPENCODE_SERVER_PASSWORD_FILE": "/p/pw"},
		map[string]string{"opencode": "/bin/opencode"})
	if code := runConsole([]string{"install-extension", "--print-settings"}, d); code != 0 {
		t.Fatalf("a socket is a console the extension can read: exit 0, got %d, stderr %s", code, errb)
	}
	got := printedSettings(t, out)
	if got["cirakAttach.consoleSocket"] != "/run/user/1000/cirak/dash.sock" {
		t.Fatalf("consoleSocket must be dashboard.socket: %v", got)
	}
	if _, ok := got["cirakAttach.consoleUrl"]; ok {
		t.Fatalf("no consoleUrl may be printed beside a consoleSocket: %v", got)
	}
	if strings.Contains(errb.String(), "cirakAttach.consoleUrl") || strings.Contains(errb.String(), "cirakAttach.consoleSocket") {
		t.Fatalf("no console note is due when the socket is printed: %q", errb)
	}
	// an address prints consoleUrl and never consoleSocket
	d2, out2, errb2 := settingsRig(t, map[string]string{"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090", "OPENCODE_SERVER_PASSWORD_FILE": "/p/pw"}, map[string]string{"opencode": "/bin/opencode"})
	if code := runConsole([]string{"install-extension", "--print-settings"}, d2); code != 0 {
		t.Fatalf("exit %d, stderr %s", code, errb2)
	}
	if got2 := printedSettings(t, out2); got2["cirakAttach.consoleSocket"] != "" || got2["cirakAttach.consoleUrl"] != "http://127.0.0.1:8090" {
		t.Fatalf("an address prints consoleUrl only: %v", got2)
	}
}

func TestPrintSettingsRefusesADashboardSocketThatIsNotAnAbsoluteCleanPath(t *testing.T) {
	for _, sock := range []string{"run/dash-canary.sock", "/run//dash-canary.sock", "/run/x/../dash-canary.sock", "/run/dash-canary.sock/"} {
		d, out, errb := settingsRig(t, map[string]string{"CIRAK_DASHBOARD_SOCKET": sock, "OPENCODE_SERVER_PASSWORD_FILE": "/p/pw"}, map[string]string{"opencode": "/bin/opencode"})
		if code := runConsole([]string{"install-extension", "--print-settings"}, d); code != 1 {
			t.Fatalf("%q: exit 1, got %d", sock, code)
		}
		got := printedSettings(t, out)
		if got["cirakAttach.consoleSocket"] != "" || got["cirakAttach.consoleUrl"] != "" {
			t.Fatalf("%q: %v", sock, got)
		}
		if !strings.Contains(errb.String(), "cirakAttach.consoleSocket") || strings.Contains(errb.String(), "dash-canary") {
			t.Fatalf("%q: the note names the key and never the path: %q", sock, errb)
		}
	}
}

func TestPrintSettingsSaysWhenNoConsoleIsConfigured(t *testing.T) {
	d, out, errb := settingsRig(t, map[string]string{"OPENCODE_SERVER_PASSWORD_FILE": "/p/pw"}, map[string]string{"opencode": "/bin/opencode"})
	if code := runConsole([]string{"install-extension", "--print-settings"}, d); code != 1 {
		t.Fatalf("no console: exit 1, got %d", code)
	}
	got := printedSettings(t, out)
	if got["cirakAttach.consoleSocket"] != "" || got["cirakAttach.consoleUrl"] != "" {
		t.Fatalf("%v", got)
	}
	for _, w := range []string{"cirakAttach.consoleSocket", "cirakAttach.consoleUrl", "dashboard.socket", "dashboard.addr"} {
		if !strings.Contains(errb.String(), w) {
			t.Fatalf("the note must name %q: %q", w, errb)
		}
	}
}

func TestPrintSettingsNeverPrintsASecretOrAURLWithUserinfo(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"an inline password":       {"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090", "OPENCODE_SERVER_PASSWORD": settingsPwCanary},
		"userinfo in the URL":      {"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090", "OPENCODE_URL": "http://oc:" + settingsPwCanary + "@127.0.0.1:4096", "OPENCODE_SERVER_PASSWORD_FILE": "/p/pw"},
		"a credential, unresolved": {"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090", "CIRAK_OPENCODE_PASSWORD_CREDENTIAL": "opencode-" + settingsPwCanary},
	} {
		t.Run(name, func(t *testing.T) {
			d, out, errb := settingsRig(t, env, map[string]string{"opencode": "/bin/opencode"})
			code := runConsole([]string{"install-extension", "--print-settings"}, d)
			if strings.Contains(out.String()+errb.String(), settingsPwCanary) {
				t.Fatalf("a secret reached the output: %s %s", out, errb)
			}
			if code != 1 {
				t.Fatalf("exit 1 when the password or the URL cannot be printed, got %d (%s)", code, errb)
			}
			got := printedSettings(t, out)
			if _, ok := got["cirakAttach.opencodePasswordFile"]; ok && name != "userinfo in the URL" {
				t.Fatalf("%v", got)
			}
			if _, ok := got["cirakAttach.opencodeUrl"]; ok && name == "userinfo in the URL" {
				t.Fatalf("a URL with userinfo is never printed: %v", got)
			}
			why := map[string]string{"an inline password": "set inline", "userinfo in the URL": "not a plain loopback URL", "a credential, unresolved": "systemd credential"}[name]
			if !strings.Contains(errb.String(), why) {
				t.Fatalf("the note must give the reason %q: %q", why, errb)
			}
		})
	}
}

func TestPrintSettingsRefusesANonLoopbackOpenCodeURLAndAMissingClient(t *testing.T) {
	d, out, errb := settingsRig(t, map[string]string{"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090", "OPENCODE_URL": "http://10.0.0.5:4096", "OPENCODE_SERVER_PASSWORD_FILE": "/p/pw"}, nil)
	if code := runConsole([]string{"install-extension", "--print-settings"}, d); code != 1 {
		t.Fatalf("exit %d", code)
	}
	got := printedSettings(t, out)
	if _, ok := got["cirakAttach.opencodeUrl"]; ok {
		t.Fatalf("the extension accepts a loopback URL only: %v", got)
	}
	if _, ok := got["cirakAttach.opencodeBinary"]; ok {
		t.Fatalf("no opencode on PATH: %v", got)
	}
	for _, w := range []string{"cirakAttach.opencodeUrl", "cirakAttach.opencodeBinary"} {
		if !strings.Contains(errb.String(), w) {
			t.Fatalf("a note must name %s: %q", w, errb)
		}
	}
}

func TestPrintSettingsTakesNoOtherFlagAndWritesNothing(t *testing.T) {
	for _, args := range [][]string{
		{"install-extension", "--print-settings", "--check"},
		{"install-extension", "--print-settings", "--vsix", "/tmp/x.vsix"},
		{"install-extension", "--print-settings", "--code-server", "/bin/code-server"},
		{"install-extension", "--print-settings", "--from-release", "v0.1.0"}, // merge of #1115 with #1185: the two modes exclude each other
		{"install-extension", "--print-settings", "extra"},
	} {
		r := &extRun{}
		d, _, _ := settingsRig(t, map[string]string{"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090"}, nil)
		d.runCmd = r.run
		if code := runConsole(args, d); code != 2 {
			t.Fatalf("%v: exit %d, want 2", args, code)
		}
		if len(r.calls) != 0 {
			t.Fatalf("%v ran %v", args, r.calls)
		}
	}
	// --print-settings itself runs no command at all
	r := &extRun{}
	d, _, _ := settingsRig(t, map[string]string{"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090", "OPENCODE_SERVER_PASSWORD_FILE": "/p/pw"}, map[string]string{"opencode": "/bin/opencode"})
	d.runCmd = r.run
	_ = runConsole([]string{"install-extension", "--print-settings"}, d)
	if len(r.calls) != 0 {
		t.Fatalf("ran %v", r.calls)
	}
}

// ---- review #1189 (task #1194) ---------------------------------------------------------------------------------------------------------------------------------

// F3: a dashboard configuration that does not load is not "no dashboard address": the note says what is wrong (the key names only, never a value).
func TestPrintSettingsSaysWhenTheDashboardConfigurationItselfIsNotValid(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"address and socket both set": {"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090", "CIRAK_DASHBOARD_SOCKET": "/run/cirak/secret-socket-path.sock"},
		"a non-loopback address":      {"CIRAK_DASHBOARD_ADDR": "10.9.8.7:8090"},
		"an IPv4-mapped address":      {"CIRAK_DASHBOARD_ADDR": "[::ffff:127.0.0.1]:8090"},
		"an address with no port":     {"CIRAK_DASHBOARD_ADDR": "127.0.0.1"},
	} {
		d, out, errb := settingsRig(t, env, map[string]string{"opencode": "/bin/opencode"})
		if code := runConsole([]string{"install-extension", "--print-settings"}, d); code != 1 {
			t.Errorf("%s: exit %d", name, code)
		}
		if _, ok := printedSettings(t, out)["cirakAttach.consoleUrl"]; ok {
			t.Errorf("%s: a consoleUrl was printed", name)
		}
		e := errb.String()
		if strings.Contains(e, "no dashboard address is configured") || !strings.Contains(e, "cirakAttach.consoleUrl") || !strings.Contains(e, "not valid") {
			t.Errorf("%s: the note does not say the configuration is not valid: %q", name, e)
		}
		for _, leak := range []string{"secret-socket-path", "10.9.8.7", "ffff"} {
			if strings.Contains(e, leak) {
				t.Errorf("%s: the note carries a value (%s): %q", name, leak, e)
			}
		}
	}
	// and with nothing configured the old note stays
	d, _, errb := settingsRig(t, map[string]string{}, nil)
	_ = runConsole([]string{"install-extension", "--print-settings"}, d)
	if !strings.Contains(errb.String(), "no dashboard address is configured") {
		t.Errorf("nothing configured: %q", errb)
	}
}

// F6: what the extension's own rule refuses, the printer refuses: each of these is pinned (the code was right, the tests did not say so).
func TestPrintSettingsRefusesEveryShapeOfOpenCodeURLTheExtensionRefuses(t *testing.T) {
	for name, u := range map[string]string{
		"a query":              "http://127.0.0.1:4096/?x=1",
		"a query without path": "http://127.0.0.1:4096?x=1",
		"a bare question mark": "http://127.0.0.1:4096?",
		"a path":               "http://127.0.0.1:4096/api",
		"a fragment":           "http://127.0.0.1:4096/#f",
		"userinfo":             "http://u:p@127.0.0.1:4096",
		"a control character":  "http://127.0.0.1:4096\x01",
		"a newline":            "http://127.0.0.1:4096\n",
		"a trailing space":     "http://127.0.0.1:4096 ",
		"another scheme":       "ftp://127.0.0.1:4096",
		"a non-loopback host":  "http://127.0.0.2:4096",
		"a name that is not":   "http://example.com:4096",
	} {
		d, out, errb := settingsRig(t, map[string]string{"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090", "OPENCODE_URL": u, "OPENCODE_SERVER_PASSWORD_FILE": "/p/pw"}, map[string]string{"opencode": "/bin/opencode"})
		code := runConsole([]string{"install-extension", "--print-settings"}, d)
		if _, ok := printedSettings(t, out)["cirakAttach.opencodeUrl"]; ok || code != 1 {
			t.Errorf("%s: printed or exit %d: %s", name, code, out)
		}
		if !strings.Contains(errb.String(), "cirakAttach.opencodeUrl") {
			t.Errorf("%s: no note: %q", name, errb)
		}
		if strings.Contains(errb.String(), "x=1") || strings.Contains(errb.String(), "u:p") {
			t.Errorf("%s: the note carries a value: %q", name, errb)
		}
	}
}

func TestPrintSettingsPrintsOnlyAbsoluteCleanPathsForTheClientAndThePasswordFile(t *testing.T) {
	for name, p := range map[string]string{"a relative file": "pw", "a file that is not clean": "/p/../pw", "a double slash": "/p//pw", "a trailing slash": "/p/pw/", "the root": "/"} {
		d, out, errb := settingsRig(t, map[string]string{"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090", "OPENCODE_SERVER_PASSWORD_FILE": p}, map[string]string{"opencode": "/bin/opencode"})
		code := runConsole([]string{"install-extension", "--print-settings"}, d)
		if _, ok := printedSettings(t, out)["cirakAttach.opencodePasswordFile"]; ok || code != 1 || !strings.Contains(errb.String(), "cirakAttach.opencodePasswordFile") {
			t.Errorf("%s: printed or exit %d, note %q", name, code, errb)
		}
	}
	for name, p := range map[string]string{"a bare name from PATH": "opencode", "a relative path": "./opencode", "a path that is not clean": "/usr/bin/../bin/opencode"} {
		d, out, errb := settingsRig(t, map[string]string{"CIRAK_DASHBOARD_ADDR": "127.0.0.1:8090", "OPENCODE_SERVER_PASSWORD_FILE": "/p/pw"}, map[string]string{"opencode": p})
		code := runConsole([]string{"install-extension", "--print-settings"}, d)
		if _, ok := printedSettings(t, out)["cirakAttach.opencodeBinary"]; ok || code != 1 || !strings.Contains(errb.String(), "cirakAttach.opencodeBinary") {
			t.Errorf("%s: printed or exit %d, note %q", name, code, errb)
		}
	}
}
