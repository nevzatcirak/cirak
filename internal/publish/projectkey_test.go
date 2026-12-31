package publish

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/projects"
)

// PROJECT-KEY (#2717, D211): a project may publish with a key of its own; the common key is the default; nothing falls back.

const ownToken = "github_pat_OWNKEYOWNKEYOWNKEYOWNKEY_0123456789"

var remoteOrgRepo = projects.Remote{Org: "org", Repo: "repo"}

func ownRig(t *testing.T) (*rig, *Switches) {
	t.Helper()
	r := newRig(t)
	commit(t, r.agent, "f1.txt", "1\n")
	sw := NewSwitches(r.reg, r.cfg.CredentialFile, false)
	r.cfg.Switches = sw
	r.cfg.Binary = "/usr/bin/true"
	_ = sw.SetOperator(true, Statement{}, "op")
	_ = sw.SetProject("proj", true, true, "op")
	return r, sw
}

func TestTheOwnKeyIsStoredPrivatelyUnderNamesOfTheRegistryAndRefusesWhatTheCommonOneRefuses(t *testing.T) {
	r, sw := ownRig(t)
	for name, c := range map[string]struct{ tok, exp, want string }{
		"classic":   {"ghp_" + strings.Repeat("a", 36), "2099-01-01", ReasonClassic},
		"shape":     {"nonsense", "2099-01-01", ReasonBadToken},
		"no expiry": {ownToken, "", ReasonBadExpiry},
		"too far":   {ownToken, time.Now().AddDate(3, 0, 0).Format("2006-01-02"), ReasonBadExpiry},
		"past":      {ownToken, "2001-01-01", ReasonBadExpiry},
	} {
		if err := sw.SetProjectKey("proj", "org/repo", c.tok, c.exp, "op"); word2(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
	if err := sw.SetProjectKey("../x", "org/repo", ownToken, time.Now().AddDate(0, 1, 0).Format("2006-01-02"), "op"); word2(err) != ReasonUnknownPrj {
		t.Errorf("a name outside the shape: %v", err)
	}
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	if err := sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op"); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Lstat(OwnKeyFile(r.reg, "proj"))
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Errorf("key file %v %v", fi, err)
	}
	if fi, err := os.Lstat(OwnKeyMeta(r.reg, "proj")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("record %v %v", fi, err)
	}
	if OwnKeyFile(r.reg, "a") == OwnKeyMeta(r.reg, "a") || OwnKeyFile(r.reg, "a.meta") == OwnKeyMeta(r.reg, "a") || OwnKeyFile(r.reg, "a") == OwnKeyMeta(r.reg, "a.key") {
		t.Error("a project's key file can be another project's record")
	}
	st, _ := sw.Status()
	if got := st.ProjectKey["proj"]; !got.Usable() || got.Expires != exp {
		t.Errorf("status %+v", got)
	}
	if st.ProjectKeyOwn["proj"] {
		t.Error("setting the key chose it")
	}
	if b, _ := os.ReadFile(filepath.Join(r.reg, switchesFile)); bytes.Contains(b, []byte("github_pat_")) {
		t.Error("the key is in the switches file")
	}
	if err := sw.ClearProjectKey("proj", "op"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{OwnKeyFile(r.reg, "proj"), OwnKeyMeta(r.reg, "proj")} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s is still there", p)
		}
	}
}

func word2(err error) string {
	if r, ok := err.(*Refusal); ok {
		return r.Reason
	}
	if err == nil {
		return ""
	}
	return err.Error()
}

