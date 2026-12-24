package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/profiles"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
	"github.com/nevzatcirak/cirak/internal/workspace/docker/dockerfake"
)

// SECRETS-KEY (task #1592, D98): workspace.profile_secrets opens the secrets gate of ADR-038 A2 section 5. Closed by default, docker only, a closed set of values.

func skSettings(t *testing.T, provider, value string, set bool) (workspace.Settings, error) {
	t.Helper()
	env := wsEnv(t, "", "-", nil)
	if provider == "docker" {
		e, _, _ := wireEnv(t, nil)
		env = e
	}
	return workspace.SettingsFromEnv(func(k string) string {
		switch k {
		case "CIRAK_WORKSPACE_PROFILE_SECRETS":
			if set {
				return value
			}
			return ""
		case "CIRAK_WORKSPACE_PROVIDER":
			return provider
		}
		return env(k)
	})
}

func TestTheSecretsGateIsClosedByDefaultAndOnlyTheValueOneOpensIt(t *testing.T) {
	for _, tc := range []struct {
		name, provider, value string
		set, open, refused    bool
	}{
		{"unset, docker", "docker", "", false, false, false},
		{"empty, docker", "docker", "", true, false, false},
		{"0, docker", "docker", "0", true, false, false},
		{"1, docker", "docker", "1", true, true, false},
		{"unset, host", "host", "", false, false, false},
		{"0, host", "host", "0", true, false, false},
		{"1, host", "host", "1", true, false, true},
		{"1, no provider (host)", "", "1", true, false, true},
		{"true", "docker", "true", true, false, true},
		{"2", "docker", "2", true, false, true},
		{"01", "docker", "01", true, false, true},
		{" 1", "docker", " 1", true, false, true},
		{"yes", "docker", "yes", true, false, true},
		{"on, host", "host", "on", true, false, true},
	} {
		s, err := skSettings(t, tc.provider, tc.value, tc.set)
		if (err != nil) != tc.refused {
			t.Errorf("%s: refused=%v err=%v", tc.name, tc.refused, err)
			continue
		}
		if err != nil && !strings.Contains(err.Error(), "workspace.profile_secrets") {
			t.Errorf("%s: the refusal does not name the key: %v", tc.name, err)
		}
		if err == nil && s.ProfileGate != tc.open {
			t.Errorf("%s: open=%v want %v", tc.name, s.ProfileGate, tc.open)
		}
	}
}

func TestADockerRuntimeStartedWithoutTheKeyHasTheGateClosed(t *testing.T) {
	rt, _ := wireRuntime(t) // wireEnv sets no profile_secrets
	defer rt.Close()
	if rt.GateOpen() {
		t.Error("the runtime has the secrets gate open without the key")
	}
}

