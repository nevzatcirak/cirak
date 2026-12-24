package workspace

import (
	"strings"
	"testing"
)

const egressDigest = "registry.example/cirak-egress-proxy@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func dockerEnvWith(extra map[string]string) func(string) string {
	m := map[string]string{envProvider: "docker", envTemplates: "/t.json", envState: "/s", envArtifacts: "/a", envDocker: "unix:///run/user/1005/docker.sock"}
	for k, v := range extra {
		m[k] = v
	}
	return envOf(m)
}

func TestTheEgressProxyImageIsPinnedByDigestAndOnlyForDocker(t *testing.T) {
	s, err := SettingsFromEnv(dockerEnvWith(map[string]string{EnvEgressProxyImage: egressDigest}))
	if err != nil || s.EgressProxyImage != egressDigest {
		t.Fatalf("%+v %v", s, err)
	}
	for _, bad := range []string{"registry.example/p:latest", "registry.example/p", "registry.example/p@sha256:abc", "REGISTRY/p@sha256:" + strings.Repeat("a", 64), "p@sha256:" + strings.Repeat("g", 64), "-p@sha256:" + strings.Repeat("a", 64), egressDigest + "\n"} {
		if _, err := SettingsFromEnv(dockerEnvWith(map[string]string{EnvEgressProxyImage: bad})); err == nil || !strings.Contains(err.Error(), "workspace.egress_proxy_image") {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if _, err := SettingsFromEnv(envOf(map[string]string{EnvEgressProxyImage: egressDigest})); err == nil || !strings.Contains(err.Error(), "only for workspace.provider docker") {
		t.Fatalf("with the host provider: %v", err)
	}
}

func tplsOf(t *testing.T, harnesses string) *Templates {
	t.Helper()
	ts, err := ParseTemplates([]byte(`{"formatVersion":1,"templates":{"w":{"image":"registry.example/i@sha256:` + strings.Repeat("a", 64) + `","harnesses":[` + harnesses + `],"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}`))
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func TestAStartThatNeedsAProxyAndHasNoneIsRefusedWithAClearLine(t *testing.T) {
	for _, h := range []string{`"claudecode"`, `"opencode"`, `"claudecode","opencode"`} {
		err := CheckEgressProxy(Settings{Provider: "docker"}, tplsOf(t, h))
		if err == nil {
			t.Fatalf("%s: no refusal", h)
		}
		for _, want := range []string{"workspace.egress_proxy_image is required", "template w", "name@sha256", "deploy/cirak-egress-proxy"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %q lacks %q", h, err, want)
			}
		}
		if CheckEgressProxy(Settings{Provider: "docker", EgressProxyImage: egressDigest}, tplsOf(t, h)) != nil {
			t.Errorf("%s: refused with an image", h)
		}
	}
	if CheckEgressProxy(Settings{Provider: "host"}, tplsOf(t, `"claudecode"`)) != nil || CheckEgressProxy(Settings{Provider: "docker"}, nil) != nil {
		t.Error("a host provider or no templates file has nothing to serve")
	}
}