func TestAProjectWithNoChoiceUsesTheCommonKeyAndNothingChangesAtAnUpgrade(t *testing.T) {
	r, _ := ownRig(t)
	got := r.cfg.ForProject("proj", remoteOrgRepo, time.Now())
	if got.Own || got.Helper != r.cfg.Helper || got.CredentialFile != r.cfg.CredentialFile || len(got.HelperArgv) != 0 {
		t.Errorf("%+v", got)
	}
	if e := r.pub.Ready(context.Background(), r.req()); e != nil {
		t.Errorf("ready: %v", e)
	}
	// an old switches file with no key word is read as it was
	if b, _ := os.ReadFile(filepath.Join(r.reg, switchesFile)); bytes.Contains(b, []byte(`"key"`)) {
		t.Errorf("a project that never chose has a key word: %s", b)
	}
}

func TestAProjectThatChoseItsOwnKeyUsesItAndOnlyItAndNeverTheCommonOne(t *testing.T) {
	r, sw := ownRig(t)
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	if err := sw.SetKeyChoice("proj", true, "op"); err != nil {
		t.Fatal(err)
	}
	// own chosen, none set: refused, although the common key is there and good
	if e := r.pub.Ready(context.Background(), r.req()); word(e) != WordNoCredential {
		t.Errorf("ready with no own key: %q", word(e))
	}
	if _, e := r.pub.Publish(context.Background(), r.req()); word(e) != WordNoCredential {
		t.Errorf("publish with no own key: %q", word(e))
	}
	if c := r.cfg.ForProject("proj", remoteOrgRepo, time.Now()); c.CredentialFile != "" || c.Helper != "" || c.Own {
		t.Errorf("no key means no key: %+v", c)
	}
	if err := sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op"); err != nil {
		t.Fatal(err)
	}
	c := r.cfg.ForProject("proj", remoteOrgRepo, time.Now())
	if !c.Own || c.CredentialFile != OwnKeyFile(r.reg, "proj") || !strings.HasPrefix(c.Helper, "!/usr/bin/true project-credential --dir "+r.reg+" --project proj --repo org/repo") {
		t.Fatalf("%+v", c)
	}
	if e := r.pub.Ready(context.Background(), r.req()); e != nil {
		t.Errorf("ready with its own key: %v", e)
	}
	if _, e := r.pub.Publish(context.Background(), r.req()); e != nil {
		t.Fatalf("publish with its own key: %v", e)
	}
	sawOwn := false
	for _, s := range r.g.specs {
		line := strings.Join(s.Argv, " ")
		if strings.Contains(line, r.cfg.Helper) {
			t.Errorf("the common helper reached a git of an own-key project: %s", line)
		}
		sawOwn = sawOwn || strings.Contains(line, "project-credential --dir "+r.reg+" --project proj --repo org/repo")
		if strings.Contains(line, ownToken) {
			t.Error("the key is in an argument")
		}
	}
	if !sawOwn {
		t.Error("no git of the publication used the project's own helper")
	}
	// expired: no key, no fall back
	if c := r.cfg.ForProject("proj", remoteOrgRepo, time.Now().AddDate(0, 3, 0)); c.CredentialFile != "" || c.Helper != "" {
		t.Errorf("an expired key is used: %+v", c)
	}
	// the key file is wider than 0600: not used
	_ = os.Chmod(OwnKeyFile(r.reg, "proj"), 0o644)
	if c := r.cfg.ForProject("proj", remoteOrgRepo, time.Now()); c.CredentialFile != "" || c.Helper != "" {
		t.Errorf("an open key file is used: %+v", c)
	}
	_ = os.Chmod(OwnKeyFile(r.reg, "proj"), 0o600)
	// a link where the file should be
	_ = os.Remove(OwnKeyFile(r.reg, "proj"))
	_ = os.Symlink(r.cfg.CredentialFile, OwnKeyFile(r.reg, "proj"))
	if c := r.cfg.ForProject("proj", remoteOrgRepo, time.Now()); c.CredentialFile != "" || c.Helper != "" {
		t.Errorf("a link is used: %+v", c)
	}
	// choosing the common key again
	if err := sw.SetKeyChoice("proj", false, "op"); err != nil {
		t.Fatal(err)
	}
	if c := r.cfg.ForProject("proj", remoteOrgRepo, time.Now()); c.Own || c.Helper != r.cfg.Helper {
		t.Errorf("%+v", c)
	}
}

