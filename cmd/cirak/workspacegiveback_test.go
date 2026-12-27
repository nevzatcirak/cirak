package main

import (
	"os"
	"strings"
	"testing"
)

// FIX-2063: the runtime gives back the removals an earlier Bridge left unfinished BEFORE the ensurer exists (nothing can start a workspace until then), and the page reads the provider's count
// of stashes and its note about a removal.
func TestTheRuntimeGivesBackUnfinishedRemovalsBeforeAnythingCanStartAWorkspace(t *testing.T) {
	b, err := os.ReadFile("workspaceruntime.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	i, j := strings.Index(s, "giveBackRemovals(p, reg)"), strings.Index(s, "ens = newWorkspaceEnsurer(p, id, s.StateDir, roots)")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("giveBackRemovals is not called before the ensurer is made (%d, %d)", i, j)
	}
	if !strings.Contains(s, "stashes: rt.provider.StashCount, removal: rt.provider.RemovalNote}") && !strings.Contains(mustRead(t, "workspacepages.go"), "stashes: rt.provider.StashCount, removal: rt.provider.RemovalNote}") {
		t.Error("the pages are not given the provider's stash count and removal note")
	}
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
