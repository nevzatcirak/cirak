package main

import (
	"os"
	"strings"
	"testing"
)

// CHECK-25 (task #2213, found in #2207): `cirak config check` says what the start would refuse about publishing, with the same rules (checkPublishRules), so that the host script, which swaps a
// configuration in only when `config check` passes, never swaps in one the Bridge will not start with.

func runCheckPublish(env func(string) string) (refused, warned int, out string) {
	return runCheckPublishRO(env, false)
}

func runCheckPublishRO(env func(string) string, readOnly bool) (refused, warned int, out string) {
	var b strings.Builder
	rep := &report{out: &b}
	checkPublishConfig(rep, env, os.Geteuid(), readOnly)
	return rep.refused, rep.warnings, b.String()
}

// checkFixture is publishFixture on a host whose workspace provider is docker, as the start needs.
func checkFixture(t *testing.T) (*onboardFixture, *projectsWiring, *workspaceRuntime, func(string) string) {
	f, pw, rt, env := publishFixture(t)
	f.env["CIRAK_WORKSPACE_PROVIDER"] = "docker"
	return f, pw, rt, env
}

func TestConfigCheckSaysNothingOfPublishingWhileItIsOff(t *testing.T) {
	f, _, _, env := checkFixture(t)
	delete(f.env, "CIRAK_PUBLISH_ENABLED")
	if r, w, out := runCheckPublish(env); r != 0 || w != 0 || out != "" {
		t.Fatalf("%d %d %q", r, w, out)
	}
}

func TestConfigCheckAcceptsTheGoodCopyAndPrintsNothingOfTheToken(t *testing.T) {
	_, _, _, env := checkFixture(t)
	r, _, out := runCheckPublish(env)
	if r != 0 || !strings.Contains(out, "publishing") {
		t.Fatalf("%d %q", r, out)
	}
	if strings.Contains(out, "PUBLISH-CANARY") {
		t.Fatalf("the token is printed: %q", out)
	}
}

// The five cases of #2207, each with the sentence the start gives.
func TestConfigCheckRefusesWhatTheStartRefusesAboutPublishingWithTheSameSentence(t *testing.T) {
	uid := os.Geteuid()
	cases := map[string]struct {
		change func(f *onboardFixture, env map[string]string)
		want   string
	}{
		"no publish mode": {func(f *onboardFixture, _ map[string]string) {
			writeLifecycle(t, f, `{"roots":[{"path":"`+f.root+`","modes":["onboard"]}]}`)
		}, "mode publish"},
		"accept_same_user false": {func(_ *onboardFixture, env map[string]string) {
			env["OPENCODE_URL"] = "http://127.0.0.1:4096"
			delete(env, "CIRAK_PUBLISH_ACCEPT_SAME_USER")
		}, "Bridge's own user"},
		"a helper others may write": {func(f *onboardFixture, env map[string]string) {
			if err := os.Chmod(env["CIRAK_PUBLISH_CREDENTIAL_HELPER"], 0o720); err != nil {
				t.Fatal(err)
			}
		}, "group- or other-writable"},
		"no helper":                     {func(_ *onboardFixture, env map[string]string) { env["CIRAK_PUBLISH_CREDENTIAL_HELPER"] = "" }, "credential_helper"},
		"the projects' own token file":  {func(f *onboardFixture, env map[string]string) { env["CIRAK_PUBLISH_CREDENTIAL_FILE"] = f.cred }, "must not be projects.credential_file"},
		"a bad open pull request bound": {func(_ *onboardFixture, env map[string]string) { env["CIRAK_PUBLISH_MAX_OPEN_PULL_REQUESTS"] = "0" }, "1 to 100"},
	}
	for name, c := range cases {
		f, pw, rt, env := checkFixture(t)
		c.change(f, f.env)
		startErr := checkPublish(env, uid, pw, rt)
		if startErr == nil || !strings.Contains(startErr.Error(), c.want) {
			t.Fatalf("%s: the start says %v", name, startErr)
		}
		r, _, out := runCheckPublish(env)
		if r != 1 || !strings.Contains(out, "REFUSED") || !strings.Contains(out, startErr.Error()) {
			t.Errorf("%s: config check says %d %q, want the start's sentence %q", name, r, out, startErr.Error())
		}
	}
}

