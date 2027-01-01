package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// TRIAL-FIX-6 (#3122): the first start switches the Claude Code adapter on, in single_user mode, with the command and the pin where the parts are, and writes no login or token. Without
// --claude-version the adapter stays off.

func tfClaudeArgs(c *ci, tpl string, extra ...string) []string {
	base := []string{"--apps-dir", filepath.Join(c.dir, "parts", "apps"), "--egress-proxy-image", tfProxy, "--default-template", "default"}
	return tfArgs(c, tpl, append(base, extra...)...)
}

func TestTheFirstStartSwitchesTheClaudeAdapterOnWithTheCommandAndThePinWhereThePartsAre(t *testing.T) {
	c := newCI(t)
	tpl := tfTemplates(t, c, "claudecode")
	if code, _, errb := c.run(tfClaudeArgs(c, tpl, "--claude-version", "2.1.4")); code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	raw, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	f, err := config.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"harness.claude.mode": "single_user", "harness.claude.command": filepath.Join(c.dir, "parts", "apps", "bin", "claude"), "harness.claude.versions": "2.1.4", "harness.claude.home": "/var/lib/cirak"} {
		if f.Values[k].Str != want {
			t.Errorf("%s = %q, want %q", k, f.Values[k].Str, want)
		}
	}
	if s := string(raw); strings.Contains(strings.ToLower(s), "oauth") || strings.Contains(s, "credentials") || strings.Contains(s, "api_key") {
		t.Errorf("the configuration holds something of a login:\n%s", s)
	}
}

func TestWithoutAPinTheClaudeAdapterStaysOff(t *testing.T) {
	c := newCI(t)
	tpl := tfTemplates(t, c, "claudecode")
	if code, _, errb := c.run(tfClaudeArgs(c, tpl)); code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	raw, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["harness"]; ok {
		t.Errorf("a harness part was written with no pin:\n%s", raw)
	}
}

func TestThePinIsCheckedBeforeAByteIsWritten(t *testing.T) {
	for name, extra := range map[string][]string{
		"not a version":        {"--claude-version", "latest"},
		"a version and a flag": {"--claude-version", "2.1.4 --x"},
		"a relative home":      {"--claude-version", "2.1.4", "--claude-home", "home"},
		"the root as home":     {"--claude-version", "2.1.4", "--claude-home", "/"},
	} {
		c := newCI(t)
		tpl := tfTemplates(t, c, "claudecode")
		code, _, errb := c.run(tfClaudeArgs(c, tpl, extra...))
		if code == 0 {
			t.Errorf("%s: exit 0 %q", name, errb)
		}
		if _, err := os.Stat(filepath.Join(c.dir, "config.json")); err == nil {
			t.Errorf("%s: a configuration was written", name)
		}
	}
	c := newCI(t) // the pin without the parts it is in
	tpl := tfTemplates(t, c, "claudecode")
	code, _, errb := c.run(tfArgs(c, tpl, "--egress-proxy-image", tfProxy, "--default-template", "default", "--claude-version", "2.1.4"))
	if code == 0 || !strings.Contains(errb, "--claude-version needs --with-workspaces and --apps-dir") {
		t.Errorf("no parts: exit %d %q", code, errb)
	}
}

// an upgraded image's parts are in another directory: the command follows them, the pin stays
func TestSetAppsDirMovesTheClaudeCommandWithTheParts(t *testing.T) {
	c := newCI(t)
	tpl := tfTemplates(t, c, "claudecode")
	if code, _, errb := c.run(tfClaudeArgs(c, tpl, "--claude-version", "2.1.4")); code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	next := filepath.Join(c.dir, "parts", "apps-v0.9.1")
	if code, _, errb := c.run([]string{"--config", filepath.Join(c.dir, "config.json"), "--set-apps-dir", next}); code != 0 {
		t.Fatalf("set-apps-dir: exit %d: %s", code, errb)
	}
	raw, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	f, err := config.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Values["harness.claude.command"].Str != filepath.Join(next, "bin", "claude") || f.Values["harness.claude.versions"].Str != "2.1.4" || f.Values["workspace.apps_dir"].Str != next {
		t.Errorf("command %q versions %q apps_dir %q", f.Values["harness.claude.command"].Str, f.Values["harness.claude.versions"].Str, f.Values["workspace.apps_dir"].Str)
	}
}

