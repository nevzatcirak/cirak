package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// CLONE-KEY (D210): the helper command, the wiring of the key into the clones, the deny list.

const ckmTok = "github_pat_11AAAAAAA0abcdefghijklmnopqrstuvwxyz0123456789"

func TestTheCloneCredentialCommandAnswersGitAndNobodyElse(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	k := projects.NewCloneKey(dir, "")
	if err := k.SetToken(ckmTok, time.Now().AddDate(0, 0, 30).Format("2006-01-02"), "ada"); err != nil {
		t.Fatal(err)
	}
	ask := func(args []string, req string) (int, string) {
		var out bytes.Buffer
		code := runCloneCredential(args, strings.NewReader(req), &out, time.Now())
		return code, out.String()
	}
	req := "protocol=https\nhost=github.com\npath=shyntr/x.git\n\n"
	good := []string{"--dir", dir, "--orgs", "shyntr,acme", "get"}
	if code, out := ask(good, req); code != 0 || out != "username=x-access-token\npassword="+ckmTok+"\n" {
		t.Fatalf("%d %q", code, out)
	}
	for name, args := range map[string][]string{
		"another org":        {"--dir", dir, "--orgs", "acme", "get"},
		"a relative dir":     {"--dir", "rel", "--orgs", "shyntr", "get"},
		"an unclean dir":     {"--dir", dir + "/../x", "--orgs", "shyntr", "get"},
		"no orgs":            {"--dir", dir, "get"},
		"a bad org":          {"--dir", dir, "--orgs", "shyntr,a b", "get"},
		"another verb":       {"--dir", dir, "--orgs", "shyntr", "store"},
		"no verb":            {"--dir", dir, "--orgs", "shyntr"},
		"a stray argument":   {"--dir", dir, "--evil", "x", "--orgs", "shyntr", "get"},
		"the dir twice, bad": {"--dir", dir, "--orgs", "shyntr", "--dir", "rel", "get"},
	} {
		if code, out := ask(args, req); code != 0 || out != "" {
			t.Errorf("%s: %d %q (git must go on as with no helper)", name, code, out)
		}
	}
}

func TestTheKeyIsGivenToTheClonesOfAProcessThatStartedWithoutOne(t *testing.T) {
	f := newOnboardFixture(t, false)
	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	defer w.Close()
	if w.cfg.KeyHelper == nil || w.cloneKey == nil {
		t.Fatalf("not wired: %v %v", w.cfg.KeyHelper != nil, w.cloneKey != nil)
	}
	if w.cfg.EffectiveHelper() != "" {
		t.Fatalf("a helper before any key: %q", w.cfg.EffectiveHelper())
	}
	if err := w.cloneKey.SetToken(ckmTok, time.Now().AddDate(0, 0, 30).Format("2006-01-02"), "ada"); err != nil {
		t.Fatal(err)
	}
	h := w.cfg.EffectiveHelper()
	if !strings.HasPrefix(h, "!/") || !strings.Contains(h, " clone-credential --dir "+w.cfg.RegistryDir+" --orgs ") || strings.Contains(h, "github_pat") {
		t.Errorf("the helper after a key was set (no restart): %q", h)
	}
	if err := w.cloneKey.ClearToken("ada"); err != nil {
		t.Fatal(err)
	}
	if w.cfg.EffectiveHelper() != "" {
		t.Error("the helper stays after the key was removed")
	}
	// a read-only process takes no key from the console, and clones with it only if one is there
	ro, err := openProjects(fn(f.env), false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if ro.cloneKey != nil || cloneKeyAdmin(ro) != nil || cloneKeyAdmin(nil) != nil {
		t.Error("a process that cannot write holds the key's store")
	}
	if cloneKeyAdmin(w) == nil {
		t.Error("the writer has no store for the route")
	}
}

func TestTheKeyForReadingPrivateProjectsIsInTheClaudeDenyList(t *testing.T) {
	reg := "/srv/cirak/registry"
	home := t.TempDir()
	sys := func(string) string { return "" }
	with := claudeDenyList(denyEnv(map[string]string{projects.EnvRegistryDir: reg}), sys, home, "")
	without := claudeDenyList(denyEnv(nil), sys, home, "")
	for _, p := range []string{filepath.Join(reg, projects.CloneKeyFile), filepath.Join(reg, projects.CloneKeyMeta)} {
		found := false
		for _, v := range with {
			found = found || v == p
		}
		if !found {
			t.Errorf("%s is not denied: %v", p, with)
		}
	}
	if len(with) != len(without)+2 {
		t.Errorf("the registry key added %d entries, want the key and its record: %v", len(with)-len(without), with)
	}
}

// CLONE-KEY: the page's view of the key carries the state only, and the form is offered only where the POST can work.
func TestThePageViewOfTheReadingKeyIsTheStateAndTheFormNeedsTheSocketAndAWriter(t *testing.T) {
	if readKeyPage(nil, true) != nil {
		t.Error("a view without a wiring")
	}
	if readKeyPage(&projectsWiring{}, true) != nil {
		t.Error("a view of a wiring with no store for the key")
	}
	f := newOnboardFixture(t, false)
	w, err := openProjects(fn(f.env), false, false)
	if err != nil || w == nil {
		t.Fatalf("open: %v", err)
	}
	defer w.Close()
	if v := readKeyPage(w, true)(); v == nil || v.Set || !v.FormOn {
		t.Errorf("before a key: %+v", v)
	}
	if v := readKeyPage(w, false)(); v.FormOn {
		t.Error("the form is offered without the projects socket")
	}
	exp := time.Now().AddDate(0, 0, 30).Format("2006-01-02")
	if err := w.cloneKey.SetToken(ckmTok, exp, "ada"); err != nil {
		t.Fatal(err)
	}
	v := readKeyPage(w, true)()
	if !v.Set || v.Expires != exp || v.Expired || v.Unusable || strings.Contains(fmt.Sprintf("%+v", v), "github_pat") {
		t.Errorf("after a key: %+v", v)
	}
	w.cloneKey = nil // a process that may not write the registry
	if v := readKeyPage(w, true)(); !v.Set || v.FormOn {
		t.Errorf("a read-only process: %+v", v)
	}
}
