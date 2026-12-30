package workspace

import (
	"strings"
	"testing"
)

// ADR-038 section 6.6 (W1): the configuration keys of the config file. Absent means the host provider and nothing else.

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

const (
	envProvider  = "CIRAK_WORKSPACE_PROVIDER"
	envTemplates = "CIRAK_WORKSPACE_TEMPLATES_FILE"
	envState     = "CIRAK_WORKSPACE_STATE_DIR"
	envArtifacts = "CIRAK_WORKSPACE_ARTIFACT_DIR"
	envDocker    = "CIRAK_WORKSPACE_DOCKER_HOST"
)

func dockerEnv() map[string]string {
	return map[string]string{envProvider: "docker", envTemplates: "/etc/cirak/templates.json", envState: "/var/lib/cirak/ws", envArtifacts: "/var/lib/cirak/artifacts", envDocker: "unix:///run/user/1005/docker.sock"}
}

func TestNothingSetMeansTheHostProvider(t *testing.T) {
	s, err := SettingsFromEnv(envOf(nil))
	if err != nil || s.Provider != "host" || s.TemplatesFile != "" || s.StateDir != "" || s.ArtifactDir != "" || s.DockerHost != "" {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = SettingsFromEnv(envOf(map[string]string{envProvider: "host"}))
	if err != nil || s.Provider != "host" {
		t.Fatalf("%+v %v", s, err)
	}
	if s.Provider != DefaultKind {
		t.Fatal("the default kind and the default setting differ")
	}
}

func TestTheDockerSettingsNeedTheirFourKeys(t *testing.T) {
	s, err := SettingsFromEnv(envOf(dockerEnv()))
	if err != nil || s.Provider != "docker" || s.DockerHost != "unix:///run/user/1005/docker.sock" || s.StateDir != "/var/lib/cirak/ws" {
		t.Fatalf("%+v %v", s, err)
	}
	for _, k := range []string{envTemplates, envState, envArtifacts, envDocker} {
		m := dockerEnv()
		delete(m, k)
		if _, err := SettingsFromEnv(envOf(m)); err == nil {
			t.Errorf("docker without %s accepted", k)
		}
		m[k] = ""
		if _, err := SettingsFromEnv(envOf(m)); err == nil {
			t.Errorf("docker with an empty %s accepted", k)
		}
	}
}

func TestProviderWordsAreClosed(t *testing.T) {
	for _, bad := range []string{"Host", "HOST", "swarm", "nomad", " host", "host ", "docker\n", "kubernetes", "k8s", "none"} {
		if _, err := SettingsFromEnv(envOf(map[string]string{envProvider: bad})); err == nil {
			t.Errorf("provider %q accepted", bad)
		}
	}
	// kubernetes opened with K8S-6 (task #2660): alone, without its required keys, it is still refused, with its own words (settings_k8s_test.go)
	_, err := SettingsFromEnv(envOf(map[string]string{envProvider: "kubernetes"}))
	if err == nil || !strings.Contains(err.Error(), "required with workspace.provider kubernetes") {
		t.Errorf("kubernetes: %v", err)
	}
}

func TestPathsAreAbsoluteAndClean(t *testing.T) {
	for _, k := range []string{envTemplates, envState, envArtifacts} {
		for _, bad := range []string{"rel/x", "/a/../b", "/a//b", "/a/b/", "/a/./b", "/a\x00b", "~/x"} {
			m := dockerEnv()
			m[k] = bad
			if _, err := SettingsFromEnv(envOf(m)); err == nil {
				t.Errorf("%s = %q accepted", k, bad)
			}
		}
		// a key that is set is checked even with the host provider
		if _, err := SettingsFromEnv(envOf(map[string]string{k: "rel"})); err == nil {
			t.Errorf("%s = rel accepted with the host provider", k)
		}
		if s, err := SettingsFromEnv(envOf(map[string]string{k: "/srv/x"})); err != nil || s.Provider != "host" {
			t.Errorf("%s set with the host provider: %+v %v", k, s, err)
		}
	}
}

// workspace.docker.host: a unix:// path of the rootless daemon's socket; the rootful socket is refused by name, a TCP or any other scheme never.
func TestDockerHostIsAUnixSocketThatIsNotTheRootfulOne(t *testing.T) {
	for _, bad := range []string{
		"unix:///var/run/docker.sock", "unix:///run/docker.sock", "unix:///var/run/../run/docker.sock", "tcp://127.0.0.1:2375", "tcp://localhost:2376", "http://x", "ssh://u@h", "npipe:////./pipe/docker",
		"/run/user/1005/docker.sock", "unix://", "unix://run/user/1005/docker.sock", "unix:///run/user/1005/", "unix:///a b", "unix:///a\nb", "unix:///a//b", "UNIX:///run/user/1/docker.sock", "unix:/run/user/1/docker.sock", "fd://",
	} {
		m := dockerEnv()
		m[envDocker] = bad
		if _, err := SettingsFromEnv(envOf(m)); err == nil {
			t.Errorf("docker host %q accepted", bad)
		}
	}
	for _, ok := range []string{"unix:///run/user/1005/docker.sock", "unix:///home/cirak-ws/.docker/run/docker.sock"} {
		m := dockerEnv()
		m[envDocker] = ok
		if _, err := SettingsFromEnv(envOf(m)); err != nil {
			t.Errorf("docker host %q refused: %v", ok, err)
		}
	}
	// only with the docker provider
	if _, err := SettingsFromEnv(envOf(map[string]string{envDocker: "unix:///run/user/1005/docker.sock"})); err == nil {
		t.Error("workspace.docker.host with the host provider accepted")
	}
}

// A lifecycle root's `template` names a template of the file, and only with a non-host provider (ADR-038 6.6).
func TestARootsTemplateNeedsANonHostProviderAndAKnownTemplate(t *testing.T) {
	ts, err := ParseTemplates([]byte(tpl(goodTpl)))
	if err != nil {
		t.Fatal(err)
	}
	host := Settings{Provider: "host"}
	dock := Settings{Provider: "docker"}
	if err := CheckRootTemplates(host, nil, []RootTemplate{{Path: "/srv/a"}, {Path: "/srv/b"}}); err != nil {
		t.Fatalf("roots without a template under the host provider: %v", err)
	}
	if err := CheckRootTemplates(host, nil, []RootTemplate{{Path: "/srv/a", Template: "go-worker"}}); err == nil {
		t.Error("a template under the host provider accepted")
	}
	// the host reason stands on its own: with the template present in a loaded file the root is still refused, and for that reason
	if err := CheckRootTemplates(host, ts, []RootTemplate{{Path: "/srv/a", Template: "go-worker"}}); err == nil || !strings.Contains(err.Error(), "non-host") {
		t.Errorf("a loaded template under the host provider: %v", err)
	}
	if err := CheckRootTemplates(dock, ts, []RootTemplate{{Path: "/srv/a", Template: "go-worker"}, {Path: "/srv/b"}}); err != nil {
		t.Errorf("docker: %v", err)
	}
	if err := CheckRootTemplates(dock, ts, []RootTemplate{{Path: "/srv/a", Template: "nope"}}); err == nil {
		t.Error("an unknown template accepted")
	}
	if err := CheckRootTemplates(dock, nil, []RootTemplate{{Path: "/srv/a", Template: "go-worker"}}); err == nil {
		t.Error("a template without a templates file accepted")
	}
}

// P3 roll-up (#1393), review #1329 P3-1: a root's template that names another provider is refused when the roots are checked, not only by CheckProvider on its own.
func TestARootsTemplateMustFitTheConfiguredProvider(t *testing.T) {
	ts, err := ParseTemplates([]byte(`{"formatVersion":2,"templates":{` +
		`"kube":{"version":1,"provider":"kubernetes","harnesses":["claudecode"],"toolchain":{"source":"detect"},"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}},` +
		`"any":{"version":1,"harnesses":["claudecode"],"toolchain":{"source":"detect"},"limits":{"cpus":2,"memory_mib":4096,"pids":1024,"disk_gib":20}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	dock := Settings{Provider: "docker"}
	if err := CheckRootTemplates(dock, ts, []RootTemplate{{Path: "/srv/a", Template: "kube"}}); err == nil || !strings.Contains(err.Error(), "kubernetes") {
		t.Errorf("a kubernetes template under the docker provider: %v", err)
	}
	if err := CheckRootTemplates(dock, ts, []RootTemplate{{Path: "/srv/a", Template: "any"}}); err != nil {
		t.Errorf("a template that names no provider: %v", err)
	}
	// only the template the root names counts: another template of the file that names a different provider does not refuse this root
	if err := CheckRootTemplates(dock, ts, []RootTemplate{{Path: "/srv/a", Template: "any"}, {Path: "/srv/b"}}); err != nil {
		t.Errorf("an unrelated template refused a root: %v", err)
	}
}

// WIRE-1a (task #1508): workspace.apps_dir is the operator's directory of Cirak's parts (ADR-038 A1 VP1), the one setting a Claude run in a workspace needs and had no
// key. Optional with the docker provider (without it no workspace gets apps and a Claude run is refused with the closed reason apps_volume); an absolute, clean path;
// refused with the host provider like workspace.docker.host.
func TestAppsDirIsAnOptionalAbsoluteCleanPathOfTheDockerProvider(t *testing.T) {
	e := dockerEnv()
	if s, err := SettingsFromEnv(envOf(e)); err != nil || s.AppsDir != "" {
		t.Fatalf("without the key: %+v %v", s, err)
	}
	e[EnvAppsDir] = "/opt/cirak/apps"
	if s, err := SettingsFromEnv(envOf(e)); err != nil || s.AppsDir != "/opt/cirak/apps" {
		t.Fatalf("with the key: %+v %v", s, err)
	}
	for _, bad := range []string{"apps", "/opt/cirak/../apps", "/opt/cirak/apps/", "/opt/cirak//apps"} {
		e[EnvAppsDir] = bad
		if _, err := SettingsFromEnv(envOf(e)); err == nil {
			t.Errorf("apps dir %q accepted", bad)
		}
	}
	if _, err := SettingsFromEnv(envOf(map[string]string{EnvAppsDir: "/opt/cirak/apps"})); err == nil || !strings.Contains(err.Error(), "only for workspace.provider docker") {
		t.Errorf("workspace.apps_dir with the host provider: %v", err)
	}
}
