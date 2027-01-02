package workspace

import (
	"strings"
	"testing"
)

// D256 (TRIAL-FIX-8): workspace.docker.uid_map is the operator's statement of the daemon's user map; it is taken only with the filtered mode in the bind mode, like the daemon's uid.
func TestTheStatedUIDMapIsForTheFilteredBindModeOnly(t *testing.T) {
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
	const text = "0 1005 1;1 100000 65536"
	if s, err := with(EnvDockerMode, "filtered", EnvDockerDaemonUID, "1005", EnvDockerUIDMap, text); err != nil || s.DockerUIDMap != text {
		t.Errorf("filtered bind mode: %q %v", s.DockerUIDMap, err)
	}
	if s, err := with(EnvDockerMode, "filtered", EnvDockerDaemonUID, "1005"); err != nil || s.DockerUIDMap != "" {
		t.Errorf("no statement: %q %v", s.DockerUIDMap, err)
	}
	for name, kv := range map[string][]string{
		"the rootless mode": {EnvDockerUIDMap, text},
		"volume mode":       {EnvDockerMode, "filtered", EnvDockerStateVolume, "cirak-state", EnvDockerAppsVolume, "cirak-apps", EnvAppsDir, "/opt/cirak-parts", EnvDockerUIDMap, text},
	} {
		if _, err := with(kv...); err == nil || !strings.Contains(err.Error(), "workspace.docker.uid_map is only with") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
