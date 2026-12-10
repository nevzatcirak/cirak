package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
)

// ADR-033 S1 (D55): the production wiring of the registry and list_projects.

func projectsEnv(t *testing.T) (map[string]string, string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "reg")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		projects.EnvRemoteAllow: "shyntr", projects.EnvCloneRoot: "/srv/cirak/projects", projects.EnvRegistryDir: dir,
		projects.EnvCredentialFile: "/etc/cirak/never-opened-credential",
	}, dir
}

func fn(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestOpenProjectsIsInertWithoutAnyKey(t *testing.T) {
	w, err := openProjects(fn(nil), false, false)
	if w != nil || err != nil {
		t.Fatalf("unset: %v %v", w, err)
	}
	var s mcp.Server
	w.apply(&s, false, nil) // nil wiring: nothing changes
	if s.Projects != nil || w.summary() != "projects are off" {
		t.Fatalf("a nil wiring registered something: %+v %q", s.Projects, w.summary())
	}
	w.Close() // safe on nil
}

func TestOpenProjectsRegistersTheReadOnlyToolAndRefusesBadState(t *testing.T) {
	env, dir := projectsEnv(t)
	body := `{"v":1,"entries":[{"name":"shyntr","remote":"shyntr/shyntr","harnesses":["opencode"],"trust_instructions":false,"state":"registered","created_at":"2026-12-04T10:00:00Z"},` +
		`{"name":"other","remote":"other/x","harnesses":["opencode"],"trust_instructions":false,"state":"registered","created_at":"2026-12-04T10:00:00Z"}]}`
	if err := os.WriteFile(filepath.Join(dir, projects.FileName), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := openProjects(fn(env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v %v", w, err)
	}
	defer w.Close()
	var s mcp.Server
	w.apply(&s, false, nil)
	if s.Projects == nil || s.Projects.Registry == nil || s.Projects.Max != projects.DefaultMaxProjects || len(s.Projects.Registry.List()) != 1 {
		t.Fatalf("server: %+v", s.Projects)
	}
	if got := w.summary(); !strings.Contains(got, "1 project(s)") || strings.Contains(got, "/srv") || strings.Contains(got, "credential") {
		t.Fatalf("summary: %q", got)
	}
	if len(w.reg.Warnings()) != 1 {
		t.Fatalf("an entry outside the allowlist must warn: %v", w.reg.Warnings())
	}
	// the process never opens the credential file: its path does not exist and the start still works
	if _, err := os.Stat(env[projects.EnvCredentialFile]); err == nil {
		t.Fatal("the credential path exists in the fixture")
	}
	// a loose registry directory, a partial configuration and a bad value are refusals
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if w2, err := openProjects(fn(env), false, false); err == nil {
		w2.Close()
		t.Error("a 0755 registry directory started")
	}
	_ = os.Chmod(dir, 0o700)
	for name, m := range map[string]map[string]string{
		"a partial configuration": {projects.EnvCloneRoot: "/srv/p"},
		"an organisation as URL":  {projects.EnvRemoteAllow: "https://github.com/shyntr", projects.EnvCloneRoot: "/srv/p", projects.EnvRegistryDir: dir},
	} {
		if w3, err := openProjects(fn(m), false, false); err == nil {
			w3.Close()
			t.Errorf("%s started", name)
		}
	}
}

func TestConfigCheckProjectsSection(t *testing.T) {
	var buf bytes.Buffer
	rep := &report{out: &buf}
	checkProjects(rep, fn(nil), false)
	if rep.refused != 0 || !strings.Contains(buf.String(), "projects are off") {
		t.Fatalf("off: %q", buf.String())
	}
	env, dir := projectsEnv(t)
	buf.Reset()
	rep = &report{out: &buf}
	checkProjects(rep, fn(env), false)
	if rep.refused != 0 || !strings.Contains(buf.String(), "projects (0 registered, 1 allowlisted organisation(s), cap 50)") {
		t.Fatalf("on: %q", buf.String())
	}
	if strings.Contains(buf.String(), "never-opened-credential") || strings.Contains(buf.String(), dir) {
		t.Fatalf("the check prints a path: %q", buf.String())
	}
	env[projects.EnvMaxProjects] = "0"
	buf.Reset()
	rep = &report{out: &buf}
	checkProjects(rep, fn(env), false)
	if rep.refused != 1 || !strings.Contains(buf.String(), "refused") && !strings.Contains(buf.String(), "projects:") {
		t.Fatalf("a bad cap must refuse: %q", buf.String())
	}
	delete(env, projects.EnvMaxProjects)
	if err := os.WriteFile(filepath.Join(dir, projects.FileName), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	buf.Reset()
	rep = &report{out: &buf}
	checkProjects(rep, fn(env), false)
	if rep.refused != 1 {
		t.Fatalf("a malformed registry must refuse: %q", buf.String())
	}
}

// doctor --smoke expects list_projects exactly when the projects keys are set
func TestExpectedToolsIncludeListProjectsOnlyWhenConfigured(t *testing.T) {
	req, allowed := expectedTools(fn(nil), os.Geteuid(), false)
	if req["list_projects"] || allowed["list_projects"] {
		t.Fatal("list_projects expected without configuration")
	}
	env, _ := projectsEnv(t)
	req, allowed = expectedTools(fn(env), os.Geteuid(), false)
	if !req["list_projects"] || !allowed["list_projects"] {
		t.Fatal("list_projects not expected with the projects keys set")
	}
	env[projects.EnvMaxProjects] = "0" // an invalid configuration adds nothing: the start refuses it
	if req, _ := expectedTools(fn(env), os.Geteuid(), false); req["list_projects"] {
		t.Fatal("an invalid configuration still expects the tool")
	}
}

// `cirak config check` runs the projects section through the full check, like the other sections: a configuration that checks clean is the one that starts.
func TestConfigCheckRunsTheProjectsSectionEndToEnd(t *testing.T) {
	f := newFixture(t)
	f.write(t, cleanConfig)
	penv, _ := projectsEnv(t)
	out, code := check(t, f, penv, "--config", f.cfg)
	if code != 0 || !strings.Contains(out, "projects (0 registered, 1 allowlisted organisation(s), cap 50)") {
		t.Fatalf("valid projects: exit %d\n%s", code, out)
	}
	penv[projects.EnvMaxProjects] = "0"
	out, code = check(t, f, penv, "--config", f.cfg)
	if code != 2 || !strings.Contains(out, "projects:") {
		t.Fatalf("invalid projects: exit %d\n%s", code, out)
	}
	out, code = check(t, f, nil, "--config", f.cfg)
	if code != 0 || !strings.Contains(out, "projects are off") {
		t.Fatalf("no projects keys: exit %d\n%s", code, out)
	}
}
