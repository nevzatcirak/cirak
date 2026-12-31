package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// DOCKER-8-2 (2/5, D240): `container-init --apps-dir DIR` writes workspace.apps_dir, the directory of Cirak's parts (the wrapper and the agent), so a workspace made by a first install can be removed,
// exported and published from. It is the operator's directory, made by `cirak workspace apps build`: this command never makes it, and the Bridge's own check (checkAppsDir) refuses one inside the
// state tree, so this command refuses the same before a byte is written.

func appsInit(t *testing.T) (*ci, []string, string) {
	t.Helper()
	c := newCI(t)
	tpl := filepath.Join(c.dir, "workspaces.json")
	if err := os.WriteFile(tpl, []byte(`{"formatVersion":2,"templates":{}}`), 0o640); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(c.dir, "ws")
	base := []string{"--with-workspaces", "--templates", tpl, "--state-dir", state, "--artifact-dir", filepath.Join(c.dir, "art"), "--docker-host", "unix:///run/cirak-filter/docker.sock", "--daemon-uid", "1005"}
	return c, base, state
}

func TestTheAppsDirectoryIsWrittenWithTheWorkspacePartAndNeverMade(t *testing.T) {
	c, base, _ := appsInit(t)
	apps := filepath.Join(c.dir, "apps")
	if code, _, e := c.run(c.args(append(base, "--apps-dir", apps)...)); code != 0 {
		t.Fatalf("%s", e)
	}
	raw, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	f, err := config.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Values["workspace.apps_dir"].Str != apps {
		t.Errorf("workspace.apps_dir = %q, want %q", f.Values["workspace.apps_dir"].Str, apps)
	}
	if _, err := os.Lstat(apps); err == nil {
		t.Error("the parts directory was made by the init: it is the operator's, built by `cirak workspace apps build` (which refuses a directory that exists)")
	}
	// without the flag no apps_dir is written: a Cirak that has no parts says nothing of them
	c2, base2, _ := appsInit(t)
	if code, _, e := c2.run(c2.args(base2...)); code != 0 {
		t.Fatalf("%s", e)
	}
	raw2, _ := os.ReadFile(filepath.Join(c2.dir, "config.json"))
	if strings.Contains(string(raw2), "apps_dir") {
		t.Errorf("an apps_dir was written without --apps-dir: %s", raw2)
	}
}

func TestTheAppsDirectoryIsRefusedWhereTheBridgeWouldRefuseItBeforeAByteIsWritten(t *testing.T) {
	for name, rel := range map[string]string{ // the directory, relative to the rig's own (a fresh rig for each: a refusal must leave nothing, so the next case sees none)
		"relative":              "RELATIVE",
		"not clean":             "x/../apps",
		"the root":              "ROOT",
		"the state directory":   "ws",
		"inside the state tree": "ws/apps",
		"above the state tree":  ".",
	} {
		c, base, _ := appsInit(t)
		apps := filepath.Join(c.dir, rel)
		switch rel {
		case "RELATIVE":
			apps = "apps"
		case "ROOT":
			apps = "/"
		case "x/../apps":
			apps = c.dir + "/x/../apps"
		}
		code, _, e := c.run(c.args(append(append([]string{}, base...), "--apps-dir", apps)...))
		if code == 0 || !strings.Contains(e, "--apps-dir") {
			t.Errorf("%s: accepted (%d) %q", name, code, e)
		}
		for _, f := range []string{"config.json", "token", "tls.key"} {
			if _, err := os.Stat(filepath.Join(c.dir, f)); err == nil {
				t.Errorf("%s: %s was written before the refusal", name, f)
			}
		}
	}
	// an empty value is the flag not given (compose passes it so when no parts are set up)
	c, base, _ := appsInit(t)
	if code, _, e := c.run(c.args(append(append([]string{}, base...), "--apps-dir=")...)); code != 0 {
		t.Errorf("an empty --apps-dir: %d %s", code, e)
	}
}

func TestTheAppsDirectoryNeedsTheWorkspacePart(t *testing.T) {
	c := newCI(t)
	code, _, e := c.run(c.args("--apps-dir", filepath.Join(c.dir, "apps")))
	if code == 0 || !strings.Contains(e, "--with-workspaces") {
		t.Errorf("--apps-dir without --with-workspaces: %d %q", code, e)
	}
	if _, err := os.Stat(filepath.Join(c.dir, "config.json")); err == nil {
		t.Error("a configuration was written")
	}
}
