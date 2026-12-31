package main

import (
	"context"
	"os"
	"testing"

	"github.com/nevzatcirak/cirak/internal/mcp"
	"github.com/nevzatcirak/cirak/internal/projects"
	"github.com/nevzatcirak/cirak/internal/publish"
)

// PUB-3 part 2: can_publish in the answer of create_session{project}.

func TestTheProjectWorkspaceViewTellsCanPublishFromTheHookAndNeverWithoutOne(t *testing.T) {
	x := newBindFx(t, "go-worker", 4)
	w := createWorkspaces{x.e}
	if _, _, v, err := w.ProjectWorkDir(context.Background(), bindClone+"/api", ""); err != nil || v.CanPublish {
		t.Fatalf("without a hook: %+v %v", v, err)
	}
	var asked []string
	x.e.publishReady = func(_ context.Context, project string) bool { asked = append(asked, project); return true }
	if _, _, v, err := w.ProjectWorkDir(context.Background(), bindClone+"/api", ""); err != nil || !v.CanPublish || len(asked) != 1 || asked[0] != "api" {
		t.Fatalf("with a hook: %+v %v %v", v, err, asked)
	}
	x.e.publishReady = func(context.Context, string) bool { return false }
	if _, _, v, _ := w.ProjectWorkDir(context.Background(), bindClone+"/api", ""); v.CanPublish {
		t.Error("a hook that says no was ignored")
	}
}

// The hook the Bridge installs is the publisher's own Ready: the key, both switches, the guard, the public yes and the credential decide, and only for a project the registry knows.
func TestTheInstalledReadinessFollowsTheSwitchesTheGuardAndTheCredential(t *testing.T) {
	f, pw, _, env := publishFixture(t)
	cfg := publishConfig(env, pw.cfg)
	sw, ok := cfg.Switches.(*publish.Switches)
	if !ok {
		t.Fatalf("%T", cfg.Switches)
	}
	pub := publish.New(func() publish.Config { return cfg }, nil, nil, nil)
	a := &publishAdapter{pub: pub, reg: fakeEntries{}, allow: []string{"shyntr"}}
	ready := func(p string) bool { return a.Ready(context.Background(), p) }
	if ready("p") {
		t.Error("ready with both switches off")
	}
	if err := sw.SetOperator(true, publish.Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	if ready("p") {
		t.Error("ready with the project's switch off")
	}
	if err := sw.SetProject("p", true, false, "op"); err != nil {
		t.Fatal(err)
	}
	if ready("p") {
		t.Error("ready for a repository the Bridge cannot tell is private, without the project's own yes")
	}
	if err := sw.SetProject("p", true, true, "op"); err != nil {
		t.Fatal(err)
	}
	if !ready("p") {
		t.Fatal("not ready with everything on")
	}
	if ready("nope") {
		t.Error("ready for a project the registry does not know")
	}
	cfg.SameUserHarness = true
	if ready("p") {
		t.Error("ready where the guard refuses")
	}
	cfg.SameUserHarness = false
	if err := os.Chmod(f.env["CIRAK_PUBLISH_CREDENTIAL_FILE"], 0o644); err != nil {
		t.Fatal(err)
	}
	if ready("p") {
		t.Error("ready with a credential file the Bridge refuses")
	}
	_ = projects.Remote{}
}

// PUBLISH-WHY-EARLY (task #2775): the hook the Bridge installs says every word that stops publishing, with the publisher's own sentence and the console's page, and the workspace view carries them.
func TestTheInstalledWhysSayEveryWordWithItsSentenceAndPage(t *testing.T) {
	fx, pw, _, env := publishFixture(t)
	cfg := publishConfig(env, pw.cfg)
	sw := cfg.Switches.(*publish.Switches)
	pub := publish.New(func() publish.Config { return cfg }, nil, nil, nil)
	a := &publishAdapter{pub: pub, reg: fakeEntries{}, allow: []string{"shyntr"}}
	words := func(project string, cacheOnly bool) (map[string]mcp.PublishReason, []string, bool, bool) {
		rs, unsure, ok := a.PublishWhys(context.Background(), project, cacheOnly)
		m, order := map[string]mcp.PublishReason{}, []string{}
		for _, r := range rs {
			m[r.Word] = r
			order = append(order, r.Word)
		}
		return m, order, unsure, ok
	}
	m, order, _, ok := words("p", false)
	if !ok || len(order) < 2 || order[0] == "" {
		t.Fatalf("both switches off: %v %v", order, ok)
	}
	for _, w := range []string{"publish_off", "publish_project_off"} {
		r, has := m[w]
		if !has || r.Sentence != (&publish.Error{Word: w}).Sentence() {
			t.Errorf("%s: %+v (the sentence is the publisher's own)", w, r)
		}
	}
	if m["publish_off"].Page != "/settings/publishing" || m["publish_project_off"].Page != "/projects/p" {
		t.Errorf("pages: %q %q", m["publish_off"].Page, m["publish_project_off"].Page)
	}
	if err := os.Remove(fx.env["CIRAK_PUBLISH_CREDENTIAL_FILE"]); err != nil {
		t.Fatal(err)
	}
	if m, _, _, _ := words("p", false); m["publish_no_credential"].Page != "/settings/publishing" || m["publish_no_credential"].Sentence == "" {
		t.Errorf("no key: %+v", m["publish_no_credential"])
	}
	if err := sw.SetOperator(true, publish.Statement{}, "op"); err != nil {
		t.Fatal(err)
	}
	_, order, _, _ = words("p", false)
	for _, w := range order {
		if w == "publish_off" {
			t.Errorf("Cirak's switch is on, still said: %v", order)
		}
	}
	if _, _, _, ok := words("nope", false); ok {
		t.Error("a project the registry does not know has reasons")
	}
}

func TestTheProjectWorkspaceViewCarriesTheReasonsAndNoLongerSaysNoGithubLogin(t *testing.T) {
	x := newBindFx(t, "go-worker", 4)
	w := createWorkspaces{x.e}
	x.e.publishWhys = func(_ context.Context, project string) []mcp.PublishReason {
		return []mcp.PublishReason{{Word: "publish_project_off", Sentence: "publishing is switched off for this project", Page: "/projects/" + project}}
	}
	_, _, v, err := w.ProjectWorkDir(context.Background(), bindClone+"/api", "")
	if err != nil || v.PublishWhys != mcp.EncodePublishReasons([]mcp.PublishReason{{Word: "publish_project_off", Sentence: "publishing is switched off for this project", Page: "/projects/api"}}) {
		t.Fatalf("%+v %v", v, err)
	}
	if v.Reason == "no_github_login" {
		t.Error("the word that was never true is still said")
	}
	x.e.publishWhys = nil
	if _, _, v, _ := w.ProjectWorkDir(context.Background(), bindClone+"/api", ""); v.PublishWhys != "" {
		t.Errorf("no hook: %q", v.PublishWhys)
	}
}