func TestACoreWithAnUnreadableSwitchRecordOrAnUnnameableHelperGivesNoKey(t *testing.T) {
	r, sw := ownRig(t)
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	_ = sw.SetKeyChoice("proj", true, "op")
	_ = sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op")
	for name, mod := range map[string]func(c *Config){
		"no binary":       func(c *Config) { c.Binary = "" },
		"relative binary": func(c *Config) { c.Binary = "cirak" },
		"unsafe binary":   func(c *Config) { c.Binary = "/tmp/a b/cirak" },
		"unsafe dir":      func(c *Config) { c.RegistryDir = r.reg + "/x;y" },
	} {
		c := r.cfg
		mod(&c)
		if got := c.ForProject("proj", remoteOrgRepo, time.Now()); got.CredentialFile != "" || got.Helper != "" || got.Own {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// a switches file that cannot be read: no key at all, not even the common one
	_ = os.WriteFile(filepath.Join(r.reg, switchesFile), []byte("{broken"), 0o600)
	if got := r.cfg.ForProject("proj", remoteOrgRepo, time.Now()); got.CredentialFile != "" || got.Helper != "" {
		t.Errorf("an unreadable record gave a key: %+v", got)
	}
}

func TestTheProjectsCredentialHelperAnswersOnlyForItsRepositoryAndWhileTheKeyIsUsable(t *testing.T) {
	r, sw := ownRig(t)
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	_ = sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op")
	ask := func(verb, dir, project, repo, req string, now time.Time) string {
		var out bytes.Buffer
		ServeProjectCredential(verb, strings.NewReader(req), &out, dir, project, repo, now)
		return out.String()
	}
	good := "protocol=https\nhost=github.com\npath=org/repo.git\n\n"
	if got := ask("get", r.reg, "proj", "org/repo", good, time.Now()); got != "username=x-access-token\npassword="+ownToken+"\n" {
		t.Errorf("the good request: %q", got)
	}
	for name, c := range map[string]struct{ verb, dir, project, repo, req string }{
		"another repository": {"get", r.reg, "proj", "org/repo", "protocol=https\nhost=github.com\npath=org/other.git\n\n"},
		"another org":        {"get", r.reg, "proj", "org/repo", "protocol=https\nhost=github.com\npath=evil/repo.git\n\n"},
		"another host":       {"get", r.reg, "proj", "org/repo", "protocol=https\nhost=example.com\npath=org/repo.git\n\n"},
		"http":               {"get", r.reg, "proj", "org/repo", "protocol=http\nhost=github.com\npath=org/repo.git\n\n"},
		"store":              {"store", r.reg, "proj", "org/repo", good},
		"erase":              {"erase", r.reg, "proj", "org/repo", good},
		"another project":    {"get", r.reg, "other", "org/repo", good},
		"a name with a dot":  {"get", r.reg, "..", "org/repo", good},
		"no repo given":      {"get", r.reg, "proj", "", good},
	} {
		if got := ask(c.verb, c.dir, c.project, c.repo, c.req, time.Now()); got != "" {
			t.Errorf("%s answered: %q", name, got)
		}
	}
	if got := ask("get", r.reg, "proj", "org/repo", good, time.Now().AddDate(0, 3, 0)); got != "" {
		t.Errorf("an expired key answered: %q", got)
	}
	_ = os.Chmod(OwnKeyFile(r.reg, "proj"), 0o640)
	if got := ask("get", r.reg, "proj", "org/repo", good, time.Now()); got != "" {
		t.Errorf("an open file answered: %q", got)
	}
}

func TestEveryReaderOfTheKeyAsksForTheProjectsOwnAndTheMergeSettingIsBoundToIt(t *testing.T) {
	r, sw := ownRig(t)
	// a stand-in binary that writes down how it was started and answers like the helper
	bin := filepath.Join(t.TempDir(), "cirak-stub")
	argsFile := filepath.Join(t.TempDir(), "args")
	_ = os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\" > "+argsFile+"\nprintf 'password=OWN'\n"), 0o755)
	r.cfg.Binary = bin
	common := filepath.Join(t.TempDir(), "common-helper")
	commonArgs := filepath.Join(t.TempDir(), "cargs")
	_ = os.WriteFile(common, []byte("#!/bin/sh\necho \"$@\" > "+commonArgs+"\nprintf 'password=COMMON'\n"), 0o755)
	r.cfg.Helper = common
	read := MergeTokenReader(func() Config { return r.cfg })
	tok, e := read(context.Background(), "proj", remoteOrgRepo)
	if e != nil || string(tok) != "COMMON" {
		t.Fatalf("common: %q %v", tok, e)
	}
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	_ = sw.SetKeyChoice("proj", true, "op")
	if tok, e := read(context.Background(), "proj", remoteOrgRepo); e == nil || len(tok) != 0 {
		t.Errorf("own chosen, none set: %q %v", tok, e)
	}
	_ = os.Remove(argsFile)
	_ = sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op")
	tok, e = read(context.Background(), "proj", remoteOrgRepo)
	if e != nil || string(tok) != "OWN" {
		t.Fatalf("own: %q %v", tok, e)
	}
	b, _ := os.ReadFile(argsFile)
	if got := strings.TrimSpace(string(b)); got != "project-credential --dir "+r.reg+" --project proj --repo org/repo get" {
		t.Errorf("the helper was started as %q", got)
	}
	// another project with no choice still reads the common one
	_ = sw.SetProject("other", true, true, "op")
	if tok, e := read(context.Background(), "other", remoteOrgRepo); e != nil || string(tok) != "COMMON" {
		t.Errorf("another project: %q %v", tok, e)
	}
	// the merge setting is bound to the key it was made with
	if err := sw.SetMerge("proj", "ask", "squash", "org/repo", "op"); err != nil {
		t.Fatal(err)
	}
	if l, _, _ := sw.MergeSetting("proj", "org/repo"); l != "ask" {
		t.Fatalf("setting %q", l)
	}
	time.Sleep(1100 * time.Millisecond) // the key's time is in seconds
	_ = sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op")
	if l, _, _ := sw.MergeSetting("proj", "org/repo"); l != "" {
		t.Errorf("a key set again kept the setting: %q", l)
	}
	if err := sw.SetMerge("proj", "ask", "squash", "org/repo", "op"); err != nil {
		t.Fatal(err)
	}
	_ = sw.SetKeyChoice("proj", false, "op")
	if l, _, _ := sw.MergeSetting("proj", "org/repo"); l != "" {
		t.Errorf("another key chosen kept the setting: %q", l)
	}
	if b, _ := os.ReadFile(filepath.Join(r.reg, switchesFile)); bytes.Contains(b, []byte(`"merge":"ask"`)) {
		t.Errorf("the setting is still stored after the key changed: %s", b)
	}
}

