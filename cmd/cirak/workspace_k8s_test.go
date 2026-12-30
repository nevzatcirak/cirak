package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testPartsImage = "registry.example/parts@sha256:4444444444444444444444444444444444444444444444444444444444444444"

func kubernetesStartupEnv(t *testing.T, extra map[string]string) func(string) string {
	t.Helper()
	work := realDir(t)
	keys := map[string]string{
		"CIRAK_WORKSPACE_PROVIDER":               "kubernetes",
		"CIRAK_WORKSPACE_STATE_DIR":              filepath.Join(work, "state"),
		"CIRAK_WORKSPACE_ARTIFACT_DIR":           filepath.Join(work, "art"),
		"CIRAK_WORKSPACE_KUBERNETES_PARTS_IMAGE": testPartsImage,
	}
	for k, v := range extra {
		keys[k] = v
	}
	base := wsEnv(t, wsTplFile, "-", nil)
	return func(k string) string {
		if v, ok := keys[k]; ok {
			return v
		}
		return base(k)
	}
}

// The deps are empty: any Docker check would use the nil fs and panic.
// K8S-6 (task #2660): a complete kubernetes configuration passes the startup checks without any of the Docker daemon's (no socket, no access list, no 0710 state directory: Cirak runs in
// its own pod, and the workspaces' files are on their claims). What stays is what is not Docker's: the state directory is not / and does not overlap the overlay directory or an approved
// root, Claude runs single-user, the default template exists.
func TestKubernetesStartupKeepsTheChecksThatAreNotDockers(t *testing.T) {
	s, ts, err := workspaceStartupFull(kubernetesStartupEnv(t, nil), os.Geteuid(), workspaceDeps{})
	if err != nil || s.Provider != "kubernetes" || ts == nil || s.KubernetesPartsImage != testPartsImage {
		t.Fatalf("%+v %v", s, err)
	}
	ov := t.TempDir()
	for name, c := range map[string]struct {
		extra map[string]string
		want  string
	}{
		"the state is /":           {map[string]string{"CIRAK_WORKSPACE_STATE_DIR": "/"}, "must not be /"},
		"the state is the overlay": {map[string]string{"CIRAK_WORKSPACE_STATE_DIR": ov, "CIRAK_OVERLAY_DIR": ov}, "a directory of its own"},
		"an approved root over it": {map[string]string{"CIRAK_WORKSPACE_STATE_DIR": ov + "/s", "CIRAK_ALLOWED_ROOTS": ov}, "must not overlap an approved root"},
		"two-user Claude":          {map[string]string{"CIRAK_CLAUDE_MODE": "two_user", "CIRAK_CLAUDE_COMMAND": "/usr/bin/claude"}, "workspace.provider kubernetes needs harness.claude.mode single_user"},
		"an unknown default":       {map[string]string{"CIRAK_WORKSPACE_DEFAULT_TEMPLATE": "nosuch"}, "default_template"},
	} {
		if _, _, err := workspaceStartupFull(kubernetesStartupEnv(t, c.extra), os.Geteuid(), workspaceDeps{}); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
}

func TestConfigCheckSaysTheKubernetesProviderPassed(t *testing.T) {
	var out strings.Builder
	rep := &report{out: &out}
	checkWorkspace(rep, kubernetesStartupEnv(t, nil), os.Geteuid())
	if rep.refused != 0 || !strings.Contains(out.String(), "workspace provider kubernetes (every check passed") {
		t.Fatalf("refused %d: %q", rep.refused, out.String())
	}
}
