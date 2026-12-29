package main

import (
	"context"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/crafts"
	"github.com/nevzatcirak/cirak/internal/mcp"
)

// D169 (task #2338): a new agent with no name is a craft of the list chosen by the title's plain words; the first agent of a workspace made now stays main. Never a taken name; every craft taken: a numbered one.
func TestANewAgentWithNoNameIsACraftOfTheList(t *testing.T) {
	r := newAgentRig(t)
	ctx := context.Background()
	titled := func(s string) context.Context { return mcp.WithAgentTitle(ctx, s) }
	agentOf := func(c context.Context, name string) string {
		t.Helper()
		_, _, got, err := r.e.workDirAgent(c, seedProject, name, "")
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		return got.agent
	}
	// the first agent of a workspace made now stays main, whatever the title says (D169 item 4: what depends on main is in ADR-022 A2)
	if got := agentOf(titled("Fix the login"), ""); got != "main" {
		t.Fatalf("the first agent is %q", got)
	}
	// a new agent: the craft of the title's first plain word that has one; its craft taken: the next craft of the title's words, else the next free one of the list
	if got := agentOf(titled("Fix the login"), ""); got != "hopper" {
		t.Errorf("the craft of the word: %q", got)
	}
	if got := agentOf(titled("fix login"), ""); got != "kindi" {
		t.Errorf("a later word of the title: %q", got)
	}
	if got := agentOf(titled("fix"), ""); got != "nightingale" {
		t.Errorf("the next free craft: %q", got)
	}
	if got := agentOf(ctx, ""); got != "cezeri" {
		t.Errorf("no title: %q", got)
	}
	// a name that is given wins over the title; a name that exists is that agent (no new one); a craft's name that is free given by Chat is made as it is
	if got := agentOf(titled("docs"), "popper"); got != "popper" {
		t.Errorf("a given name: %q", got)
	}
	if got := agentOf(titled("docs"), "popper"); got != "popper" {
		t.Errorf("an existing name: %q", got)
	}
	if got := agentOf(titled("docs"), "login-keycloak"); got != "login-keycloak" {
		t.Errorf("a name of Chat's own: %q", got)
	}
}

// Every craft taken: a numbered one, the craft of the title's word first, the numbers round the list, always within 16 characters and never a taken name.
func TestEveryCraftTakenGivesNumberedOnes(t *testing.T) {
	r := newAgentRig(t)
	ctx := mcp.WithAgentTitle(context.Background(), "something plain")
	agentOf := func(c context.Context) string {
		t.Helper()
		_, _, got, err := r.e.workDirAgent(c, seedProject, "", "")
		if err != nil {
			t.Fatal(err)
		}
		return got.agent
	}
	if got := agentOf(ctx); got != "main" {
		t.Fatalf("the first agent is %q", got)
	}
	for i := 0; i < len(crafts.List); i++ { // the twelve crafts
		if got := agentOf(ctx); crafts.Gloss(got) == "" || strings.Contains(got, "-") {
			t.Fatalf("craft %d is %q", i, got)
		}
	}
	tests := mcp.WithAgentTitle(context.Background(), "tests")
	seen := map[string]bool{}
	for i, want := range []string{"popper-2", "nightingale-2", "cezeri-2"} {
		got := agentOf(tests)
		if got != want || seen[got] || len(got) > 16 {
			t.Errorf("number %d: %q, want %q", i, got, want)
		}
		seen[got] = true
	}
}