func TestACredentialOfAnOwnKeyIsNotSetWhenItsFileIsOpenOrNotAFile(t *testing.T) {
	r, sw := ownRig(t)
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	_ = sw.SetKeyChoice("proj", true, "op")
	_ = sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op")
	c := r.cfg.ForProject("proj", remoteOrgRepo, time.Now())
	if !credentialSet(c) {
		t.Fatal("a good own key is not set")
	}
	_ = os.Chmod(c.CredentialFile, 0o666)
	if credentialSet(c) {
		t.Error("an open file is a credential")
	}
	_ = os.Chmod(c.CredentialFile, 0o600)
	c.HelperArgv = nil
	if credentialSet(c) {
		t.Error("an own key with no helper is a credential")
	}
}

func TestSwitchingPublishingDoesNotChangeTheChoiceAndRemovingTheKeyKeepsIt(t *testing.T) {
	r, sw := ownRig(t)
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	_ = sw.SetKeyChoice("proj", true, "op")
	_ = sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op")
	_ = sw.SetProject("proj", false, false, "op")
	_ = sw.SetProject("proj", true, true, "op")
	if v, _ := sw.View("proj"); !v.OwnKey {
		t.Error("the project's switch dropped its choice")
	}
	_ = sw.ClearProjectKey("proj", "op")
	if v, _ := sw.View("proj"); !v.OwnKey {
		t.Error("clearing the key chose the common one by itself")
	}
	if e := r.pub.Ready(context.Background(), r.req()); word(e) != WordNoCredential {
		t.Errorf("after clearing: %q", word(e))
	}
	// removing a project takes its key and its choice, and says there was one
	_ = sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op")
	had, err := sw.ForgetProjectKey("proj")
	if err != nil || !had {
		t.Errorf("forget: %v %v", had, err)
	}
	if v, _ := sw.View("proj"); v.OwnKey {
		t.Error("the choice stayed")
	}
	if _, err := os.Lstat(OwnKeyFile(r.reg, "proj")); err == nil {
		t.Error("the key stayed")
	}
	if had, _ := sw.ForgetProjectKey("proj"); had {
		t.Error("a second forget says there was a key")
	}
}

