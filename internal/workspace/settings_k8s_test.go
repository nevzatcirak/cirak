package workspace

import (
	"strings"
	"testing"
)

const testPartsImage = "registry.example/parts@sha256:4444444444444444444444444444444444444444444444444444444444444444"

// K8S-6 (task #2660, ADR-038 A16 section 7): workspace.provider kubernetes opens. It needs the templates file, the state and artifact directories, and the parts image pinned by digest
// (without it no Claude run is ever proven, D201); the copy mode, the storage and runtime classes and the egress proxy's image are optional. The API server, its CA and the token are the
// pod's service account (A16 section 4: Cirak runs in the cluster), never a key. A Docker key with kubernetes, or a kubernetes key with another provider, is refused.
func TestSettingsOpenTheKubernetesProvider(t *testing.T) {
	base := map[string]string{EnvProvider: "kubernetes", EnvTemplatesFile: "/etc/c/t.json", EnvStateDir: "/var/lib/c", EnvArtifactDir: "/var/lib/a", EnvKubernetesPartsImage: testPartsImage}
	with := func(kv ...string) func(string) string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	s, err := SettingsFromEnv(with())
	if err != nil || s.Provider != "kubernetes" || s.KubernetesPartsImage != testPartsImage || s.KubernetesPartsCopy || s.KubernetesStorageClass != "" {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = SettingsFromEnv(with(EnvKubernetesPartsCopy, "1", EnvKubernetesStorageClass, "local-path", EnvKubernetesRuntimeClass, "gvisor", EnvEgressProxyImage, testPartsImage))
	if err != nil || !s.KubernetesPartsCopy || s.KubernetesStorageClass != "local-path" || s.KubernetesRuntimeClass != "gvisor" || s.EgressProxyImage != testPartsImage {
		t.Fatalf("the optional keys: %+v %v", s, err)
	}
	for name, c := range map[string]struct {
		env  func(string) string
		want string
	}{
		"no parts image":       {with(EnvKubernetesPartsImage, ""), "workspace.kubernetes.parts_image is required"},
		"a parts image by tag": {with(EnvKubernetesPartsImage, "registry.example/parts:1"), "workspace.kubernetes.parts_image must be"},
		"no templates":         {with(EnvTemplatesFile, ""), "workspace.templates_file is required"},
		"no state":             {with(EnvStateDir, ""), "workspace.state_dir is required"},
		"no artifact dir":      {with(EnvArtifactDir, ""), "workspace.artifact_dir is required"},
		"a copy mode word":     {with(EnvKubernetesPartsCopy, "yes"), "workspace.kubernetes.parts_copy must be"},
		"a storage class":      {with(EnvKubernetesStorageClass, "Local_Path"), "workspace.kubernetes.storage_class must be"},
		"a runtime class":      {with(EnvKubernetesRuntimeClass, "-x"), "workspace.kubernetes.runtime_class must be"},
		"a proxy by tag":       {with(EnvEgressProxyImage, "p:1"), "workspace.egress_proxy_image"},
		"a docker host":        {with(EnvDockerHost, "unix:///run/user/1000/docker.sock"), "workspace.docker.host is only for workspace.provider docker"},
		"an apps dir":          {with(EnvAppsDir, "/opt/parts"), "workspace.apps_dir"},
	} {
		if _, err := SettingsFromEnv(c.env); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	for _, k := range []string{EnvKubernetesPartsImage, EnvKubernetesPartsCopy, EnvKubernetesStorageClass, EnvKubernetesRuntimeClass} {
		v := map[string]string{EnvKubernetesPartsImage: testPartsImage, EnvKubernetesPartsCopy: "1", EnvKubernetesStorageClass: "x", EnvKubernetesRuntimeClass: "x"}[k]
		for _, p := range []string{"", "docker"} {
			env := map[string]string{EnvProvider: p, k: v, EnvTemplatesFile: "/t", EnvStateDir: "/s", EnvArtifactDir: "/a", EnvDockerHost: "unix:///run/user/1000/docker.sock"}
			if _, err := SettingsFromEnv(func(n string) string { return env[n] }); err == nil || !strings.Contains(err.Error(), "only for workspace.provider kubernetes") {
				t.Errorf("%s with provider %q: %v", k, p, err)
			}
		}
	}
}
