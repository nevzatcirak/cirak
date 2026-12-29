package workspace

import (
	"strings"
	"testing"
)

// DOCKER-1 DF-2 (task #2472): workspace.docker.mode is rootless (the default) or filtered, and only with the docker provider.
func TestTheDockerModeIsRootlessOrFilteredAndOnlyForDocker(t *testing.T) {
	base := map[string]string{EnvProvider: "docker", EnvTemplatesFile: "/etc/cirak/t.json", EnvStateDir: "/var/lib/cirak/ws", EnvArtifactDir: "/var/lib/cirak/art", EnvDockerHost: "unix:///run/cirak-filter/docker.sock"}
	with := func(mode string, mod func(map[string]string)) (Settings, error) {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		if mode != "" {
			m[EnvDockerMode] = mode
		}
		if mod != nil {
			mod(m)
		}
		return SettingsFromEnv(func(k string) string { return m[k] })
	}
	if s, err := with("", nil); err != nil || s.DockerMode != DockerModeRootless {
		t.Errorf("default: %q %v", s.DockerMode, err)
	}
	for _, m := range []string{"rootless", "filtered"} {
		if s, err := with(m, nil); err != nil || s.DockerMode != m {
			t.Errorf("%s: %q %v", m, s.DockerMode, err)
		}
	}
	for _, m := range []string{"Filtered", "rootful", "filter", " filtered"} {
		if _, err := with(m, nil); err == nil || !strings.Contains(err.Error(), "workspace.docker.mode") {
			t.Errorf("%q: %v", m, err)
		}
	}
	if _, err := with("filtered", func(m map[string]string) { m[EnvProvider] = "host"; delete(m, EnvDockerHost) }); err == nil || !strings.Contains(err.Error(), "only for workspace.provider docker") {
		t.Errorf("the host provider with a mode: %v", err)
	}
}
