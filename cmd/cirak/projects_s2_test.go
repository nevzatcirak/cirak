package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S2 (D55 Q3): the production wiring of the clone runner and onboard_repository.

// onboardEnvFixture is a configuration that enables onboarding: a clone root that is a lifecycle root with the mode onboard, a private registry directory,
// and (optionally) a credential file and helper. Every path is real and checked; nothing here touches a network.
type onboardFixture struct {
	env       map[string]string
	root      string
	reg       string
	cred      string
	helper    string
	lifecycle string
}

func newOnboardFixture(t *testing.T, withCredential bool) *onboardFixture {
	t.Helper()
	work := realDir(t)
	f := &onboardFixture{root: filepath.Join(work, "clones"), reg: filepath.Join(work, "reg"), lifecycle: filepath.Join(work, "lifecycle.json")}
	for _, d := range []string{f.root, f.reg} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(f.reg, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.lifecycle, []byte(`{"roots":[{"path":"`+f.root+`","modes":["onboard"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	f.env = map[string]string{projects.EnvRemoteAllow: "shyntr", projects.EnvCloneRoot: f.root, projects.EnvRegistryDir: f.reg, "CIRAK_LIFECYCLE_CONFIG": f.lifecycle}
	if withCredential {
		f.cred, f.helper = filepath.Join(work, "token"), filepath.Join(work, "helper")
		if err := os.WriteFile(f.cred, []byte("CRED-CANARY-VALUE\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f.helper, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		for p, m := range map[string]os.FileMode{f.cred: 0o600, f.helper: 0o700} {
			if err := os.Chmod(p, m); err != nil {
				t.Fatal(err)
			}
		}
		f.env[projects.EnvCredentialFile], f.env[projects.EnvCredentialHelper] = f.cred, f.helper
	}
	return f
}

func serverWith(t *testing.T, w *projectsWiring, readOnly bool) *mcp.Server {
	t.Helper()
	s := &mcp.Server{ReadOnly: readOnly}
	w.apply(s, false, nil)
	return s
}

// ---- the deny list (ADR-033 section 4: "wired explicitly") ------------------------------

func TestProjectsCredentialFileIsInTheClaudeDenyList(t *testing.T) {
	home := t.TempDir()
	cred := "/etc/cirak/projects-token"
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	sys := func(string) string { return "" }
	with := claudeDenyList(env(map[string]string{projects.EnvCredentialFile: cred}), sys, home, "")
	found := false
	for _, p := range with {
		found = found || p == cred
	}
	if !found {
		t.Fatalf("projects.credential_file is not in the Claude deny list: %v", with)
	}
	without := claudeDenyList(env(nil), sys, home, "")
	for _, p := range without {
		if p == cred {
			t.Fatalf("the credential path is in the deny list without being configured: %v", without)
		}
	}
	// the path is ONE entry for the file, not its whole directory: the directory of the token may hold other things the maintainer wants Claude to read
	for _, p := range with {
		if p == filepath.Dir(cred) {
			t.Fatalf("the directory of the credential file was added: %v", with)
		}
	}
}

// ---- opening ---------------------------------------------------------------------------

func TestOnboardingIsEnabledOnlyByAnOnboardRootAndAWriterProcess(t *testing.T) {
	f := newOnboardFixture(t, false)
	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	defer w.Close()
	if s := serverWith(t, w, false); s.Projects == nil || s.Projects.Onboarder == nil {
		t.Fatal("onboarding is not enabled although the clone root is a lifecycle root with mode onboard")
	}
	if !strings.Contains(w.summary(), "onboard_repository") || strings.Contains(w.summary(), f.root) {
		t.Fatalf("summary: %q", w.summary())
	}
	// a read-only process lists the projects but registers no onboarding and opens the registry as a reader
	ro, err := openProjects(fn(f.env), false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if s := serverWith(t, ro, true); s.Projects == nil || s.Projects.Onboarder != nil {
		t.Fatal("a read-only process registered onboarding")
	}
	// without the onboard mode the S1 behaviour stays: the listing, no onboarding, no refusal
	if err := os.WriteFile(f.lifecycle, []byte(`{"roots":[{"path":"`+f.root+`","modes":["create"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s1, err := openProjects(fn(f.env), false, false)
	if err != nil {
		t.Fatalf("an S1-only deployment must still start: %v", err)
	}
	defer s1.Close()
	if s := serverWith(t, s1, false); s.Projects == nil || s.Projects.Onboarder != nil {
		t.Fatal("onboarding was enabled without the onboard mode")
	}
}

func TestACredentialHelperWithoutAnOnboardRootIsARefusal(t *testing.T) {
	f := newOnboardFixture(t, true)
	if err := os.WriteFile(f.lifecycle, []byte(`{"roots":[{"path":"`+f.root+`","modes":["create"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if w, err := openProjects(fn(f.env), false, false); err == nil {
		w.Close()
		t.Fatal("a credential helper without an onboard root started: the operator asked for clones that can never run")
	}
	delete(f.env, "CIRAK_LIFECYCLE_CONFIG")
	if w, err := openProjects(fn(f.env), false, false); err == nil {
		w.Close()
		t.Fatal("a credential helper without any lifecycle configuration started")
	}
}

func TestOpenProjectsRefusesAnUnsafeCredentialOrCloneRootWhenOnboardingIsEnabled(t *testing.T) {
	for name, mut := range map[string]func(f *onboardFixture){
		"credential file readable by others": func(f *onboardFixture) { _ = os.Chmod(f.cred, 0o644) },
		"credential file missing":            func(f *onboardFixture) { _ = os.Remove(f.cred) },
		"helper writable by the group":       func(f *onboardFixture) { _ = os.Chmod(f.helper, 0o770) },
		"helper not executable":              func(f *onboardFixture) { _ = os.Chmod(f.helper, 0o600) },
		"clone root writable by the group":   func(f *onboardFixture) { _ = os.Chmod(f.root, 0o775) },
	} {
		f := newOnboardFixture(t, true)
		mut(f)
		if w, err := openProjects(fn(f.env), false, false); err == nil {
			w.Close()
			t.Errorf("%s: started", name)
		}
	}
	// the same configuration with nothing wrong starts
	f := newOnboardFixture(t, true)
	w, err := openProjects(fn(f.env), false, false)
	if err != nil {
		t.Fatalf("a good configuration: %v", err)
	}
	w.Close()
}

// A symlinked clone_root can never be the lifecycle root (the lifecycle validator demands the canonical path), so it never enables onboarding: without a
// helper the process starts with the listing only (S1), and with a credential helper configured it is a refusal. The Lstat of the clone root itself is
// pinned in internal/projects (TestCheckCloneRootIsLstatedAndOwnerChecked) and runs at start for a root that is canonical.
func TestCloneRootThatIsASymlinkNeverEnablesOnboarding(t *testing.T) {
	f := newOnboardFixture(t, false)
	link := filepath.Join(filepath.Dir(f.root), "link")
	if err := os.Symlink(f.root, link); err != nil {
		t.Fatal(err)
	}
	f.env[projects.EnvCloneRoot] = link
	w, err := openProjects(fn(f.env), false, false)
	if err != nil {
		t.Fatalf("an S1-style configuration must start: %v", err)
	}
	defer w.Close()
	if s := serverWith(t, w, false); s.Projects.Onboarder != nil {
		t.Fatal("onboarding was enabled for a symlinked clone root")
	}
	withHelper := newOnboardFixture(t, true)
	link2 := filepath.Join(filepath.Dir(withHelper.root), "link")
	if err := os.Symlink(withHelper.root, link2); err != nil {
		t.Fatal(err)
	}
	withHelper.env[projects.EnvCloneRoot] = link2
	if w2, err := openProjects(fn(withHelper.env), false, false); err == nil {
		w2.Close()
		t.Fatal("a credential helper with a symlinked clone root started")
	}
}

// ---- end to end through the real runner and a fake git ----------------------------------

// fakeGitScript stands in for git: it records its argv and environment, then leaves what a successful `git clone -- URL DEST` leaves.
func fakeGitScript(t *testing.T, record string) string {
	t.Helper()
	dir := t.TempDir()
	body := "#!/bin/sh\n" +
		"for a in \"$@\"; do printf '%s\\n' \"$a\"; done > " + record + ".argv\n" +
		"env > " + record + ".env\n" +
		"for last; do :; done; dest=$last\n" +
		"prev=''; for a in \"$@\"; do if [ \"$prev\" = '--' ]; then url=$a; fi; prev=$a; done\n" +
		"mkdir -p \"$dest/.git/hooks\" && printf '[remote \"origin\"]\\n\\turl = %s\\n' \"$url\" > \"$dest/.git/config\" && echo hello > \"$dest/README.md\"\n"
	p := filepath.Join(dir, "git")
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestOnboardThroughTheRealRunnerWithAFakeGit(t *testing.T) {
	f := newOnboardFixture(t, true)
	record := filepath.Join(t.TempDir(), "rec")
	t.Setenv("PATH", fakeGitScript(t, record)+":/usr/bin:/bin")
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid")
	t.Setenv("GIT_ASKPASS", "/evil")
	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	defer w.Close()
	s := serverWith(t, w, false)
	res, err := w.onboard.Onboard(context.Background(), projects.OnboardInput{Name: "shyntr", Remote: "shyntr/shyntr", IdempotencyKey: "key-e2e-0001"})
	if err != nil || res.Cloned || res.Entry.State != projects.StateCloning {
		t.Fatalf("onboard: %+v %v", res, err)
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if e, _ := w.reg.Get("shyntr"); e.State == projects.StateCloned {
			break
		} else if e.State != projects.StateCloning || time.Now().After(deadline) {
			t.Fatalf("final state %q", e.State)
		}
	}
	w.onboard.Close() // waits for the clone's goroutine, so its private home is gone below
	if s.Projects.Onboarder == nil {
		t.Fatal("the server has no onboarder")
	}
	argv, _ := os.ReadFile(record + ".argv")
	for _, want := range []string{"clone\n--template=\n--no-tags\n--single-branch\n--\nhttps://github.com/shyntr/shyntr.git\n" + filepath.Join(f.root, "shyntr") + "\n",
		"credential.https://github.com/shyntr.helper=" + f.helper + "\n", "transfer.fsckObjects=true\n", "http.followRedirects=false\n"} {
		if !strings.Contains(string(argv), want) {
			t.Errorf("argv lacks %q:\n%s", want, argv)
		}
	}
	env, _ := os.ReadFile(record + ".env")
	for _, bad := range []string{"CRED-CANARY", "HTTPS_PROXY", "GIT_ASKPASS", f.cred} {
		if strings.Contains(string(env)+string(argv), bad) {
			t.Errorf("%q reached git:\n%s\n%s", bad, env, argv)
		}
	}
	if !strings.Contains(string(env), "GIT_TERMINAL_PROMPT=0") || !strings.Contains(string(env), "GIT_CONFIG_NOSYSTEM=1") {
		t.Errorf("the private environment is incomplete:\n%s", env)
	}
	if fi, err := os.Lstat(filepath.Join(f.root, "shyntr", ".git")); err != nil || !fi.IsDir() {
		t.Fatalf("clone: %v", err)
	}
	// the private home of git is gone after the run
	entries, _ := os.ReadDir(f.reg)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "git-home-") {
			t.Errorf("a private home was left in the registry directory: %s", e.Name())
		}
	}
}

func TestOnboardWithoutGitOnThePathIsAnUpstreamFailureNotAStartRefusal(t *testing.T) {
	f := newOnboardFixture(t, false)
	t.Setenv("PATH", t.TempDir())
	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("a missing git must not stop the start: %v", err)
	}
	defer w.Close()
	_, err = w.onboard.Onboard(context.Background(), projects.OnboardInput{Name: "x", Remote: "shyntr/x", IdempotencyKey: "key-nogit-0001"})
	if err == nil || !strings.Contains(err.Error(), "UPSTREAM_FAILURE") {
		t.Fatalf("no git: %v", err)
	}
}

// ---- config check and doctor -----------------------------------------------------------

func TestConfigCheckReportsOnboardingAndRefusesWhatStartRefuses(t *testing.T) {
	f := newOnboardFixture(t, true)
	var buf bytes.Buffer
	rep := &report{out: &buf}
	checkProjects(rep, fn(f.env), false)
	if rep.refused != 0 || !strings.Contains(buf.String(), "onboard_repository") {
		t.Fatalf("good: refused=%d\n%s", rep.refused, buf.String())
	}
	for _, leak := range []string{f.cred, f.helper, f.root, "CRED-CANARY"} {
		if strings.Contains(buf.String(), leak) {
			t.Errorf("the check printed %q:\n%s", leak, buf.String())
		}
	}
	_ = os.Chmod(f.cred, 0o644)
	buf.Reset()
	rep = &report{out: &buf}
	checkProjects(rep, fn(f.env), false)
	if rep.refused == 0 {
		t.Fatalf("a world-readable credential file checks clean:\n%s", buf.String())
	}
	// a helper path with a space is refused at config load, with the closed message
	f = newOnboardFixture(t, true)
	f.env[projects.EnvCredentialHelper] = f.helper + " --x"
	buf.Reset()
	rep = &report{out: &buf}
	checkProjects(rep, fn(f.env), false)
	if rep.refused == 0 || !strings.Contains(buf.String(), "shell") {
		t.Fatalf("a helper path with a space:\n%s", buf.String())
	}
}

func TestConfigCheckWarnsThatACredentialFileWithoutAHelperIsUnused(t *testing.T) {
	f := newOnboardFixture(t, true)
	delete(f.env, projects.EnvCredentialHelper)
	var buf bytes.Buffer
	rep := &report{out: &buf}
	checkProjects(rep, fn(f.env), false)
	if rep.refused != 0 || rep.warnings == 0 || !strings.Contains(buf.String(), "anonymous") {
		t.Fatalf("refused=%d warned=%d\n%s", rep.refused, rep.warnings, buf.String())
	}
}

func TestConfigCheckWarnsWhenGitIsNotOnThePath(t *testing.T) {
	f := newOnboardFixture(t, false)
	t.Setenv("PATH", t.TempDir())
	var buf bytes.Buffer
	rep := &report{out: &buf}
	checkProjects(rep, fn(f.env), false)
	if rep.refused != 0 || rep.warnings == 0 || !strings.Contains(buf.String(), "git") {
		t.Fatalf("refused=%d warned=%d\n%s", rep.refused, rep.warnings, buf.String())
	}
}

// doctor --smoke expects onboard_repository exactly when the process will register it
func TestExpectedToolsIncludeOnboardRepositoryOnlyWhenEnabled(t *testing.T) {
	f := newOnboardFixture(t, false)
	req, allowed := expectedTools(fn(f.env), os.Geteuid(), false)
	if !req["onboard_repository"] || !allowed["onboard_repository"] || !req["list_projects"] {
		t.Fatalf("onboarding enabled: %v", req)
	}
	if req, allowed := expectedTools(fn(f.env), os.Geteuid(), true); req["onboard_repository"] || allowed["onboard_repository"] {
		t.Fatal("a read-only process expects onboard_repository")
	}
	if err := os.WriteFile(f.lifecycle, []byte(`{"roots":[{"path":"`+f.root+`","modes":["create"]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if req, _ := expectedTools(fn(f.env), os.Geteuid(), false); req["onboard_repository"] {
		t.Fatal("onboard_repository expected without an onboard root")
	}
	env, _ := projectsEnv(t)
	if req, _ := expectedTools(fn(env), os.Geteuid(), false); req["onboard_repository"] {
		t.Fatal("onboard_repository expected for an S1-only configuration")
	}
}
