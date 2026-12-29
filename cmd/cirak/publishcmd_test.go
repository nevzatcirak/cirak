package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
)

// PUB-3 part 2: `cirak publish forget` and the doctor's lines on the switches and the token's expiry.

const c40 = "1111111111111111111111111111111111111111"

func seedPublished(t *testing.T, reg, project string) string {
	t.Helper()
	dir := filepath.Join(reg, project)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "published.json")
	body := `{"v":2,"entries":{"id1/a1":{"name":"main","commit":"` + c40 + `","at":"2026-12-01T10:00:00Z"},"id1/a2":{"name":"main","commit":"` + c40 + `","at":"2026-12-02T10:00:00Z"}}}`
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPublishForgetRemovesOnlyThatBranchAndSaysTheBranchOnGitHubStays(t *testing.T) {
	reg := t.TempDir()
	p := seedPublished(t, reg, "api")
	env := func(k string) string {
		if k == projects.EnvRegistryDir {
			return reg
		}
		return ""
	}
	var out, errb bytes.Buffer
	if code := runPublish([]string{"forget", "api", "main", "a1"}, env, &out, &errb); code != 0 {
		t.Fatalf("%d %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "forgot workspace main, agent a1 in api (1 record)") || !strings.Contains(out.String(), "not touched") || errb.Len() != 0 {
		t.Errorf("%q %q", out.String(), errb.String())
	}
	b, _ := os.ReadFile(p)
	if strings.Contains(string(b), `"id1/a1"`) || !strings.Contains(string(b), `"id1/a2"`) {
		t.Errorf("the record: %s", b)
	}
	// again: nothing to forget, a non-zero code and no change
	out.Reset()
	errb.Reset()
	if code := runPublish([]string{"forget", "api", "main", "a1"}, env, &out, &errb); code != 1 || !strings.Contains(errb.String(), "no record of workspace main, agent a1") || out.Len() != 0 {
		t.Errorf("%d %q %q", code, out.String(), errb.String())
	}
}

func TestPublishForgetRefusesWrongUsageNamesAndAMissingRegistry(t *testing.T) {
	reg := t.TempDir()
	seedPublished(t, reg, "api")
	env := func(k string) string {
		if k == projects.EnvRegistryDir {
			return reg
		}
		return ""
	}
	for _, args := range [][]string{nil, {"forget"}, {"forget", "api", "main"}, {"forget", "api", "main", "a1", "x"}, {"remove", "api", "main", "a1"}} {
		var out, errb bytes.Buffer
		if code := runPublish(args, env, &out, &errb); code != 2 || !strings.Contains(errb.String(), "usage: cirak publish forget") {
			t.Errorf("%v: %d %q", args, code, errb.String())
		}
	}
	for _, args := range [][]string{{"forget", "../x", "main", "a1"}, {"forget", "api", "Main", "a1"}, {"forget", "api", "main", "a/1"}, {"forget", "api", "main", "-rf"}} {
		var out, errb bytes.Buffer
		if code := runPublish(args, env, &out, &errb); code != 1 || !strings.Contains(errb.String(), "refused") {
			t.Errorf("%v: %d %q", args, code, errb.String())
		}
	}
	var out, errb bytes.Buffer
	if code := runPublish([]string{"forget", "api", "main", "a1"}, func(string) string { return "" }, &out, &errb); code != 1 || !strings.Contains(errb.String(), projects.EnvRegistryDir) {
		t.Errorf("no registry: %d %q", code, errb.String())
	}
	var h bytes.Buffer
	if code := runPublish([]string{"--help"}, env, &h, &errb); code != 0 || !strings.Contains(h.String(), "NOT touched") {
		t.Errorf("help: %d %q", code, h.String())
	}
}

func doctorPublishEnv(t *testing.T, tokenBody string) (func(string) string, string, string) {
	t.Helper()
	dir := t.TempDir()
	reg := filepath.Join(dir, "reg")
	if err := os.Mkdir(reg, 0o700); err != nil {
		t.Fatal(err)
	}
	cred := filepath.Join(dir, "publish-token")
	if tokenBody != "" {
		if err := os.WriteFile(cred, []byte(tokenBody), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := map[string]string{"CIRAK_PUBLISH_ENABLED": "1", "CIRAK_PUBLISH_CREDENTIAL_FILE": cred, projects.EnvRegistryDir: reg, "CIRAK_CLAUDE_MODE": "two_user"}
	return func(k string) string { return m[k] }, reg, cred
}

func TestTheDoctorTellsTheSwitchesAndTheTokensExpiry(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	env, reg, cred := doctorPublishEnv(t, "")
	run := func() string {
		var out bytes.Buffer
		checkPublishState(&report{out: &out}, env, now)
		return out.String()
	}
	if got := run(); !strings.Contains(got, "operator's switch is off") || !strings.Contains(got, "ok       publishing: not set up yet: no token is set") {
		t.Errorf("fresh: %q", got)
	}
	sw := publish.NewSwitches(reg, cred, false)
	sw.SetClock(func() time.Time { return now })
	if err := sw.SetToken("github_pat_"+strings.Repeat("A", 40), "2027-06-30", "op"); err != nil {
		t.Fatal(err)
	}
	if err := sw.SetOperator(true, publish.Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	got := run()
	if !strings.Contains(got, "operator's switch is on") || !strings.Contains(got, "ok       publishing: a token is set; it expires on 2027-06-30") || strings.Contains(got, "github_pat_") {
		t.Errorf("set: %q", got)
	}
	if err := sw.SetToken("github_pat_"+strings.Repeat("A", 40), "2027-01-05", "op"); err != nil {
		t.Fatal(err)
	}
	if got := run(); !strings.Contains(got, "warning  publishing: the token expires on 2027-01-05 (within 14 days)") {
		t.Errorf("soon: %q", got)
	}
	// the expiry passes: the doctor says so; nothing is enforced
	var out bytes.Buffer
	checkPublishState(&report{out: &out}, env, time.Date(2027, 1, 6, 0, 0, 0, 0, time.UTC))
	if !strings.Contains(out.String(), "warning  publishing: the token expired on 2027-01-05") {
		t.Errorf("expired: %q", out.String())
	}
	// a damaged state file is said, never fixed or hidden
	if err := os.WriteFile(filepath.Join(reg, "publish_switches.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := run(); !strings.Contains(got, "cannot be read") || !strings.Contains(got, "publish_off") {
		t.Errorf("damaged: %q", got)
	}
}

func TestTheDoctorSaysNothingOfTheStateWithoutItsFilesAndTheHostCheckCallsIt(t *testing.T) {
	var out bytes.Buffer
	checkPublishState(&report{out: &out}, func(string) string { return "" }, time.Now())
	if out.Len() != 0 {
		t.Errorf("%q", out.String())
	}
	env, _, _ := doctorPublishEnv(t, "")
	out.Reset()
	checkPublishHost(&report{out: &out}, env)
	if !strings.Contains(out.String(), "operator's switch") {
		t.Errorf("the host check does not report the switches: %q", out.String())
	}
}

// WALK-25: installPublish is the rest of wirePublish with the git runner and the client given. It installs the publisher and the readiness hook, and refuses a registry directory that is not there.
func TestInstallPublishRegistersThePublisherAndTheReadinessHookAndNeedsTheRegistryDirectory(t *testing.T) {
	_, pw, rt, env := publishFixture(t)
	s := &mcp.Server{}
	pw.apply(s, false, nil)
	if s.Projects == nil || s.Projects.Publisher != nil {
		t.Fatalf("before: %+v", s.Projects)
	}
	rt.ensurer = &workspaceEnsurer{}
	if err := installPublish(env, s, pw, rt, &publish.ExecGit{Path: "/usr/bin/git"}, publish.NewGitHubOver(nil)); err != nil {
		t.Fatalf("installPublish: %v", err)
	}
	if _, ok := s.Projects.Publisher.(*publishAdapter); !ok {
		t.Errorf("the publisher is %T", s.Projects.Publisher)
	}
	if rt.ensurer.publishReady == nil {
		t.Error("create_session's can_publish hook was not installed")
	}
	pw2 := &projectsWiring{cfg: &projects.Config{RegistryDir: t.TempDir() + "/nope", CloneRoot: pw.cfg.CloneRoot}, reg: pw.reg}
	if err := installPublish(env, &mcp.Server{Projects: &mcp.ProjectsConfig{}}, pw2, rt, &publish.ExecGit{Path: "/usr/bin/git"}, publish.NewGitHubOver(nil)); err == nil {
		t.Error("a registry directory that is not there was accepted")
	}
}
