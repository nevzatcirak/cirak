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
	if s, err := with("rootless", nil); err != nil || s.DockerMode != "rootless" {
		t.Errorf("rootless: %q %v", s.DockerMode, err)
	}
	if s, err := with("filtered", func(m map[string]string) { m[EnvDockerDaemonUID] = "1005" }); err != nil || s.DockerMode != "filtered" || s.DockerDaemonUID != 1005 {
		t.Errorf("filtered: %+v %v", s, err)
	}
	for _, m := range []string{"Filtered", "rootful", "filter", " filtered"} { // (the uid is set below only where the mode is valid)
		if _, err := with(m, nil); err == nil || !strings.Contains(err.Error(), "workspace.docker.mode") {
			t.Errorf("%q: %v", m, err)
		}
	}
	if _, err := with("filtered", func(m map[string]string) { m[EnvProvider] = "host"; delete(m, EnvDockerHost) }); err == nil || !strings.Contains(err.Error(), "only for workspace.provider docker") {
		t.Errorf("the host provider with a mode: %v", err)
	}
}

// D189: workspace.docker.daemon_uid is the operator's word, required with the filtered mode, a plain decimal uid above 0, and refused anywhere else.
func TestTheDaemonUIDIsRequiredWithTheFilteredModeAndAPlainUIDAndNothingElse(t *testing.T) {
	base := map[string]string{EnvProvider: "docker", EnvTemplatesFile: "/etc/cirak/t.json", EnvStateDir: "/var/lib/cirak/ws", EnvArtifactDir: "/var/lib/cirak/art", EnvDockerHost: "unix:///run/cirak-filter/docker.sock"}
	with := func(kv ...string) (Settings, error) {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return SettingsFromEnv(func(k string) string { return m[k] })
	}
	if _, err := with(EnvDockerMode, "filtered"); err == nil || !strings.Contains(err.Error(), "needs workspace.docker.daemon_uid") {
		t.Errorf("filtered with no uid: %v", err)
	}
	for _, v := range []string{"0", "-1", "01", "+5", "1e3", "abc", "1005 ", "2147483648", "99999999999"} {
		if _, err := with(EnvDockerMode, "filtered", EnvDockerDaemonUID, v); err == nil || !strings.Contains(err.Error(), "workspace.docker.daemon_uid must be") {
			t.Errorf("uid %q: %v", v, err)
		}
	}
	if s, err := with(EnvDockerMode, "filtered", EnvDockerDaemonUID, "2147483647"); err != nil || s.DockerDaemonUID != 2147483647 {
		t.Errorf("the largest uid: %+v %v", s, err)
	}
	for _, mode := range []string{"", "rootless"} {
		if _, err := with(EnvDockerMode, mode, EnvDockerDaemonUID, "1005"); err == nil || !strings.Contains(err.Error(), "only with workspace.docker.mode filtered") {
			t.Errorf("a uid with mode %q: %v", mode, err)
		}
	}
}
