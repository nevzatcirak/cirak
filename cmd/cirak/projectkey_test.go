package main

import (
	"bytes"
	"errors"
	"github.com/nevzatcirak/cirak/internal/mcp"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
)

// PROJECT-KEY (#2717, D211): the helper command of one project's own key, the console's admin, the Bridge's own binary in the configuration and the agents' deny list.

const pkTok = "github_pat_11AAAAAAA0abcdefghijklmnopqrstuvwxyz0123456789"

func TestTheProjectCredentialCommandAnswersGitForOneRepositoryAndNobodyElse(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sw := publish.NewSwitches(dir, filepath.Join(dir, "common"), false)
	if err := sw.SetProjectKey("shyntr", "shyntr/x", pkTok, time.Now().AddDate(0, 0, 30).Format("2006-01-02"), "ada"); err != nil {
		t.Fatal(err)
	}
	ask := func(args []string, req string) (int, string) {
		var out bytes.Buffer
		code := runProjectCredential(args, strings.NewReader(req), &out, time.Now())
		return code, out.String()
	}
	req := "protocol=https\nhost=github.com\npath=shyntr/x.git\n\n"
	good := []string{"--dir", dir, "--project", "shyntr", "--repo", "shyntr/x", "get"}
	if code, out := ask(good, req); code != 0 || out != "username=x-access-token\npassword="+pkTok+"\n" {
		t.Fatalf("%d %q", code, out)
	}
	for name, args := range map[string][]string{
		"another repo":       {"--dir", dir, "--project", "shyntr", "--repo", "shyntr/y", "get"},
		"another project":    {"--dir", dir, "--project", "other", "--repo", "shyntr/x", "get"},
		"a relative dir":     {"--dir", "rel", "--project", "shyntr", "--repo", "shyntr/x", "get"},
		"an unclean dir":     {"--dir", dir + "/../x", "--project", "shyntr", "--repo", "shyntr/x", "get"},
		"a path as project":  {"--dir", dir, "--project", "../shyntr", "--repo", "shyntr/x", "get"},
		"a bad repo":         {"--dir", dir, "--project", "shyntr", "--repo", "shyntr", "get"},
		"another verb":       {"--dir", dir, "--project", "shyntr", "--repo", "shyntr/x", "store"},
		"no verb":            {"--dir", dir, "--project", "shyntr", "--repo", "shyntr/x"},
		"a stray argument":   {"--dir", dir, "--evil", "x", "--project", "shyntr", "--repo", "shyntr/x", "get"},
		"the dir twice, bad": {"--dir", dir, "--project", "shyntr", "--repo", "shyntr/x", "--dir", "rel", "get"},
	} {
		if code, out := ask(args, req); code != 0 || out != "" {
			t.Errorf("%s: %d %q (git must go on as with no helper)", name, code, out)
		}
	}
	// the common helper's request for another repository gets nothing either
	if _, out := ask(good, "protocol=https\nhost=github.com\npath=shyntr/y.git\n\n"); out != "" {
		t.Errorf("a request for another repository: %q", out)
	}
}

func TestTheConsolesAdminCanSetTheProjectsKeyAndTheConfigurationNamesTheBridgesOwnBinary(t *testing.T) {
	f, pw, _, env := publishFixture(t)
	_ = f
	a := publishAdmin(env, pw)
	ka, ok := a.(projects.ProjectKeyAdmin)
	if !ok {
		t.Fatalf("%T is not a ProjectKeyAdmin", a)
	}
	if err := ka.SetKeyChoice("shyntr", true, "ada"); err != nil {
		t.Fatal(err)
	}
	if err := ka.SetProjectKey("shyntr", "shyntr/x", pkTok, time.Now().AddDate(0, 0, 30).Format("2006-01-02"), "ada"); err != nil {
		t.Fatal(err)
	}
	cfg := publishConfig(env, pw.cfg)
	if !filepath.IsAbs(cfg.Binary) {
		t.Fatalf("the configuration has no binary: %q", cfg.Binary)
	}
	if v, err := cfg.Switches.View("shyntr"); err != nil || !v.OwnKey {
		t.Errorf("view %+v %v", v, err)
	}
	if err := ka.ClearProjectKey("shyntr", "ada"); err != nil {
		t.Fatal(err)
	}
	if err := ka.SetKeyChoice("shyntr", false, "ada"); err != nil {
		t.Fatal(err)
	}
}

func TestTheDenyListNamesTheOwnKeyFilesThatExist(t *testing.T) {
	home := t.TempDir()
	reg := t.TempDir()
	_ = os.Chmod(reg, 0o700)
	sw := publish.NewSwitches(reg, filepath.Join(reg, "common"), false)
	if err := sw.SetProjectKey("shyntr", "shyntr/x", pkTok, time.Now().AddDate(0, 0, 30).Format("2006-01-02"), "ada"); err != nil {
		t.Fatal(err)
	}
	sys := func(string) string { return "" }
	got := claudeDenyList(denyEnv(map[string]string{projects.EnvRegistryDir: reg}), sys, home, "")
	for _, want := range []string{publish.OwnKeyFile(reg, "shyntr"), publish.OwnKeyMeta(reg, "shyntr"), filepath.Join(reg, projects.CloneKeyFile)} {
		found := false
		for _, g := range got {
			found = found || g == want
		}
		if !found {
			t.Errorf("%s is not in the deny list", want)
		}
	}
}

