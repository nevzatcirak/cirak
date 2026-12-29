package console

import (
	"strings"
	"testing"
)

// ADR-038 A2 HP1: the amendment is part of the same PR. These tests keep the words that make the two profile templates bounded.

func TestADR031AmendmentNamesTheProfileTemplatesAndTheirOwnSocket(t *testing.T) {
	adr := readDoc(t, "docs/adr/ADR-031-remote-operator-console.md")
	i := strings.Index(adr, "**Amendment (ADR-038 A2 HP1, task #1472).**")
	if i < 0 {
		t.Fatal("ADR-031 lacks the HP1 amendment")
	}
	am := adr[i:]
	if j := strings.Index(am, "\n\n"); j >= 0 {
		am = am[:j]
	}
	for _, want := range []string{"**two more** `POST` templates", "`/profiles/{name}`", "`/profiles/{name}/secrets/{secret}`", "`console.profiles_socket`", "never carry them", "does not exist",
		"**re-encoded by the gate**", "is in no gate record", "rebuilt from its closed fields", "`GET /profiles`", "no script", "must not log bodies", "ADR-040 3.1", "DESIGN-QUESTION 5"} {
		if !strings.Contains(am, want) {
			t.Errorf("the amendment lacks %q", want)
		}
	}
}

func TestDocsRecordTheProfileSocketAndTheSumCapException(t *testing.T) {
	cons := readDoc(t, "docs/internal/CONSOLE.md")
	for _, want := range []string{"| `console.profiles_socket` | `CIRAK_CONSOLE_PROFILES_SOCKET` |", "write-only", "must not log request bodies", "none of the other four sockets", "No request-body logging anywhere in front of the gate", "`$request_body`", "decline the browser"} {
		if !strings.Contains(cons, want) {
			t.Errorf("CONSOLE.md lacks %q", want)
		}
	}
	a2 := readDoc(t, "docs/adr/ADR-038-A2-container-primary-and-harness-profiles.md")
	i := strings.Index(a2, "## 10. As built: HP1 (task #1472)")
	if i < 0 {
		t.Fatal("A2 lacks the HP1 as-built section")
	}
	for _, want := range []string{"No function of the package reads a secret file", "Nothing is rendered into a workspace", "The 32 KiB sum of the page scripts", "DESIGN-QUESTION 5 of the first draft was answered by D92 item 5", "needs its own security review", "PR #1466", "claudeDenyList", "workersUIDGate", "A requirement of HP2"} {
		if !strings.Contains(a2[i:], want) {
			t.Errorf("A2 as-built lacks %q", want)
		}
	}
	if !strings.Contains(readDoc(t, "docs/adr/ADR-023-dashboard.md"), "No profile script, and the 32 KiB sum (ADR-038 A2 HP1, task #1472)") {
		t.Error("ADR-023 does not record the decision")
	}
}

// Task #1529, D94: the docs record the raised sum, the forms and the version-0 create, and keep the record of the read-only first build.
func TestDocsRecordD94AndTheProfileForms(t *testing.T) {
	if adr := readDoc(t, "docs/adr/ADR-023-dashboard.md"); !strings.Contains(adr, "**D94 (maintainer, 2026-12-22): the sum is 40 KiB; the profile forms ship (task #1529).**") || !strings.Contains(adr, "40 960 bytes") {
		t.Error("ADR-023 does not record D94")
	}
	if adr := readDoc(t, "docs/adr/ADR-031-remote-operator-console.md"); !strings.Contains(adr, "**Amendment (task #1529, D94).**") || !strings.Contains(adr, "**No template, route or socket is added:**") || !strings.Contains(adr, "`\"version\":0`") {
		t.Error("ADR-031 does not record the forms")
	}
	a2 := readDoc(t, "docs/adr/ADR-038-A2-container-primary-and-harness-profiles.md")
	for _, want := range []string{"task #1529 ships the forms", "**Answered by D94 (2026-12-22):**"} {
		if !strings.Contains(a2, want) {
			t.Errorf("A2 lacks %q", want)
		}
	}
	if c := readDoc(t, "docs/CONTRACTS.md"); !strings.Contains(c, "most 40 KiB (D94") || !strings.Contains(c, "`dashboard-profiles.js` (task #1529)") {
		t.Error("CONTRACTS does not record D94")
	}
}