func TestAKeyIsForTheOneRepositoryItWasSetForAndAProjectWhoseRemoteChangedHasNoKey(t *testing.T) {
	r, sw := ownRig(t)
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	_ = sw.SetKeyChoice("proj", true, "op")
	if err := sw.SetProjectKey("proj", "not a repo", ownToken, exp, "op"); word2(err) != ReasonNoRemote {
		t.Errorf("a remote of no shape: %v", err)
	}
	if err := sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op"); err != nil {
		t.Fatal(err)
	}
	if c := r.cfg.ForProject("proj", projects.Remote{Org: "org", Repo: "repo"}, time.Now()); !c.Own {
		t.Fatalf("%+v", c)
	}
	if c := r.cfg.ForProject("proj", projects.Remote{Org: "ORG", Repo: "Repo"}, time.Now()); !c.Own {
		t.Errorf("a case of letters is the same repository: %+v", c)
	}
	for _, rem := range []projects.Remote{{Org: "org", Repo: "other"}, {Org: "evil", Repo: "repo"}} {
		if c := r.cfg.ForProject("proj", rem, time.Now()); c.CredentialFile != "" || c.Helper != "" || c.Own {
			t.Errorf("%v: a key set for another repository is used: %+v", rem, c)
		}
	}
	var out bytes.Buffer
	ServeProjectCredential("get", strings.NewReader("protocol=https\nhost=github.com\npath=org/other.git\n\n"), &out, r.reg, "proj", "org/other", time.Now())
	if out.Len() != 0 {
		t.Errorf("the helper answered for another repository: %q", out.String())
	}
	st, _ := sw.Status()
	if st.ProjectKey["proj"].Repo != "org/repo" {
		t.Errorf("status %+v", st.ProjectKey["proj"])
	}
}

