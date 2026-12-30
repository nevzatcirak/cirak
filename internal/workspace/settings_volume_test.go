package workspace

import (
	"strings"
	"testing"
)

// DOCKER-1b (task #2501): volume mode is workspace.docker.state_volume (and apps_volume for the parts): docker provider, filtered mode only; a name Docker accepts; the parts volume needs the parts
// directory and the state volume, and the parts directory needs its volume.
func TestVolumeModeSettings(t *testing.T) {
	base := map[string]string{EnvProvider: "docker", EnvTemplatesFile: "/etc/cirak/t.json", EnvStateDir: "/var/lib/cirak/ws", EnvArtifactDir: "/var/lib/cirak/art", EnvDockerHost: "unix:///run/cirak-filter/docker.sock",
		EnvDockerMode: DockerModeFiltered}
	with := func(mod map[string]string, del ...string) (Settings, error) {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range mod {
			m[k] = v
		}
		for _, k := range del {
			delete(m, k)
		}
		return SettingsFromEnv(func(k string) string { return m[k] })
	}
	if s, err := with(map[string]string{EnvDockerDaemonUID: "1005"}); err != nil || s.DockerStateVolume != "" {
		t.Errorf("none (the bind mode, with its daemon uid): %q %v", s.DockerStateVolume, err)
	}
	if s, err := with(map[string]string{EnvDockerStateVolume: "cirak-state"}); err != nil || s.DockerStateVolume != "cirak-state" {
		t.Errorf("state volume: %+v %v", s, err)
	}
	both := map[string]string{EnvDockerStateVolume: "cirak-state", EnvDockerAppsVolume: "cirak-apps", EnvAppsDir: "/opt/apps"}
	if s, err := with(both); err != nil || s.DockerAppsVolume != "cirak-apps" || s.AppsDir != "/opt/apps" {
		t.Errorf("both: %+v %v", s, err)
	}
	for name, c := range map[string]struct {
		mod map[string]string
		del []string
		msg string
	}{
		"a name with a slash":           {map[string]string{EnvDockerStateVolume: "a/b"}, nil, "workspace.docker.state_volume"},
		"a name with a space":           {map[string]string{EnvDockerStateVolume: "a b"}, nil, "workspace.docker.state_volume"},
		"a name starting with a dash":   {map[string]string{EnvDockerStateVolume: "-x"}, nil, "workspace.docker.state_volume"},
		"a name of 65 characters":       {map[string]string{EnvDockerStateVolume: strings.Repeat("a", 65)}, nil, "workspace.docker.state_volume"},
		"a path as a name":              {map[string]string{EnvDockerStateVolume: "/var/lib"}, nil, "workspace.docker.state_volume"},
		"a daemon uid with a volume":    {map[string]string{EnvDockerStateVolume: "cirak-state", EnvDockerDaemonUID: "1005"}, nil, "workspace.docker.daemon_uid is only"},
		"the rootless mode":             {map[string]string{EnvDockerStateVolume: "cirak-state", EnvDockerMode: DockerModeRootless}, nil, "only with workspace.docker.mode filtered"},
		"no mode":                       {map[string]string{EnvDockerStateVolume: "cirak-state"}, []string{EnvDockerMode}, "only with workspace.docker.mode filtered"},
		"the host provider":             {map[string]string{EnvDockerStateVolume: "cirak-state", EnvProvider: "host"}, []string{EnvDockerHost, EnvDockerMode, EnvTemplatesFile, EnvStateDir, EnvArtifactDir}, "only for workspace.provider docker"},
		"the apps volume alone":         {map[string]string{EnvDockerAppsVolume: "cirak-apps", EnvAppsDir: "/opt/apps"}, nil, "needs workspace.docker.state_volume"},
		"the apps volume, no directory": {map[string]string{EnvDockerStateVolume: "cirak-state", EnvDockerAppsVolume: "cirak-apps"}, nil, "needs workspace.apps_dir"},
		"the apps directory, no volume": {map[string]string{EnvDockerStateVolume: "cirak-state", EnvAppsDir: "/opt/apps"}, nil, "needs workspace.docker.apps_volume"},
		"the same volume twice":         {map[string]string{EnvDockerStateVolume: "v", EnvDockerAppsVolume: "v", EnvAppsDir: "/opt/apps"}, nil, "two different volumes"},
	} {
		if _, err := with(c.mod, c.del...); err == nil || !strings.Contains(err.Error(), c.msg) {
			t.Errorf("%s: %v, want %q", name, err, c.msg)
		}
	}
}
