package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
	"github.com/nevzatcirak/cirak/internal/console"
)

// FIX-2308 (P2-1 of #2321 D and #2322 C): every socket key of the schema is in the one list, and every listener walks that list.

func TestTheSocketListIsEverySocketKeyOfTheSchema(t *testing.T) {
	want := map[string]bool{}
	for _, k := range config.Keys {
		if strings.HasSuffix(k.Env, "_SOCKET") {
			want[k.Env] = true
		}
	}
	got := socketEnvKeys()
	if len(got) != len(want) || len(got) < 10 {
		t.Fatalf("the list has %d keys, the schema %d: %v", len(got), len(want), got)
	}
	for _, g := range got {
		if !want[g] {
			t.Errorf("%s is in the list and is not a socket key", g)
		}
	}
	for _, must := range []string{"CIRAK_ADMIN_SOCKET", "CIRAK_DASHBOARD_SOCKET", "CIRAK_CONSOLE_SOCKET", "CIRAK_CONSOLE_PROFILES_SOCKET", "CIRAK_CONSOLE_EXTENSIONS_SOCKET", "CIRAK_CONSOLE_WORKERS_SOCKET", envMachinesPairSocket} {
		if !want[must] {
			t.Errorf("%s is not a socket key of the schema", must)
		}
	}
}

// One case per socket key of the list: a new key cannot be missed.
func TestThePairSocketRefusesToShareAnyOtherSocketKey(t *testing.T) {
	for _, k := range socketEnvKeys() {
		if k == envMachinesPairSocket {
			continue
		}
		env, _ := pairEnv(t)
		env[k] = env[envMachinesPairSocket]
		if _, key, msg := machinesCheck(machinesEnv(env)); msg == "" || key != "machines.pair_socket" || !strings.Contains(msg, k) {
			t.Errorf("the pair socket shared with %s: %q %q", k, key, msg)
		}
		if h, err := openMachineHub(machinesEnv(env), false); err == nil || h != nil {
			t.Errorf("the pair socket shared with %s: the hub opened (%v)", k, err)
		}
	}
}

// Each listener's own check, against every other socket key.
func TestEveryWriteSocketRefusesToShareAnyOtherSocketKey(t *testing.T) {
	openers := []struct {
		self string
		open func(env func(string) string) error
	}{
		{"CIRAK_CONSOLE_EXTENSIONS_SOCKET", func(e func(string) string) error { _, err := openExtensionsSocket(e, nil, false); return err }},
		{"CIRAK_CONSOLE_PROFILES_SOCKET", func(e func(string) string) error { _, err := openProfilesSocket(e, nil, false); return err }},
		{"CIRAK_CONSOLE_WORKERS_SOCKET", func(e func(string) string) error { _, err := openWorkersSocket(e, nil, false); return err }},
		{"CIRAK_CONSOLE_WORKSPACES_SOCKET", func(e func(string) string) error { _, err := openWorkspacesSocket(e, nil, false); return err }},
		{"CIRAK_CONSOLE_LOGIN_SOCKET", func(e func(string) string) error { _, err := openLoginSocket(e, nil, false); return err }},
		{"CIRAK_CONSOLE_PROJECTS_SOCKET", func(e func(string) string) error {
			_, err := openProjectsSocketPublish(e, &projectsWiring{}, false, nil, nil, nil)
			return err
		}},
	}
	const path = "/run/user/1/shared.sock"
	for _, o := range openers {
		for _, other := range socketEnvKeys() {
			if other == o.self || socketsMayMatch(o.self, other) {
				continue
			}
			err := o.open(machinesEnv(map[string]string{o.self: path, other: path}))
			if err == nil || !strings.Contains(err.Error(), other) || !strings.Contains(err.Error(), "another socket") {
				t.Errorf("%s shared with %s: %v", o.self, other, err)
			}
		}
	}
}

func TestSharedSocketIgnoresUnsetKeysAndOnlyTheGateMayNameTheDashboardPath(t *testing.T) {
	if got := sharedSocket(machinesEnv(map[string]string{"CIRAK_ADMIN_SOCKET": "/a"}), "CIRAK_DASHBOARD_SOCKET"); got != "" {
		t.Errorf("an unset key shares: %q", got)
	}
	if got := sharedSocket(machinesEnv(nil), "CIRAK_ADMIN_SOCKET"); got != "" {
		t.Errorf("two unset keys share: %q", got)
	}
	env := machinesEnv(map[string]string{"CIRAK_DASHBOARD_SOCKET": "/d", "CIRAK_CONSOLE_SOCKET": "/d"})
	if got := sharedSocket(env, "CIRAK_DASHBOARD_SOCKET"); got != "" {
		t.Errorf("the gate's console.socket is the dashboard socket by design: %q", got)
	}
	if got := sharedSocket(machinesEnv(map[string]string{"CIRAK_ADMIN_SOCKET": "/d", "CIRAK_CONSOLE_SOCKET": "/d"}), "CIRAK_ADMIN_SOCKET"); got != "CIRAK_CONSOLE_SOCKET" {
		t.Errorf("console.socket shared with the admin socket: %q", got)
	}
}

