package console

import (
	"strings"
	"testing"
)

// ADR-038 A6 TF1c: the amendment is part of the same PR. These tests keep the words that make the two workspace templates bounded.

func TestADR031AmendmentNamesTheWorkspaceTemplatesAndTheirOwnSocket(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-031-remote-operator-console.md")
	i := strings.Index(adr, "**Amendment (ADR-038 A6 TF1c, task #1813).**")
	if i < 0 {
		t.Fatal("ADR-031 lacks the TF1c amendment")
	}
	am := adr[i:]
	if j := strings.Index(am, "\n\n"); j >= 0 {
		am = am[:j]
	}
	for _, want := range []string{"**two more** `POST` templates", "`/workspaces/{id}/start`", "`/workspaces/{id}/stop`", "`console.workspaces_socket`", "a **sixth** `0700` Unix socket",
		"exactly `{}`", "closed shape", "does not exist", "no create, no delete and no wake", "rebuilt from its closed fields", "workspace_start", "workspace_stop", "never a path",
		"must not log bodies", "ADR-040 3.1", "deny list", "`TestOnlyElevenPostTemplatesExist`", "independent security reviews"} {
		if !strings.Contains(am, want) {
			t.Errorf("the amendment lacks %q", want)
		}
	}
}

func TestConsoleDocsRecordTheWorkspacesSocket(t *testing.T) {
	cons := readDoc(t, "docs/internal/CONSOLE.md")
	for _, want := range []string{"| `console.workspaces_socket` | `CIRAK_CONSOLE_WORKSPACES_SOCKET` |", "`POST` templates `/workspaces/{id}/start` and `/workspaces/{id}/stop`", "needs `workspace.provider docker`",
		"**Refused when the OpenCode server runs as the same user as the Bridge", "never the same path as another socket", "no create, no delete"} {
		if !strings.Contains(cons, want) {
			t.Errorf("CONSOLE.md lacks %q", want)
		}
	}
}

func TestA6RecordsWhatTF1cBuilt(t *testing.T) {
	a6 := readDoc(t, "docs/adr/ADR-038-A6-workspace-pages-in-the-console.md")
	i := strings.Index(a6, "## As built: TF1c, start and stop (task #1813)")
	if i < 0 {
		t.Fatal("A6 lacks the TF1c as-built section")
	}
	for _, want := range []string{"`console.workspaces_socket`", "`Manager.StartNow`", "`Manager.StopNow`", "`workspace_busy`", "TF1c-DQ-1", "TF1c-DQ-2", "No script", "TF1d",
		"The two security reviews", "no `Deleter`", "context of its own"} {
		if !strings.Contains(a6[i:], want) {
			t.Errorf("A6 as-built lacks %q", want)
		}
	}
}
