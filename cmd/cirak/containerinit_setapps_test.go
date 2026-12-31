package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// DOCKER-8-2 (4/5, D240): an upgrade of the image brings the parts of ITS release, built in a new directory (the release changes the wrapper, and a container binds the parts by path, ADR-038 A15). The
// configuration names the directory, and the first start is the only thing that writes it: `container-init --config FILE --set-apps-dir DIR` changes that one value, in the file as it is,
// atomically, and nothing else. It is the operator's one-line way to follow the new directory without editing the file in the config volume by hand.

func startedWithApps(t *testing.T) (*ci, string, string) {
	t.Helper()
	c, base, state := appsInit(t)
	apps := filepath.Join(c.dir, "apps")
	if code, _, e := c.run(c.args(append(base, "--apps-dir", apps)...)); code != 0 {
		t.Fatalf("%s", e)
	}
	return c, apps, state
}

func (c *ci) setApps(dir string) (int, string, string) {
	return c.run([]string{"--config", filepath.Join(c.dir, "config.json"), "--set-apps-dir", dir})
}

func readJSON(t *testing.T, p string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSetAppsDirChangesThatOneValueAndNothingElse(t *testing.T) {
	c, _, _ := startedWithApps(t)
	cfg := filepath.Join(c.dir, "config.json")
	before := readJSON(t, cfg)
	oldMode := mustMode(t, cfg)
	next := filepath.Join(c.dir, "apps-v0.9.0")
	code, out, e := c.setApps(next)
	if code != 0 || !strings.Contains(out, next) {
		t.Fatalf("%d %q %q", code, out, e)
	}
	after := readJSON(t, cfg)
	ws := after["workspace"].(map[string]any)
	if ws["apps_dir"] != next {
		t.Errorf("apps_dir = %v", ws["apps_dir"])
	}
	// every other value is the same, key by key
	delete(ws, "apps_dir")
	bws := before["workspace"].(map[string]any)
	delete(bws, "apps_dir")
	bb, _ := json.Marshal(before)
	ab, _ := json.Marshal(after)
	if !bytes.Equal(bb, ab) {
		t.Errorf("something else changed:\n%s\n%s", bb, ab)
	}
	raw, _ := os.ReadFile(cfg)
	if _, err := config.Parse(raw); err != nil {
		t.Errorf("the file is not accepted by the program's own parser: %v", err)
	}
	if mustMode(t, cfg) != oldMode {
		t.Errorf("the mode changed: %v -> %v", oldMode, mustMode(t, cfg))
	}
	if ents, _ := filepath.Glob(cfg + ".*"); len(ents) != 0 {
		t.Errorf("a temporary file was left: %v", ents)
	}
	if _, err := os.Lstat(next); err == nil {
		t.Error("the directory was made: it is built by `cirak workspace apps build`, never here")
	}
	// the same value again: nothing to do, said so, the file untouched
	b1, _ := os.ReadFile(cfg)
	if code, out, _ := c.setApps(next); code != 0 || !strings.Contains(out, "already") {
		t.Errorf("the same value: %d %q", code, out)
	}
	if b2, _ := os.ReadFile(cfg); !bytes.Equal(b1, b2) {
		t.Error("the same value rewrote the file")
	}
}

func mustMode(t *testing.T, p string) os.FileMode {
	t.Helper()
	i, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return i.Mode().Perm()
}

func TestSetAppsDirRefusesWhatTheBridgeWouldRefuseAndLeavesTheFileAsItWas(t *testing.T) {
	c, _, state := startedWithApps(t)
	cfg := filepath.Join(c.dir, "config.json")
	was, _ := os.ReadFile(cfg)
	for name, dir := range map[string]string{
		"relative":              "apps-new",
		"not clean":             c.dir + "/x/../apps-new",
		"the root":              "/",
		"the state directory":   state,
		"inside the state tree": filepath.Join(state, "apps-new"),
		"above the state tree":  filepath.Dir(state),
		"empty":                 "",
	} {
		code, _, e := c.setApps(dir)
		if code == 0 || !strings.Contains(e, "--set-apps-dir") {
			t.Errorf("%s: accepted (%d) %q", name, code, e)
		}
		if now, _ := os.ReadFile(cfg); !bytes.Equal(now, was) {
			t.Fatalf("%s: the file changed", name)
		}
	}
	// a first start that has no workspace part has nothing to follow; no file at all is the first start not done; extra flags are refused
	c2 := newCI(t)
	if code, _, _ := c2.run(c2.args()); code != 0 {
		t.Fatal("plain")
	}
	if code, _, e := c2.setApps(filepath.Join(c2.dir, "apps")); code == 0 || !strings.Contains(e, "workspace") {
		t.Errorf("no workspace part: %d %q", code, e)
	}
	c3 := newCI(t)
	if code, _, e := c3.setApps(filepath.Join(c3.dir, "apps")); code == 0 || !strings.Contains(e, "first start") {
		t.Errorf("no configuration: %d %q", code, e)
	}
	if code, _, _ := c.run([]string{"--config", cfg, "--set-apps-dir", filepath.Join(c.dir, "n"), "--renew-cert"}); code == 0 {
		t.Error("--set-apps-dir with --renew-cert was accepted")
	}
	if code, _, _ := c.run([]string{"--config", cfg, "--set-apps-dir", filepath.Join(c.dir, "n"), "--principal", "x"}); code == 0 {
		t.Error("--set-apps-dir with another flag was accepted")
	}
	if now, _ := os.ReadFile(cfg); !bytes.Equal(now, was) {
		t.Error("a refused call changed the file")
	}
}
