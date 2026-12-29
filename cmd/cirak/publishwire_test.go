package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
	"github.com/nevzatcirak/cirak/internal/workspace"
	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// PUB-1 (ADR-022 A3): the wiring of publish_branch. Off by default; on only with the key, the lifecycle word, the token file and its helper, and never with the projects' own read-only token.

func publishFixture(t *testing.T) (*onboardFixture, *projectsWiring, *workspaceRuntime, func(string) string) {
	t.Helper()
	f := newOnboardFixture(t, true)
	pcred, phelper := filepath.Join(filepath.Dir(f.root), "publish-token"), filepath.Join(filepath.Dir(f.root), "publish-helper")
	if err := os.WriteFile(pcred, []byte("PUBLISH-CANARY\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(phelper, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	f.env["CIRAK_PUBLISH_ENABLED"], f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"], f.env["CIRAK_PUBLISH_CREDENTIAL_HELPER"] = "1", pcred, phelper
	writeLifecycle(t, f, `{"roots":[{"path":"`+f.root+`","modes":["onboard","publish"]}]}`)
	cfg, err := projects.FromEnv(func(k string) string { return f.env[k] })
	if err != nil || cfg == nil {
		t.Fatalf("%v", err)
	}
	pw := &projectsWiring{cfg: cfg, reg: &projects.Registry{}}
	rt := &workspaceRuntime{provider: &docker.Provider{}, registry: &workspace.Registry{}}
	return f, pw, rt, func(k string) string { return f.env[k] }
}

func TestPublishingIsOffByDefaultAndRegistersNothing(t *testing.T) {
	f, pw, rt, env := publishFixture(t)
	delete(f.env, "CIRAK_PUBLISH_ENABLED")
	s := &mcp.Server{}
	w := &projectsWiring{cfg: pw.cfg}
	w.apply(s, false, nil)
	if err := wirePublish(env, os.Geteuid(), s, pw, rt, false); err != nil || s.Projects.Publisher != nil {
		t.Fatalf("%v %v", err, s.Projects.Publisher)
	}
	f.env["CIRAK_PUBLISH_ENABLED"] = "0"
	if err := wirePublish(env, os.Geteuid(), s, pw, rt, false); err != nil || s.Projects.Publisher != nil {
		t.Fatalf("%v", err)
	}
}

func TestPublishingNeedsEveryWordOfTheOperatorAndRefusesToStartWithoutOne(t *testing.T) {
	uid := os.Geteuid()
	f, pw, rt, env := publishFixture(t)
	if err := checkPublish(env, uid, pw, rt); err != nil {
		t.Fatalf("the complete configuration is refused: %v", err)
	}
	if err := checkPublish(env, uid, nil, rt); err == nil {
		t.Error("no projects service accepted")
	}
	if err := checkPublish(env, uid, pw, nil); err == nil {
		t.Error("no workspace runtime accepted")
	}
	writeLifecycle(t, f, `{"roots":[{"path":"`+f.root+`","modes":["onboard"]}]}`)
	if err := checkPublish(env, uid, pw, rt); err == nil || !strings.Contains(err.Error(), "mode publish") {
		t.Errorf("a root without the word publish: %v", err)
	}
	writeLifecycle(t, f, `{"roots":[{"path":"`+f.root+`","modes":["onboard","publish"]}]}`)
	for key, want := range map[string]string{"CIRAK_PUBLISH_CREDENTIAL_FILE": "", "CIRAK_PUBLISH_CREDENTIAL_HELPER": "", "CIRAK_PUBLISH_CREDENTIAL_FILE=projects": f.cred} {
		k := strings.SplitN(key, "=", 2)[0]
		old := f.env[k]
		f.env[k] = want
		if err := checkPublish(env, uid, pw, rt); err == nil {
			t.Errorf("%s = %q accepted", key, want)
		}
		f.env[k] = old
	}
	if err := os.Chmod(f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"], 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkPublish(env, uid, pw, rt); err != nil { // FIX-2203 (P2-1 of #2204): a file others can read stops publishing, never the Bridge
		t.Errorf("a token file others can read stops the whole Bridge: %v", err)
	}
}

func TestPublishingRegistersTheToolOnlyForAWriterAndTheTokenIsInTheDenyList(t *testing.T) {
	f, pw, rt, env := publishFixture(t)
	w := &projectsWiring{cfg: pw.cfg, reg: pw.reg}
	s := &mcp.Server{}
	w.apply(s, false, nil)
	if err := wirePublish(env, os.Geteuid(), s, pw, rt, true); err != nil || s.Projects.Publisher != nil {
		t.Errorf("a read-only process: %v", err)
	}
	if err := wirePublish(env, os.Geteuid(), s, pw, rt, false); err != nil || s.Projects.Publisher == nil {
		t.Errorf("a writer: %v", err)
	}
	list := claudeDenyList(env, func(string) string { return "" }, t.TempDir(), "/nonexistent/cirak.json")
	if !hasPath(list, f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"]) {
		t.Errorf("the deny list lacks the publish token: %v", list)
	}
}

func TestThePublishAdapterTakesTheRemoteAndTheWorkspaceFromTheBridgesOwnRecords(t *testing.T) {
	a := &publishAdapter{reg: fakeEntries{}, allow: []string{"shyntr"}, recs: func(context.Context) ([]workspace.Record, error) {
		return []workspace.Record{{ID: "ws_gone", Status: workspace.StatusDeleted, Binding: workspace.Binding{Project: "p"}}}, nil
	}}
	_, err := a.Publish(context.Background(), mcp.PublishRequest{Principal: "chat", Project: "nope", Workspace: "main", Agent: "a1"})
	var pf *mcp.PublishFailure
	if !asFailure(err, &pf) || pf.Word != "publish_not_found" {
		t.Errorf("an unknown project: %v", err)
	}
	_, err = a.Publish(context.Background(), mcp.PublishRequest{Principal: "chat", Project: "p", Workspace: "main", Agent: "a1"}) // the only record of the project is a removed workspace
	if !asFailure(err, &pf) || pf.Word != "publish_workspace_gone" || pf.Sentence == "" {                                         // FIX-W25 place 6: it says the workspace is gone
		t.Errorf("a removed workspace: %v", err)
	}
	_, err = a.Publish(context.Background(), mcp.PublishRequest{Principal: "chat", Project: "p", Workspace: "never-made", Agent: "a1"})
	if !asFailure(err, &pf) || pf.Word != "publish_not_found" {
		t.Errorf("a workspace that never existed: %v", err)
	}
}

type fakeEntries struct{}

func (fakeEntries) Get(n string) (projects.Entry, bool) {
	if n == "p" {
		return projects.Entry{Name: "p", Remote: "shyntr/shyntr"}, true
	}
	return projects.Entry{}, false
}

func asFailure(err error, target **mcp.PublishFailure) bool {
	pf, ok := err.(*mcp.PublishFailure)
	if ok {
		*target = pf
	}
	return ok
}

func TestDoctorExpectsPublishBranchOnlyForAWriterThatTurnedPublishingOn(t *testing.T) {
	f, _, _, env := publishFixture(t)
	req, allowed := expectedTools(env, os.Geteuid(), false)
	if !req["publish_branch"] || !allowed["publish_branch"] {
		t.Error("a writer with publish.enabled: not expected")
	}
	if req, allowed := expectedTools(env, os.Geteuid(), true); req["publish_branch"] || allowed["publish_branch"] {
		t.Error("a read-only process is expected to serve publish_branch")
	}
	f.env["CIRAK_PUBLISH_ENABLED"] = "0"
	if req, allowed := expectedTools(env, os.Geteuid(), false); req["publish_branch"] || allowed["publish_branch"] {
		t.Error("publishing off: publish_branch expected")
	}
}

// D155 (FIX-2143): where a Claude harness runs with a shell as the Bridge's own user the publishing token file is in the agent's reach; publishing then refuses to turn on unless the operator says in the
// configuration that he knows it. Doctor says it in a sentence; the publisher itself refuses too.
func TestPublishingRefusesWhereAHarnessRunsAsTheBridgesOwnUserUnlessTheOperatorSaysHeKnows(t *testing.T) {
	uid := os.Geteuid()
	f, pw, rt, env := publishFixture(t)
	if err := checkPublish(env, uid, pw, rt); err != nil {
		t.Fatalf("two_user: %v", err)
	}
	f.env["CIRAK_CLAUDE_MODE"], f.env["CIRAK_CLAUDE_COMMAND"] = "single_user", "/usr/bin/claude"
	err := checkPublish(env, uid, pw, rt)
	if err == nil || !strings.Contains(err.Error(), "Bridge's own user") || !strings.Contains(err.Error(), "`main`") {
		t.Fatalf("single_user without the statement: %v", err)
	}
	var out strings.Builder
	rep := &report{out: &out}
	checkPublishHost(rep, env)
	if rep.refused != 1 || !strings.Contains(out.String(), "publish.accept_same_user") {
		t.Errorf("doctor: refused=%d %q", rep.refused, out.String())
	}
	f.env["CIRAK_PUBLISH_ACCEPT_SAME_USER"] = "1"
	if err := checkPublish(env, uid, pw, rt); err != nil {
		t.Fatalf("with the statement: %v", err)
	}
	out.Reset()
	rep = &report{out: &out}
	checkPublishHost(rep, env)
	if rep.refused != 0 || rep.warnings != 1 {
		t.Errorf("doctor with the statement: refused=%d warnings=%d %q", rep.refused, rep.warnings, out.String())
	}
	cfg := publishConfig(env, pw.cfg)
	if !cfg.SameUserHarness || !cfg.AcceptSameUser || cfg.MaxObjectBytes <= 0 {
		t.Errorf("the publisher does not know: %+v", cfg)
	}
}

// FIX-2165 (review #2161 P2-1): the guard fires for every harness that may run with a shell as the Bridge's user or whose user cannot be told: an OpenCode that is configured (ADR-033 section 4),
// an unreadable Claude mode. Only a Claude in two_user mode with no OpenCode is known to be safe.
func TestThePublishingGuardCoversOpenCodeAndWhatCannotBeKnown(t *testing.T) {
	uid := os.Geteuid()
	for name, set := range map[string]map[string]string{
		"opencode url":        {"OPENCODE_URL": "http://127.0.0.1:4096"},
		"opencode username":   {"OPENCODE_SERVER_USERNAME": "u"},
		"opencode password":   {"OPENCODE_SERVER_PASSWORD_FILE": "/etc/x"},
		"opencode agents":     {"CIRAK_OPENCODE_AGENTS": "build"},
		"claude mode unknown": {"CIRAK_CLAUDE_MODE": "something_else"},
	} {
		t.Run(name, func(t *testing.T) {
			f, pw, rt, env := publishFixture(t)
			if sameUserHarness(env) {
				t.Fatal("the fixture already has a harness")
			}
			for k, v := range set {
				f.env[k] = v
			}
			if err := checkPublish(env, uid, pw, rt); err == nil || !strings.Contains(err.Error(), "Bridge's own user") {
				t.Fatalf("not refused: %v", err)
			}
			f.env["CIRAK_PUBLISH_ACCEPT_SAME_USER"] = "1"
			if err := checkPublish(env, uid, pw, rt); err != nil {
				t.Fatalf("with the statement: %v", err)
			}
		})
	}
	f, pw, rt, env := publishFixture(t)
	f.env["CIRAK_CLAUDE_MODE"] = "two_user"
	if err := checkPublish(env, uid, pw, rt); err != nil {
		t.Fatalf("two_user and no OpenCode is known to be safe: %v", err)
	}
}

// PUB-2: publish.max_open_pull_requests is 1 to 100 (one page of GitHub's list); another value does not start, and the default reaches the publisher.
func TestTheOpenPullRequestBoundIsOneToAHundredAndReachesThePublisher(t *testing.T) {
	uid := os.Geteuid()
	f, pw, rt, env := publishFixture(t)
	for _, v := range []string{"0", "101", "-1", "x", "10.5"} {
		f.env["CIRAK_PUBLISH_MAX_OPEN_PULL_REQUESTS"] = v
		if err := checkPublish(env, uid, pw, rt); err == nil || !strings.Contains(err.Error(), "max_open_pull_requests") {
			t.Errorf("%q: %v", v, err)
		}
	}
	for v, want := range map[string]int{"": publish.DefaultMaxOpenPRs, "1": 1, "100": 100} {
		f.env["CIRAK_PUBLISH_MAX_OPEN_PULL_REQUESTS"] = v
		if err := checkPublish(env, uid, pw, rt); err != nil {
			t.Errorf("%q refused: %v", v, err)
		}
		if got := publishConfig(env, pw.cfg).MaxOpenPRs; got != want {
			t.Errorf("%q: the publisher gets %d", v, got)
		}
	}
}

// FIX-W25 place 1 (D158): publishing is switched on from the console alone. No token file yet, an empty one or one just removed never stops the Bridge from starting; the helper and a file that is
// there but unsafe still do, and the message names the key the person set.
func TestNoTokenFileYetNeverStopsTheBridgeFromStarting(t *testing.T) {
	uid := os.Geteuid()
	f, pw, rt, env := publishFixture(t)
	cred := f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"]
	if err := os.Remove(cred); err != nil {
		t.Fatal(err)
	}
	if err := checkPublish(env, uid, pw, rt); err != nil {
		t.Errorf("no token file: the start is refused: %v", err)
	}
	if err := os.WriteFile(cred, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkPublish(env, uid, pw, rt); err != nil {
		t.Errorf("an empty token file: the start is refused: %v", err)
	}
	if err := os.Remove(cred); err != nil {
		t.Fatal(err)
	}
	h := f.env["CIRAK_PUBLISH_CREDENTIAL_HELPER"]
	if err := os.Remove(h); err != nil {
		t.Fatal(err)
	}
	if err := checkPublish(env, uid, pw, rt); err == nil || !strings.Contains(err.Error(), "publish.credential_helper") {
		t.Errorf("no helper must still refuse, naming publish.credential_helper: %v", err)
	}
}

// The doctor says what is missing, with the right key's name, and a file the Bridge will not use is a warning with the way out.
func TestTheDoctorSaysWhatIsMissingOfTheTokenFile(t *testing.T) {
	f, _, _, env := publishFixture(t)
	f.env[projects.EnvRegistryDir] = t.TempDir()
	cred := f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"]
	run := func() string {
		var buf strings.Builder
		checkPublishState(&report{out: &buf}, env, time.Now())
		return buf.String()
	}
	if err := os.Remove(cred); err != nil {
		t.Fatal(err)
	}
	if out := run(); !strings.Contains(out, "no token is set") {
		t.Errorf("no file: %q", out)
	}
	if err := os.WriteFile(cred, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out := run(); !strings.Contains(out, "no token is set") {
		t.Errorf("an empty file is not a token: %q", out)
	}
	if err := os.WriteFile(cred, []byte("github_pat_"+strings.Repeat("A", 30)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cred, 0o644); err != nil {
		t.Fatal(err)
	}
	if out := run(); !strings.Contains(out, "publish.credential_file") || !strings.Contains(out, "will not use") {
		t.Errorf("a file others can read: %q", out)
	}
}

// FIX-2203 (P2-1 of #2204): a token file that is there but unsafe (an empty 0644 file made by `touch` above all) never stops the whole Bridge from starting; only the HELPER, the operator's own executable, does.
func TestAnUnsafeTokenFileNeverStopsTheBridgeFromStarting(t *testing.T) {
	uid := os.Geteuid()
	f, pw, rt, env := publishFixture(t)
	cred := f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"]
	other := filepath.Join(filepath.Dir(cred), "other")
	if err := os.WriteFile(other, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, make := range map[string]func() error{
		"empty 0644":      func() error { return os.WriteFile(cred, nil, 0o644) },
		"empty 0666":      func() error { _ = os.WriteFile(cred, nil, 0o600); return os.Chmod(cred, 0o666) },
		"empty 0000":      func() error { _ = os.WriteFile(cred, nil, 0o600); return os.Chmod(cred, 0) },
		"a token 0644":    func() error { return os.WriteFile(cred, []byte("github_pat_"+strings.Repeat("A", 30)+"\n"), 0o644) },
		"a symlink":       func() error { return os.Symlink(other, cred) },
		"a dangling link": func() error { return os.Symlink(filepath.Join(filepath.Dir(cred), "nowhere"), cred) },
		"a directory":     func() error { return os.Mkdir(cred, 0o700) },
		"a FIFO":          func() error { return syscall.Mkfifo(cred, 0o600) },
		"two links":       func() error { _ = os.WriteFile(cred, []byte("x"), 0o600); return os.Link(cred, cred+".2") },
	} {
		_ = os.RemoveAll(cred)
		_ = os.Remove(cred + ".2")
		if err := make(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := checkPublish(env, uid, pw, rt); err != nil {
			t.Errorf("%s: the Bridge does not start: %v", name, err)
		}
	}
	_ = os.RemoveAll(cred)
	_ = os.Remove(cred + ".2")
	if err := os.WriteFile(cred, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(f.env["CIRAK_PUBLISH_CREDENTIAL_HELPER"], 0o777); err != nil {
		t.Fatal(err)
	}
	if err := checkPublish(env, uid, pw, rt); err == nil || !strings.Contains(err.Error(), "publish.credential_helper") {
		t.Errorf("a helper others can write must still refuse: %v", err)
	}
}

// the doctor says why for each of them, with the key's name
func TestTheDoctorSaysWhyAPresentTokenFileIsNotUsed(t *testing.T) {
	f, _, _, env := publishFixture(t)
	f.env[projects.EnvRegistryDir] = t.TempDir()
	cred := f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"]
	for name, make := range map[string]func() error{
		"empty 0644": func() error { return os.WriteFile(cred, nil, 0o644) },
		"a link":     func() error { return os.Symlink("/nonexistent", cred) },
		"directory":  func() error { return os.Mkdir(cred, 0o700) },
	} {
		_ = os.RemoveAll(cred)
		if err := make(); err != nil {
			t.Fatal(err)
		}
		var buf strings.Builder
		checkPublishState(&report{out: &buf}, env, time.Now())
		if out := buf.String(); !strings.Contains(out, "publish.credential_file") || !strings.Contains(out, "will not use") {
			t.Errorf("%s: %q", name, out)
		}
	}
}

// P3-6 of #2204: with no file yet, a directory the form cannot write in is told by the doctor
func TestTheDoctorSaysWhenTheTokenFilesDirectoryIsNotUsable(t *testing.T) {
	f, _, _, env := publishFixture(t)
	f.env[projects.EnvRegistryDir] = t.TempDir()
	d := filepath.Join(t.TempDir(), "open")
	if err := os.Mkdir(d, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(d, 0o777); err != nil {
		t.Fatal(err)
	}
	f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"] = filepath.Join(d, "tok")
	var buf strings.Builder
	checkPublishState(&report{out: &buf}, env, time.Now())
	if out := buf.String(); !strings.Contains(out, "directory of the token file") || !strings.Contains(out, "publish.credential_file") {
		t.Errorf("%q", out)
	}
}

// D168 (task #2339): the tool's list of branch types and the publisher's are one list, in one order, and the Bridge's publishers' words are all in the tool's description.
func TestTheToolsBranchTypesAndThePublishersAreOneList(t *testing.T) {
	if strings.Join(mcp.PublishTypes, ",") != strings.Join(publish.BranchTypes, ",") {
		t.Errorf("the tool %v, the publisher %v", mcp.PublishTypes, publish.BranchTypes)
	}
	for _, ty := range publish.BranchTypes {
		if !publish.ValidType(ty) || publish.NewBranchName(ty, "main", "a1", true) != ty+"/cirak-main" {
			t.Errorf("%s", ty)
		}
	}
}

func TestThePublishersRequestCarriesEverythingChatGaveAndTheBridgesOwnIds(t *testing.T) {
	q := mcp.PublishRequest{Principal: "chat", Project: "p", Workspace: "main", Agent: "a2", Type: "docs", Key: "key-01234567", PR: &mcp.PublishPR{Title: "T", Body: "B", Draft: true}}
	got := publishRequestOf(q, projects.Remote{Org: "org", Repo: "repo"}, "ws_x")
	if got.Principal != "chat" || got.Project != "p" || got.Workspace != "main" || got.WorkspaceID != "ws_x" || got.Agent != "a2" || got.Type != "docs" || got.Key != "key-01234567" ||
		got.Remote != (projects.Remote{Org: "org", Repo: "repo"}) || got.PR == nil || got.PR.Title != "T" || got.PR.Body != "B" || !got.PR.Draft {
		t.Errorf("%+v", got)
	}
	if publishRequestOf(mcp.PublishRequest{}, projects.Remote{}, "").PR != nil {
		t.Error("a pull request out of nothing")
	}
}