// FIX-3109 (P3-2 of #3114): the shape of --egress-proxy-image is pinned at the first step: a name with a tag and no digest, a short digest and a name with a space are refused before a byte is written.
func TestTheEgressProxyImageMustBePinnedByDigestAtTheFirstStep(t *testing.T) {
	for name, img := range map[string]string{
		"a tag only":         "registry.example/cirak-egress-proxy:latest",
		"a short digest":     "registry.example/cirak-egress-proxy@sha256:0123",
		"a space in it":      "registry.example/cirak egress@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
		"an upper-case name": "Registry.Example/Proxy@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
	} {
		c := newCI(t)
		tpl := tfTemplates(t, c, "claudecode")
		code, _, errb := c.run(tfArgs(c, tpl, "--egress-proxy-image", img, "--default-template", "default"))
		if code == 0 || !strings.Contains(errb, "egress") {
			t.Errorf("%s: exit %d %q", name, code, errb)
		}
		if _, err := os.Stat(filepath.Join(c.dir, "config.json")); err == nil {
			t.Errorf("%s: a configuration was written", name)
		}
	}
}

// D256 (TRIAL-FIX-8): the daemon's user map is the operator's statement in the configuration, judged with the Bridge's own rules before a byte is written.
func TestTheFirstStartWritesTheDaemonsUserMapTheOperatorStated(t *testing.T) {
	const m = "0 1005 1;1 100000 65536"
	c := newCI(t)
	tpl := tfTemplates(t, c, "claudecode")
	if code, _, errb := c.run(tfClaudeArgs(c, tpl, "--uid-map", m)); code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	raw, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	f, err := config.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Values["workspace.docker.uid_map"].Str != m {
		t.Errorf("workspace.docker.uid_map = %q", f.Values["workspace.docker.uid_map"].Str)
	}
	c2 := newCI(t) // none stated: the key is not written (the map is read from /proc, as on a host)
	if code, _, errb := c2.run(tfClaudeArgs(c2, tfTemplates(t, c2, "claudecode"))); code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	if raw, _ := os.ReadFile(filepath.Join(c2.dir, "config.json")); strings.Contains(string(raw), "uid_map") {
		t.Errorf("a map was written that nobody stated:\n%s", raw)
	}
}

func TestAStatedUserMapIsRefusedBeforeAByteIsWritten(t *testing.T) {
	for name, m := range map[string]string{
		"a word":                       "0 1005 x",
		"two fields":                   "0 1005",
		"an empty range":               "0 1005 0",
		"id 0 is another user's":       "0 1006 1;1 100000 65536",
		"no id 0":                      "1 100000 65536",
		"a payload":                    "0 1005 1;1 100000 65536\"}",
		"more lines than the kernel's": strings.Repeat("1 100000 1;", 341) + "0 1005 1",
	} {
		c := newCI(t)
		code, _, errb := c.run(tfClaudeArgs(c, tfTemplates(t, c, "claudecode"), "--uid-map", m))
		if code == 0 || !strings.Contains(errb, "--uid-map") {
			t.Errorf("%s: exit %d %q", name, code, errb)
		}
		if _, err := os.Stat(filepath.Join(c.dir, "config.json")); err == nil {
			t.Errorf("%s: a configuration was written", name)
		}
	}
	c := newCI(t) // the statement without the workspace part
	if code, _, errb := c.run(c.args("--uid-map", "0 1005 1")); code == 0 || !strings.Contains(errb, "--with-workspaces") {
		t.Errorf("no workspace part: exit %d %q", code, errb)
	}
}