// FIX-2877 P2-1: the store of the console carries the operator's acceptance, so a project's key is refused where the agent may read it and the operator did not accept that.
func TestTheStoreOfTheConsoleRefusesAProjectKeyWhereTheAgentRunsAsTheBridgeUser(t *testing.T) {
	exp := time.Now().AddDate(0, 0, 30).Format("2006-01-02")
	for name, c := range map[string]struct {
		same, accept string
		want         string
	}{
		"same user, not accepted":    {"single_user", "", publish.ReasonKeyExposed},
		"same user, accepted":        {"single_user", "1", ""},
		"another user, not accepted": {"", "", ""},
	} {
		f, pw, _, env := publishFixture(t)
		if c.same != "" {
			f.env["CIRAK_CLAUDE_MODE"], f.env["CIRAK_CLAUDE_COMMAND"] = c.same, "/bin/true"
		}
		if c.accept != "" {
			f.env["CIRAK_PUBLISH_ACCEPT_SAME_USER"] = c.accept
		}
		ka, ok := publishAdmin(env, pw).(projects.ProjectKeyAdmin)
		if !ok {
			t.Fatalf("%s: no key admin", name)
		}
		err := ka.SetProjectKey("shyntr", "shyntr/x", pkTok, exp, "ada")
		got := ""
		if err != nil {
			var cr interface{ ClosedReason() string }
			if errors.As(err, &cr) {
				got = cr.ClosedReason()
			} else {
				got = err.Error()
			}
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// FIX-2877 P3-2: the start removes the temp files of a key that a crash left, and nothing else.
func TestTheStartSweepsTheLeftoverTempFilesOfAProjectKey(t *testing.T) {
	_, pw, rt, env := publishFixture(t)
	left := filepath.Join(pw.cfg.RegistryDir, "project-key-shyntr.key.tmp-4242")
	keep := filepath.Join(pw.cfg.RegistryDir, "notes.tmp-1")
	for _, p := range []string{left, keep} {
		if err := os.WriteFile(p, []byte(pkTok), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := &mcp.Server{}
	(&projectsWiring{cfg: pw.cfg, reg: pw.reg}).apply(s, false, nil)
	if err := wirePublish(env, os.Geteuid(), s, pw, rt, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(left); err == nil {
		t.Error("the leftover temp file of a key is still there")
	}
	if _, err := os.Lstat(keep); err != nil {
		t.Errorf("a file that is not a key's was removed: %v", err)
	}
}

// FIX-2877-2 (D211): removing a project, or registering one under a name an earlier project left a key for, forgets that key and says so; both paths use the same function and it needs no publishing switch.
func TestTheOwnKeyOfAProjectIsForgottenWithItAndSaidSo(t *testing.T) {
	reg := t.TempDir()
	_ = os.Chmod(reg, 0o700)
	pcfg := &projects.Config{RegistryDir: reg}
	sw := publish.NewSwitches(reg, filepath.Join(reg, "common"), false)
	exp := time.Now().AddDate(0, 0, 30).Format("2006-01-02")
	if err := sw.SetKeyChoice("shyntr", true, "ada"); err != nil {
		t.Fatal(err)
	}
	if err := sw.SetProjectKey("shyntr", "shyntr/x", pkTok, exp, "ada"); err != nil {
		t.Fatal(err)
	}
	if err := sw.SetProjectKey("other", "shyntr/y", pkTok, exp, "ada"); err != nil {
		t.Fatal(err)
	}
	f := forgetOwnKeyOf(pcfg)
	if f == nil || forgetOwnKeyOf(nil) != nil || forgetOwnKeyOf(&projects.Config{}) != nil {
		t.Fatal("the function is wired for a registry directory only")
	}
	if !f("shyntr") {
		t.Error("a key that was there is not said")
	}
	if f("shyntr") {
		t.Error("a second forgetting says there was a key")
	}
	if v, err := sw.View("shyntr"); err != nil || v.OwnKey {
		t.Errorf("the choice stays: %+v %v", v, err)
	}
	if _, err := os.Lstat(publish.OwnKeyFile(reg, "shyntr")); err == nil {
		t.Error("the key's file stays")
	}
	if _, err := os.Lstat(publish.OwnKeyFile(reg, "other")); err != nil {
		t.Errorf("another project's key went too: %v", err)
	}
}

func TestTheRemoverAndTheOnboardingServiceAreGivenTheKeyForgetting(t *testing.T) {
	f := newOnboardFixture(t, false)
	w, err := openProjects(fn(f.env), true, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	defer w.Close()
	if rm, ok := projectRemover(fn(f.env), w, nil).(*projects.Remover); !ok || rm.ForgetKey == nil {
		t.Errorf("the remover has no key forgetting")
	}
	if w.onboard == nil || w.onboard.ForgetKey == nil {
		t.Errorf("the onboarding service has no key forgetting")
	}
}
