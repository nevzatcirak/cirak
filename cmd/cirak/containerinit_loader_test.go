package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// FIX-2491 (review #2502 P2-2, P1-1..3): the first start is proved by the loader, not by the parser alone. `container-init` writes, then `cirak config check` (the very validators the start runs)
// reads what it wrote, once plain and once with the environment the compose file gives the `cirak` service. Each of the three P1 would have failed this test in one line.

// composeEnv is the `environment:` list of one service of a compose file, as KEY=VALUE pairs (the file is plain: two-space services, `- K=V` items).
func composeEnv(t *testing.T, file, service string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{}
	in, listed := false, false
	for _, l := range strings.Split(string(raw), "\n") {
		switch {
		case l == "  "+service+":":
			in, listed = true, false
		case in && strings.HasPrefix(l, "  ") && !strings.HasPrefix(l, "   ") && strings.TrimSpace(l) != "":
			in, listed = false, false
		case in && l == "    environment:":
			listed = true
		case in && listed && strings.HasPrefix(l, "      - "):
			kv := strings.SplitN(strings.TrimPrefix(l, "      - "), "=", 2)
			if len(kv) == 2 {
				env[kv[0]] = kv[1]
			}
		case in && listed && !strings.HasPrefix(l, "      "):
			listed = false
		}
	}
	return env
}

func configCheckWith(t *testing.T, env map[string]string) (int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	var environ []string
	for k, v := range env {
		environ = append(environ, k+"="+v)
	}
	code := runConfig([]string{"check"}, func(k string) string { return env[k] }, environ, os.Getuid(), &out, &errb)
	return code, out.String() + errb.String()
}

func TestTheFileTheFirstStartWritesIsOneTheLoaderAcceptsPlainAndWithTheComposeEnvironment(t *testing.T) {
	c := newCI(t)
	if code, _, e := c.run(c.args()); code != 0 {
		t.Fatalf("first start: %s", e)
	}
	cfg := filepath.Join(c.dir, "config.json")
	if fi, _ := os.Stat(cfg); fi.Mode().Perm() != 0o600 { // the loader accepts exactly 0600 (internal/config/file.go)
		t.Errorf("config.json is %v: the loader refuses anything but 0600", fi.Mode().Perm())
	}
	home := t.TempDir()
	base := map[string]string{"CIRAK_CONFIG": cfg, "HOME": home, "XDG_STATE_HOME": filepath.Join(home, "state"), "PATH": os.Getenv("PATH")}
	if code, out := configCheckWith(t, base); code == 2 || strings.Contains(out, "REFUSED") {
		t.Errorf("config check on what the first start wrote (plain): exit %d\n%s", code, out)
	}
	env := composeEnv(t, filepath.Join("..", "..", "deploy", "cirak-container", "compose.filtered.yaml"), "cirak")
	if env["CIRAK_CONFIG"] == "" {
		t.Fatal("no environment found for the cirak service of compose.filtered.yaml (the parser of this test is wrong)")
	}
	withCompose := map[string]string{}
	for k, v := range base {
		withCompose[k] = v
	}
	for k, v := range env {
		if k != "CIRAK_CONFIG" && k != "HOME" && k != "XDG_STATE_HOME" { // those three name the volume's paths of the container, the test's are in its temp directory
			withCompose[k] = v
		}
	}
	if code, out := configCheckWith(t, withCompose); code == 2 || strings.Contains(out, "REFUSED") {
		t.Errorf("config check with the environment of the compose file's cirak service: exit %d\n%s", code, out)
	}
}

// With the workspace flags the first start writes the part the filtered mode needs, daemon uid included (D189), and the loader accepts it as the compose file would run it.
func TestTheWorkspacePartOfTheFirstStartNeedsTheDaemonsUIDAndTheLoaderAcceptsIt(t *testing.T) {
	c := newCI(t)
	tpl := filepath.Join(c.dir, "workspaces.json")
	if err := os.WriteFile(tpl, []byte(`{"formatVersion":2,"templates":{}}`), 0o640); err != nil {
		t.Fatal(err)
	}
	extra := []string{"--with-workspaces", "--templates", tpl, "--state-dir", filepath.Join(c.dir, "ws"), "--artifact-dir", filepath.Join(c.dir, "art"), "--docker-host", "unix://" + filepath.Join(c.dir, "f.sock")}
	if code, _, e := c.run(c.args(extra...)); code == 0 || !strings.Contains(e, "--daemon-uid") {
		t.Fatalf("with no daemon uid: %d %q", code, e)
	}
	for _, bad := range []string{"0", "2147483648"} {
		if code, _, _ := c.run(c.args(append(extra, "--daemon-uid", bad)...)); code == 0 {
			t.Errorf("daemon uid %s accepted", bad)
		}
	}
	if code, _, e := c.run(c.args(append(extra, "--daemon-uid", "1005")...)); code != 0 {
		t.Fatalf("with the daemon uid: %s", e)
	}
	raw, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	if !strings.Contains(string(raw), `"daemon_uid": "1005"`) {
		t.Errorf("the configuration lacks the daemon uid:\n%s", raw)
	}
}
