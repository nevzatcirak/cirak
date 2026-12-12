package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-038 W1: the workspace settings are checked at startup and by `cirak config check`, with the same function. Absent means the host provider and
// changes nothing; every other provider is refused until it is built (W2), after its keys, its templates file and its roots' templates are checked.

const wsTplFile = `{"formatVersion":1,"templates":{"go-worker":{"image":"registry.example/cirak-ws-go@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","harnesses":["opencode"],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`

func wsEnv(t *testing.T, tpl string, rootTemplate string, extra map[string]string) func(string) string {
	t.Helper()
	work := realDir(t)
	m := map[string]string{}
	if tpl != "" {
		p := filepath.Join(work, "templates.json")
		if err := os.WriteFile(p, []byte(tpl), 0o600); err != nil {
			t.Fatal(err)
		}
		m["CIRAK_WORKSPACE_TEMPLATES_FILE"] = p
	}
	if rootTemplate != "-" {
		root := filepath.Join(work, "root")
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := filepath.Join(work, "lifecycle.json")
		tk := ""
		if rootTemplate != "" {
			tk = `,"template":"` + rootTemplate + `"`
		}
		if err := os.WriteFile(cfg, []byte(`{"roots":[{"path":"`+root+`","modes":["archive"]`+tk+`}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		m["CIRAK_LIFECYCLE_CONFIG"] = cfg
		m["CIRAK_OVERLAY_DIR"] = filepath.Join(work, "ov")
	}
	for k, v := range extra {
		m[k] = v
	}
	return func(k string) string { return m[k] }
}

func TestWorkspaceStartupWithNothingSetIsTheHostProvider(t *testing.T) {
	s, err := workspaceStartup(func(string) string { return "" }, os.Geteuid())
	if err != nil || s.Provider != "host" {
		t.Fatalf("%+v %v", s, err)
	}
}

func TestWorkspaceStartupChecksATemplatesFileEvenWithTheHostProvider(t *testing.T) {
	if _, err := workspaceStartup(wsEnv(t, wsTplFile, "-", nil), os.Geteuid()); err != nil {
		t.Fatalf("a valid templates file: %v", err)
	}
	tag := strings.Replace(wsTplFile, "@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", ":latest", 1)
	_, err := workspaceStartup(wsEnv(t, tag, "-", nil), os.Geteuid())
	if err == nil || !strings.Contains(err.Error(), "workspace.templates_file") {
		t.Fatalf("a tag-only image: %v", err)
	}
	if _, err := workspaceStartup(wsEnv(t, `{"formatVersion":1,"templates":{},"x":1}`, "-", nil), os.Geteuid()); err == nil {
		t.Fatal("an unknown key was accepted")
	}
}

func TestWorkspaceStartupRefusesARootTemplateUnderTheHostProvider(t *testing.T) {
	env := wsEnv(t, wsTplFile, "go-worker", nil)
	_, err := workspaceStartup(env, os.Geteuid())
	if err == nil || !strings.Contains(err.Error(), "non-host") {
		t.Fatalf("a template on a host-provider root: %v", err)
	}
	if _, err := workspaceStartup(wsEnv(t, wsTplFile, "", nil), os.Geteuid()); err != nil {
		t.Fatalf("a root without a template: %v", err)
	}
}

// docker: the keys, the templates file and the roots are checked first; then the provider is refused because it is not built (W2).
func TestWorkspaceStartupRefusesDockerBecauseItIsNotBuilt(t *testing.T) {
	work := realDir(t)
	dockerKeys := map[string]string{
		"CIRAK_WORKSPACE_PROVIDER":     "docker",
		"CIRAK_WORKSPACE_STATE_DIR":    filepath.Join(work, "state"),
		"CIRAK_WORKSPACE_ARTIFACT_DIR": filepath.Join(work, "art"),
		"CIRAK_WORKSPACE_DOCKER_HOST":  "unix:///run/user/1005/docker.sock",
	}
	_, err := workspaceStartup(wsEnv(t, wsTplFile, "go-worker", dockerKeys), os.Geteuid())
	if err == nil || !strings.Contains(err.Error(), "not built") || !strings.Contains(err.Error(), "W2") {
		t.Fatalf("a complete docker configuration: %v", err)
	}
	// an unknown template on a root is reported as that, before the provider is
	_, err = workspaceStartup(wsEnv(t, wsTplFile, "nope", dockerKeys), os.Geteuid())
	if err == nil || !strings.Contains(err.Error(), "not in the templates file") {
		t.Fatalf("an unknown template: %v", err)
	}
	// a missing key is reported as that
	bad := map[string]string{"CIRAK_WORKSPACE_PROVIDER": "docker"}
	if _, err := workspaceStartup(wsEnv(t, wsTplFile, "-", bad), os.Geteuid()); err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("docker without its keys: %v", err)
	}
}

func TestConfigCheckReportsTheWorkspaceSettings(t *testing.T) {
	var out strings.Builder
	rep := &report{out: &out}
	checkWorkspace(rep, wsEnv(t, wsTplFile, "-", nil), os.Geteuid())
	if rep.refused != 0 || !strings.Contains(out.String(), "workspace") {
		t.Fatalf("refused %d: %q", rep.refused, out.String())
	}
	out.Reset()
	rep = &report{out: &out}
	checkWorkspace(rep, wsEnv(t, wsTplFile, "-", map[string]string{"CIRAK_WORKSPACE_PROVIDER": "kubernetes"}), os.Geteuid())
	if rep.refused != 1 || !strings.Contains(out.String(), "K1") {
		t.Fatalf("kubernetes: refused %d: %q", rep.refused, out.String())
	}
}