func TestTheOwnKeyFilesAreNamedForTheDenyListByTheNamesTheBridgeWrites(t *testing.T) {
	r, sw := ownRig(t)
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	_ = sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op")
	_ = os.WriteFile(filepath.Join(r.reg, "project-key-a b.key"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(r.reg, "project-key-.key"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(r.reg, "project-key-x.txt"), []byte("x"), 0o600)
	_ = os.WriteFile(filepath.Join(r.reg, "clone-key"), []byte("x"), 0o600)
	got := OwnKeyFiles(r.reg)
	want := map[string]bool{OwnKeyFile(r.reg, "proj"): true, OwnKeyMeta(r.reg, "proj"): true}
	if len(got) != 2 || !want[got[0]] || !want[got[1]] {
		t.Errorf("%v", got)
	}
	if OwnKeyFiles("") != nil {
		t.Error("no dir")
	}
}

// FIX-2877 P2-1 (#2881): the deny list names the own key files that exist at the start and a deny rule has no glob, so a key set later is readable by an agent that runs as the Bridge's user. Where a
// harness with a shell may run as the Bridge's user and the operator has not accepted that exposure (D155/D156), a key of its own is not taken at all: the person is told why, nothing is written.
func TestAProjectKeyIsRefusedWhereTheAgentCouldReadItAndTheOperatorHasNotAcceptedThat(t *testing.T) {
	r, _ := ownRig(t)
	exp := time.Now().AddDate(0, 1, 0).Format("2006-01-02")
	sw := NewSwitches(r.reg, r.cfg.CredentialFile, true) // same user
	if err := sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op"); word2(err) != ReasonKeyExposed {
		t.Fatalf("same user, not accepted: %v", err)
	}
	if fs := OwnKeyFiles(r.reg); len(fs) != 0 {
		t.Errorf("files were written: %v", fs)
	}
	if b, _ := os.ReadFile(filepath.Join(r.reg, switchesFile)); bytes.Contains(b, []byte(`"proj"`)) && bytes.Contains(b, []byte(`"key"`)) {
		t.Errorf("a record of the key was made: %s", b)
	}
	sw.AcceptSameUser = true // the operator accepted (publish.accept_same_user)
	if err := sw.SetProjectKey("proj", "org/repo", ownToken, exp, "op"); err != nil {
		t.Fatalf("same user, accepted: %v", err)
	}
	if len(OwnKeyFiles(r.reg)) != 2 {
		t.Errorf("files: %v", OwnKeyFiles(r.reg))
	}
	// the choice and the removal are never refused for it: nothing secret is written
	sw2 := NewSwitches(r.reg, r.cfg.CredentialFile, true)
	if err := sw2.SetKeyChoice("proj", true, "op"); err != nil {
		t.Errorf("the choice: %v", err)
	}
	if err := sw2.ClearProjectKey("proj", "op"); err != nil {
		t.Errorf("the removal: %v", err)
	}
}

// FIX-2877 P3-2: a crash between CreateTemp and the rename leaves `<file>.tmp-NNN` holding the token. The deny list names such a leftover, and the start sweeps it.
func TestALeftoverTempOfAKeyIsNamedByTheDenyListAndSweptAtTheStart(t *testing.T) {
	r, sw := ownRig(t)
	if err := sw.SetProjectKey("proj", "org/repo", ownToken, time.Now().AddDate(0, 1, 0).Format("2006-01-02"), "op"); err != nil {
		t.Fatal(err)
	}
	k := filepath.Base(OwnKeyFile(r.reg, "proj"))
	m := filepath.Base(OwnKeyMeta(r.reg, "proj"))
	for _, n := range []string{k + ".tmp-123456", m + ".tmp-9"} {
		if err := os.WriteFile(filepath.Join(r.reg, n), []byte(ownToken), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	other := filepath.Join(r.reg, switchesFile+".tmp-1") // not a key's: left alone
	_ = os.WriteFile(other, []byte("{}"), 0o600)
	_ = os.Symlink("/etc/passwd", filepath.Join(r.reg, "project-key-link.key.tmp-5")) // a link is not removed through
	if got := OwnKeyFiles(r.reg); len(got) != 5 {
		t.Fatalf("the deny list names %v", got)
	}
	if n := SweepOwnKeyTemps(r.reg); n != 2 {
		t.Fatalf("swept %d, want 2", n)
	}
	if got := OwnKeyFiles(r.reg); len(got) != 3 {
		t.Errorf("after the sweep: %v", got)
	}
	if _, err := os.Stat(other); err != nil {
		t.Errorf("a file that is not a key's was removed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(r.reg, "project-key-link.key.tmp-5")); err != nil {
		t.Errorf("the link was touched: %v", err)
	}
}
