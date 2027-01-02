package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// TRIAL-FIX-4 (#3106): the workspace part asks for what the Bridge would refuse at its first start: the egress proxy's image (every template that calls a model) and the template a cloned project's
// workspace is made from. Both are written to the configuration.

const tfImage = "registry.example/ws@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
const tfProxy = "registry.example/cirak-egress-proxy@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

func tfTemplates(t *testing.T, c *ci, harness string) string {
	t.Helper()
	p := filepath.Join(c.dir, "workspaces.json")
	body := `{"formatVersion":2,"templates":{"default":{"version":1,"image":"` + tfImage + `","harnesses":["` + harness + `"],"limits":{"cpus":1,"memory_mib":2048,"pids":512,"disk_gib":5},"egress":[]}}}`
	if err := os.WriteFile(p, []byte(body), 0o640); err != nil {
		t.Fatal(err)
	}
	return p
}

func tfArgs(c *ci, tpl string, extra ...string) []string {
	base := []string{"--with-workspaces", "--templates", tpl, "--state-dir", "/var/lib/cirak/ws", "--artifact-dir", filepath.Join(c.dir, "art"), "--docker-host", "unix:///run/cirak-filter/docker.sock", "--daemon-uid", "1005"}
	return c.args(append(base, extra...)...)
}

func TestATemplateThatCallsAModelNeedsTheEgressProxyImageAtTheFirstStep(t *testing.T) {
	for _, harness := range []string{"claudecode", "opencode"} {
		c := newCI(t)
		tpl := tfTemplates(t, c, harness)
		code, _, errb := c.run(tfArgs(c, tpl, "--default-template", "default"))
		if code == 0 || !strings.Contains(errb, "workspace.egress_proxy_image is required: template default runs "+harness) || !strings.Contains(errb, "--egress-proxy-image") {
			t.Errorf("%s with no image: exit %d %q", harness, code, errb)
		}
		if _, err := os.Stat(filepath.Join(c.dir, "config.json")); err == nil {
			t.Errorf("%s: a configuration was written that the Bridge would refuse", harness)
		}
	}
	c := newCI(t)
	tpl := tfTemplates(t, c, "claudecode")
	if code, _, errb := c.run(tfArgs(c, tpl, "--egress-proxy-image", tfProxy, "--default-template", "default")); code != 0 {
		t.Fatalf("with the image: %s", errb)
	}
	raw, _ := os.ReadFile(filepath.Join(c.dir, "config.json"))
	f, err := config.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{"workspace.egress_proxy_image": tfProxy, "workspace.default_template": "default"} {
		if f.Values[k].Str != want {
			t.Errorf("%s = %q, want %q", k, f.Values[k].Str, want)
		}
	}
}

func TestTheProxyImageAndTheDefaultTemplateAreCheckedBeforeAByteIsWritten(t *testing.T) {
	for name, c := range map[string]struct {
		extra []string
		want  string
	}{
		"an image not pinned by digest": {[]string{"--egress-proxy-image", "registry.example/proxy:latest"}, "pinned by digest"},
		"a template that is not there":  {[]string{"--egress-proxy-image", tfProxy, "--default-template", "nope"}, "--default-template"},
	} {
		ci := newCI(t)
		tpl := tfTemplates(t, ci, "claudecode")
		if code, _, errb := ci.run(tfArgs(ci, tpl, c.extra...)); code == 0 || !strings.Contains(errb, c.want) {
			t.Errorf("%s: exit %d %q", name, code, errb)
		}
		if _, err := os.Stat(filepath.Join(ci.dir, "config.json")); err == nil {
			t.Errorf("%s: a configuration was written", name)
		}
	}
	// the two flags are parts of the workspace part
	ci := newCI(t)
	if code, _, errb := ci.run(ci.args("--egress-proxy-image", tfProxy)); code == 0 || !strings.Contains(errb, "--with-workspaces") {
		t.Errorf("without --with-workspaces: exit %d %q", code, errb)
	}
}
