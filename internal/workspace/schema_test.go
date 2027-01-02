package workspace

import (
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// The environment names of this package are the schema's: the config file writes exactly these keys.
func TestTheEnvironmentNamesAreTheSchemasNames(t *testing.T) {
	for path, env := range map[string]string{
		"workspace.provider":               EnvProvider,
		"workspace.templates_file":         EnvTemplatesFile,
		"workspace.state_dir":              EnvStateDir,
		"workspace.artifact_dir":           EnvArtifactDir,
		"workspace.docker.host":            EnvDockerHost,
		"workspace.apps_dir":               EnvAppsDir,
		"workspace.egress_proxy_image":     EnvEgressProxyImage,
		"workspace.default_template":       EnvDefaultTemplate,
		"workspace.code_server_exec_relay": EnvCodeServerExecRelay,
		"workspace.opencode_in_workspaces": EnvOpenCodeInWorkspaces,
		"workspace.host_memory_mib":        EnvHostMemoryMiB,
		"workspace.host_disk_gib":          EnvHostDiskGiB,
	} {
		k, ok := config.Lookup(path)
		if !ok || k.Env != env || !k.Guarded {
			t.Errorf("%s: %+v %v (want %s, guarded)", path, k, ok, env)
		}
	}
	if k, _ := config.Lookup("workspace.provider"); k.Default != "host" {
		t.Errorf("the documented default is %q", k.Default)
	}
}
