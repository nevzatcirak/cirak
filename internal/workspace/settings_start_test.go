package workspace

import (
	"strings"
	"testing"
)

// START-SPACE (task #2505): workspace.start_min_free_gib is the free space a Start of an existing workspace needs, 1 to 64 GiB, docker only; unset it is the default of 2 GiB.
func TestTheStartFreeSpaceIsAWholeNumberFromOneToSixtyFourAndOnlyForDocker(t *testing.T) {
	base := map[string]string{EnvProvider: "docker", EnvTemplatesFile: "/etc/cirak/t.json", EnvStateDir: "/var/lib/cirak/ws", EnvArtifactDir: "/var/lib/cirak/art", EnvDockerHost: "unix:///run/user/1005/docker.sock"}
	with := func(v string, mod func(map[string]string)) (Settings, error) {
		m := map[string]string{}
		for k, x := range base {
			m[k] = x
		}
		if v != "" {
			m[EnvStartMinFreeGiB] = v
		}
		if mod != nil {
			mod(m)
		}
		return SettingsFromEnv(func(k string) string { return m[k] })
	}
	if s, err := with("", nil); err != nil || s.StartMinFreeGiB != 0 {
		t.Errorf("unset: %d %v", s.StartMinFreeGiB, err)
	}
	for v, want := range map[string]int{"1": 1, "2": 2, "10": 10, "64": 64} {
		if s, err := with(v, nil); err != nil || s.StartMinFreeGiB != want {
			t.Errorf("%s: %d %v", v, s.StartMinFreeGiB, err)
		}
	}
	for _, v := range []string{"0", "-1", "65", "1.5", "two", "1e1", " 2", "999999999999"} {
		if _, err := with(v, nil); err == nil || !strings.Contains(err.Error(), "workspace.start_min_free_gib") {
			t.Errorf("%q: %v", v, err)
		}
	}
	if _, err := with("2", func(m map[string]string) { m[EnvProvider] = "host"; delete(m, EnvDockerHost) }); err == nil || !strings.Contains(err.Error(), "only for workspace.provider docker") {
		t.Errorf("the host provider with the key: %v", err)
	}
}
