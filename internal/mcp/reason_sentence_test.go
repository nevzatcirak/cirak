package mcp

import (
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/reasontext"
)

// LIVE-1 (task #2120, rc.23 live test): create_session answered only "workspace_host_full: the workspace could not be made or started", which says neither why nor what to do. Every
// closed word a person can act on is told in its plain sentence; the word stays first, so a caller that matches on it still can.
func TestAWorkspaceRefusalIsToldInItsPlainSentence(t *testing.T) {
	for word, wants := range map[string][]string{
		"workspace_host_full":   {"memory", "workspace.host_memory_mib", "stop a workspace", "lower a project's memory limit"},
		"workspace_disk_full":   {"disk", "workspace.host_disk_gib", "delete a workspace", "lower a project's disk limit"},
		"workspace_quota":       {"max_workspaces", "free space", "delete a workspace"},
		"workspace_storage":     {"free space", "delete a workspace", "the Bridge's log"},
		"workspace_unavailable": {"container daemon", "Try again", "cirak doctor"},
		"root_replaced":         {"cloned again", "Delete the workspace"},
	} {
		got := strings.TrimPrefix(workspaceRefusal(&WorkspaceError{Reason: word}).Error(), "FORBIDDEN: ")
		if !strings.HasPrefix(got, word+": ") || strings.Contains(got, "could not be made or started") {
			t.Errorf("%s: %q", word, got)
			continue
		}
		for _, w := range wants {
			if !strings.Contains(got, w) {
				t.Errorf("%s lacks %q: %q", word, w, got)
			}
		}
	}
	// a word with no sentence keeps the old words; no word is an upstream failure without one
	if got := workspaceRefusal(&WorkspaceError{Reason: "some_new_word"}).Error(); !strings.Contains(got, "some_new_word: the workspace could not be made or started") {
		t.Errorf("a word without a sentence: %q", got)
	}
}

// The numbers a refusal carries are told: how much is in use, this workspace's, the bound and the running workspaces.
func TestAHostFullRefusalOfCreateSessionSaysTheNumbers(t *testing.T) {
	got := workspaceRefusal(&WorkspaceError{Reason: "workspace_host_full", Detail: &reasontext.Detail{Used: 4096, Own: 1536, Bound: 5000, Names: []string{"cirak/main", "cirak/b"}}}).Error()
	for _, w := range []string{"come to 4096 MiB", "needs 1536 MiB", "bound of 5000 MiB", "Running now: cirak/b, cirak/main"} {
		if !strings.Contains(got, w) {
			t.Errorf("lacks %q: %s", w, got)
		}
	}
}
