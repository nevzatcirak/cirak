package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR-038 A1 RG1 (task #1344): the registry keys are checked at startup and by `cirak config check`, validation only: the templates against the allowlist, and the
// credential file references by mode and owner. A docker configuration that passes both is then refused for the old reason only (the Bridge does not use it yet).
func TestDockerStartupChecksTheRegistryKeys(t *testing.T) {
	uid := os.Geteuid()
	deps := workspaceDeps{fs: goodSocketFS("/run/user/1005/docker.sock", 1005), procNet: netFor("", "")}
	state := filepath.Join(realDir(t), "state")
	base, _ := dockerStartupEnv(t, state, filepath.Join(realDir(t), "overlay"))
	with := func(extra map[string]string) func(string) string {
		return func(k string) string {
			if v, ok := extra[k]; ok {
				return v
			}
			return base(k)
		}
	}
	// the template's image is on registry.example: an allowlist without it refuses the template by name
	_, err := workspaceStartupWith(with(map[string]string{"CIRAK_WORKSPACE_REGISTRY_ALLOW": "ghcr.io"}), uid, deps)
	if err == nil || !strings.Contains(err.Error(), `template "go-worker"`) || !strings.Contains(err.Error(), "workspace.registry_allow") {
		t.Fatalf("an allowlist without the image's registry: %v", err)
	}
	// with it listed the registry checks pass, and only the old W3 refusal is left
	_, err = workspaceStartupWith(with(map[string]string{"CIRAK_WORKSPACE_REGISTRY_ALLOW": "ghcr.io,registry.example"}), uid, deps)
	if err == nil || !strings.Contains(err.Error(), "W3") {
		t.Fatalf("an allowlist with it: %v", err)
	}
	// an own registry whose credential file is group readable is refused, and the refusal never carries the content
	dir := realDir(t)
	cred := filepath.Join(dir, "reg.cred")
	if err := os.WriteFile(cred, []byte("FAKE-SECRET-CONTENT"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cred, 0o644); err != nil {
		t.Fatal(err)
	}
	ownKey := `[{"host":"reg.example.test:5000","credential_file":"` + cred + `"}]`
	_, err = workspaceStartupWith(with(map[string]string{"CIRAK_WORKSPACE_OWN_REGISTRIES": ownKey}), uid, deps)
	if err == nil || !strings.Contains(err.Error(), "must be mode 0600") || strings.Contains(err.Error(), "FAKE-SECRET") {
		t.Fatalf("a wide credential file: %v", err)
	}
	if err := os.Chmod(cred, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = workspaceStartupWith(with(map[string]string{"CIRAK_WORKSPACE_OWN_REGISTRIES": ownKey}), uid, deps)
	if err == nil || !strings.Contains(err.Error(), "W3") {
		t.Fatalf("a 0600 credential file: %v", err)
	}
	// the host provider refuses the keys instead of ignoring them
	_, err = workspaceStartupWith(func(k string) string { return map[string]string{"CIRAK_WORKSPACE_REGISTRY_ALLOW": "ghcr.io"}[k] }, uid, deps)
	if err == nil || !strings.Contains(err.Error(), "only for workspace.provider docker") {
		t.Fatalf("the host provider with a registry key: %v", err)
	}
}