func skOpenRig(t *testing.T) *wp1Rig {
	t.Helper()
	r := newWP1RigGate(t, true, true)
	r.mk(t, "secretive", profiles.Fields{})
	if _, _, err := r.store.PutSecret("secretive", "tok", wp1Canary, false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestWithTheGateOpenAProfileWithASecretIsRenderedAndOnlyBoundReadOnly(t *testing.T) {
	r := skOpenRig(t)
	if err := r.create("sec"); err != nil {
		t.Fatalf("create with the gate open: %v", err)
	}
	f := filepath.Join(r.state, string(wp1ID), "profile", "secrets", "tok")
	b, err := os.ReadFile(f)
	if err != nil || string(b) != wp1Canary {
		t.Fatalf("the secret file: %q %v", b, err)
	}
	if fi, _ := r.fs.Lstat(f); fi.Mode.Perm() != 0o640 || !fi.Access.Equal(docker.FileACL(wp1Container, false)) {
		t.Errorf("secret file mode %v list %+v: the daemon's read entry (0640) is the plane's", fi.Mode.Perm(), fi.Access)
	}
	bound := false
	for _, q := range r.d.Requests() {
		body := string(q.Body)
		if strings.Contains(q.Path+q.Query+body, wp1Canary) {
			t.Errorf("the value is in a request: %s %s", q.Method, q.Path)
		}
		if strings.Contains(body, "/run/secrets/tok") {
			bound = true
		}
	}
	if !bound {
		t.Error("the secret is not bound at /run/secrets/tok")
	}
}

func TestWithTheGateOpenAnExpiredSecretAndAMissingProfileAreStillRefused(t *testing.T) {
	r := newWP1RigGate(t, true, true)
	r.mk(t, "secretive", profiles.Fields{})
	if _, _, err := r.store.PutSecret("secretive", "tok", wp1Canary, false, time.Now().Add(1500*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1700 * time.Millisecond)
	if err := r.create("sec"); wp1Reason(err) != workspace.ReasonSecretExpired {
		t.Fatalf("an expired secret: %v", err)
	}
	if err := r.create("ghost"); wp1Reason(err) != workspace.ReasonProfileMissing {
		t.Fatalf("a missing profile: %v", err)
	}
	if _, serr := os.Lstat(filepath.Join(r.state, string(wp1ID))); !os.IsNotExist(serr) {
		t.Errorf("a refused create made the workspace directory: %v", serr)
	}
}

func TestWithTheGateOpenTheDefaultProfileStillCarriesNoClaudeLogin(t *testing.T) {
	r := newWP1RigGate(t, true, true)
	r.mk(t, "default", profiles.Fields{})
	if _, _, err := r.store.PutSecret("default", "claude_oauth_token", "sk-ant-oat01-"+strings.Repeat("a", 40), false, time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := r.create("plain"); wp1Reason(err) != workspace.ReasonClaudeAuthDefault {
		t.Fatalf("the default profile's Claude rule (D92 item 1): %v", err)
	}
}

func TestConfigCheckSaysWhetherTheGateIsOpenAndWhileOpenNamesTheTwoProbes(t *testing.T) {
	var closed, open strings.Builder
	profileSecretsGateLines(&report{out: &closed}, false)
	orep := &report{out: &open}
	profileSecretsGateLines(orep, true)
	if !strings.Contains(closed.String(), "workspace.profile_secrets is 0") || !strings.Contains(closed.String(), "closed") || strings.Contains(closed.String(), "probes") {
		t.Errorf("closed: %q", closed.String())
	}
	o := open.String()
	if !strings.Contains(o, "workspace.profile_secrets is 1") || !strings.Contains(o, "OPEN") || !strings.Contains(o, "(1) the container user can read a secret file") || !strings.Contains(o, "(2) the bind source") || !strings.Contains(o, "W7") || orep.warnings != 1 {
		t.Errorf("open: %q (warnings %d)", o, orep.warnings)
	}
}

func TestOpenGateConfigCheckDoesNotWarnAboutAProfileSecretAsRefused(t *testing.T) {
	r := skOpenRig(t)
	if out := wp1CheckGate(t, r.state, wp1Templates(t), true); strings.Contains(out, `"sec"`) {
		t.Errorf("a finding for a template whose secret the open gate admits: %q", out)
	}
}

func TestTheProfilePageServiceSaysWhetherTheGateIsOpen(t *testing.T) {
	mk := func(provider, v string) *profilesService {
		return profilesServiceFromEnv(func(k string) string {
			switch k {
			case "CIRAK_WORKSPACE_STATE_DIR":
				return "/var/lib/cirak/ws"
			case "CIRAK_WORKSPACE_PROVIDER":
				return provider
			case "CIRAK_WORKSPACE_PROFILE_SECRETS":
				return v
			}
			return ""
		})
	}
	for _, tc := range []struct {
		provider, v string
		open        bool
	}{{"docker", "1", true}, {"docker", "0", false}, {"docker", "", false}, {"host", "1", false}, {"docker", "true", false}} {
		if got := mk(tc.provider, tc.v).secretsOpen; got != tc.open {
			t.Errorf("%s %q: open=%v", tc.provider, tc.v, got)
		}
	}
}

func TestTheProfilePageModelCarriesTheStateOfTheGate(t *testing.T) {
	for _, open := range []bool{true, false} {
		svc := &profilesService{store: &profiles.Store{Dir: filepath.Join(realDir(t), "profiles")}, secretsOpen: open}
		m, err := svc.Profiles(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		want := "closed"
		if open {
			want = "open"
		}
		if m.SecretsGate != want {
			t.Errorf("open=%v: the model says %q", open, m.SecretsGate)
		}
	}
}

func TestConfigCheckOfADockerProviderSaysWhetherTheGateIsOpen(t *testing.T) {
	for _, tc := range []struct{ key, want, probes string }{{"", "workspace.profile_secrets is 0", ""}, {"1", "workspace.profile_secrets is 1", "(2) the bind source"}} {
		d := dockerfake.New(t, dockerfake.Paths{APIVersion: docker.APIVersion, WrapperPath: docker.WrapperPath, ClaudePath: docker.ClaudePath, AgentPath: docker.AgentPath, AppsMount: docker.AppsMount})
		env, _, _ := wireEnv(t, map[string]string{"CIRAK_WORKSPACE_DOCKER_HOST": "unix://" + d.Socket, "CIRAK_WORKSPACE_PROFILE_SECRETS": tc.key})
		var out strings.Builder
		rep := &report{out: &out}
		checkWorkspaceWith(rep, env, os.Geteuid(), workspaceDeps{fs: newOSACLFS(d.Socket, ""), procNet: netFor("", "")})
		if rep.refused != 0 || !strings.Contains(out.String(), tc.want) || (tc.probes != "" && !strings.Contains(out.String(), tc.probes)) || (tc.probes == "" && strings.Contains(out.String(), "probes")) {
			t.Errorf("key %q: refused %d: %q", tc.key, rep.refused, out.String())
		}
	}
}