// `cirak config check` refuses every pair of socket keys with one path (not only the pairing keys).
func TestConfigCheckRefusesTwoSocketKeysWithOnePath(t *testing.T) {
	keys := socketEnvKeys()
	for i, a := range keys {
		for _, b := range keys[i+1:] {
			if socketsMayMatch(a, b) {
				continue
			}
			rep := report{out: io.Discard}
			checkSocketsDistinct(&rep, machinesEnv(map[string]string{a: "/run/x.sock", b: "/run/x.sock"}))
			if rep.refused != 1 {
				t.Errorf("%s and %s on one path: %d refusals", a, b, rep.refused)
			}
		}
	}
	rep := report{out: io.Discard}
	checkSocketsDistinct(&rep, machinesEnv(map[string]string{"CIRAK_DASHBOARD_SOCKET": "/d", "CIRAK_CONSOLE_SOCKET": "/d", "CIRAK_ADMIN_SOCKET": "/a"}))
	if rep.refused != 0 {
		t.Errorf("the designed dashboard/console.socket pair was refused: %d", rep.refused)
	}
}

// As the real process: `cirak config check` says two socket keys on one path.
func TestBinaryConfigCheckRefusesTwoSocketKeysOnOnePath(t *testing.T) {
	bin := builtBinary(t)
	base := privDir(t)
	ws := filepath.Join(base, "ws")
	if err := os.Mkdir(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	cfg, tok := filepath.Join(base, "cfg", "config.json"), filepath.Join(base, "cfg", "token")
	env := []string{"XDG_STATE_HOME=" + filepath.Join(base, "state"), "XDG_CONFIG_HOME=" + filepath.Join(base, "xdg")}
	if out, code := run(t, bin, env, "init", "--yes", "--root", ws, "--session", "ses_bin", "--token-file", tok, "--config", cfg, "--listen", "127.0.0.1:1", "--opencode-url", "http://127.0.0.1:1"); code != 0 {
		t.Fatalf("init: exit %d\n%s", code, out)
	}
	same := filepath.Join(base, "run", "same.sock")
	out, code := run(t, bin, append(env, "CIRAK_MACHINES_PAIR_SOCKET="+same, "CIRAK_CONSOLE_PROFILES_SOCKET="+same), "config", "check", "--config", cfg)
	if !strings.Contains(out, "names the same path as") {
		t.Fatalf("two socket keys on one path were not said (exit %d):\n%s", code, out)
	}
	out, _ = run(t, bin, append(env, "CIRAK_MACHINES_PAIR_SOCKET="+same, "CIRAK_CONSOLE_PROFILES_SOCKET="+same+"2"), "config", "check", "--config", cfg)
	if strings.Contains(out, "names the same path as") {
		t.Fatalf("two different paths were said to be one:\n%s", out)
	}
}

// Review #2347 P3-3: the exemption is exactly one pair. (The loop above skips a pair the exemption names, so a widened exemption would not have been seen there.)
func TestTheExemptionIsExactlyTheConsoleGateAndTheDashboard(t *testing.T) {
	keys := socketEnvKeys()
	n := 0
	for _, a := range keys {
		for _, b := range keys {
			want := a == "CIRAK_CONSOLE_SOCKET" && b == "CIRAK_DASHBOARD_SOCKET" || a == "CIRAK_DASHBOARD_SOCKET" && b == "CIRAK_CONSOLE_SOCKET"
			if got := socketsMayMatch(a, b); got != want {
				t.Errorf("socketsMayMatch(%s, %s) = %v", a, b, got)
			}
			if want {
				n++
			}
		}
	}
	if n != 2 {
		t.Errorf("%d exempt ordered pairs, want the one pair both ways", n)
	}
}

// Review #2347 P3-4: three keys on one path are refused in the schema's order, the same lines every time.
func TestTheRefusalLinesOfSocketsOnOnePathComeInSchemaOrder(t *testing.T) {
	env := machinesEnv(map[string]string{console.EnvWorkersSocket: "/p", "CIRAK_ADMIN_SOCKET": "/p", console.EnvProjectsSocket: "/p", console.EnvProfilesSocket: "/p"})
	var first string
	for i := 0; i < 30; i++ {
		var b strings.Builder
		rep := report{out: &b}
		checkSocketsDistinct(&rep, env)
		if rep.refused != 6 {
			t.Fatalf("%d refusals, want 6 (every pair of four keys)", rep.refused)
		}
		if i == 0 {
			first = b.String()
			continue
		}
		if b.String() != first {
			t.Fatalf("the refusal lines changed order between runs:\n%s\n---\n%s", first, b.String())
		}
	}
}

// Review #2347 P3-1: the admin socket opener refuses a path another socket key has (the others do already); with it every pair, the dashboard's included, is refused at the start.
func TestTheAdminSocketRefusesAPathAnotherSocketHas(t *testing.T) {
	for _, other := range []string{"CIRAK_DASHBOARD_SOCKET", console.EnvProjectsSocket, envMachinesPairSocket} {
		env := machinesEnv(map[string]string{"CIRAK_ADMIN_SOCKET": "/run/x.sock", other: "/run/x.sock"})
		ln, err := openAdmin(env, false, nil, nil, nil, nil)
		if err == nil || !strings.Contains(err.Error(), other) {
			t.Errorf("admin = %s: err = %v, listener = %v", other, err, ln)
		}
	}
}
