package main

import (
	"context"
	"os"
	"testing"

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