// D158: the token file is the console's to write; its state never stops the Bridge, so config check warns and never refuses.
func TestConfigCheckWarnsOfATokenFileTheBridgeWillNotUseAndOfNoTokenButNeverRefuses(t *testing.T) {
	f, _, _, env := checkFixture(t)
	if err := os.Chmod(f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"], 0o644); err != nil {
		t.Fatal(err)
	}
	r, w, out := runCheckPublish(env)
	if r != 0 || w == 0 || !strings.Contains(out, "will not use it") {
		t.Fatalf("mode 0644: %d %d %q", r, w, out)
	}
	// NITS-26 (WALK-UP25 P3-5): a token file others could read: the warning says to treat its token as leaked
	if !strings.Contains(out, "treat its token as leaked") {
		t.Errorf("a token file others could read: the warning does not say the token is leaked: %q", out)
	}
	if strings.Contains(out, "PUBLISH-CANARY") {
		t.Fatalf("the token is printed: %q", out)
	}
	if err := os.Remove(f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"]); err != nil {
		t.Fatal(err)
	}
	r, w, out = runCheckPublish(env)
	if r != 0 || w != 0 || !strings.Contains(out, "ok       publishing: not set up yet: no token is set") { // FIX-2215 P2-2: the normal state after a first setup (D158)
		t.Fatalf("no token yet must be an ok line and exit 0: %d %d %q", r, w, out)
	}
}

func TestConfigCheckWithoutTheProjectsServiceRefusesLikeTheStart(t *testing.T) {
	f, _, _, env := checkFixture(t)
	for k := range f.env {
		if strings.HasPrefix(k, "CIRAK_PROJECTS_") {
			delete(f.env, k)
		}
	}
	if r, _, out := runCheckPublish(env); r != 1 || !strings.Contains(out, "projects service is not configured") {
		t.Fatalf("%d %q", r, out)
	}
}

// One set of rules: the start and config check call checkPublishRules, and config check calls checkPublishConfig.
func TestThePublishRulesAreOneCopyAndConfigCheckRunsThem(t *testing.T) {
	b, err := os.ReadFile("configcheck.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "checkPublishConfig(rep, env, uid, cfg.readOnly)") {
		t.Fatal("config check does not run the publishing check")
	}
	w, err := os.ReadFile("publishwire.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(w), "func checkPublishRules(") != 1 || strings.Count(string(w), "checkPublishRules(env, uid,") < 2 {
		t.Fatal("the start and config check must both call the one checkPublishRules")
	}
	if strings.Contains(string(w), "is not a lifecycle root with mode publish") && strings.Count(string(w), "is not a lifecycle root with mode publish") != 1 {
		t.Fatal("a second copy of a rule's sentence")
	}
}

// FIX-2215 (P2-1 of #2216): the start also refuses `publish.enabled` with no workspace runtime (a provider that is not docker, or a read-only process); config check says it too, with the start's sentence.
func TestConfigCheckRefusesPublishingWithoutAWorkspaceRuntimeLikeTheStart(t *testing.T) {
	uid := os.Geteuid()
	f, pw, _, env := checkFixture(t)
	startErr := checkPublish(env, uid, pw, nil) // what the start does when startWorkspaces returned no runtime
	if startErr == nil || startErr.Error() != publishNoRuntimeSentence {
		t.Fatalf("the start says %v", startErr)
	}
	// NITS-26 (WALK-UP25 P3-4): the sentence says what to set
	for _, w := range []string{"workspace.provider", "docker", "not read-only"} {
		if !strings.Contains(publishNoRuntimeSentence, w) {
			t.Errorf("the no-runtime sentence does not say %q: %q", w, publishNoRuntimeSentence)
		}
	}
	for name, c := range map[string]struct {
		provider string
		readOnly bool
	}{"another provider": {"none", false}, "no provider": {"", false}, "a read-only process": {"docker", true}} {
		f.env["CIRAK_WORKSPACE_PROVIDER"] = c.provider
		r, _, out := runCheckPublishRO(env, c.readOnly)
		if r != 1 || !strings.Contains(out, "REFUSED") || !strings.Contains(out, startErr.Error()) {
			t.Errorf("%s: %d %q, want the start's sentence %q", name, r, out, startErr.Error())
		}
	}
	f.env["CIRAK_WORKSPACE_PROVIDER"] = "docker"
	if r, _, out := runCheckPublishRO(env, false); r != 0 {
		t.Fatalf("docker, a writer: %d %q", r, out)
	}
}

// An unusable token file stays a warning, and then the "not set up yet" ok line is not printed on top of it.
func TestAnUnusableTokenFileIsAWarningAndNoOkLineSaysNotSetUp(t *testing.T) {
	f, _, _, env := checkFixture(t)
	if err := os.Chmod(f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"], 0o644); err != nil {
		t.Fatal(err)
	}
	_, w, out := runCheckPublish(env)
	if w != 1 || strings.Contains(out, "ok       publishing: not set up yet") {
		t.Fatalf("%d %q", w, out)
	}
}
