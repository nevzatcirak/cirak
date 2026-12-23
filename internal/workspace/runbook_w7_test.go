package workspace

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The template example of the W7 live-check runbook (docs/runbooks/ADR-038-W7-live-check.md, task #1451) loads with the real loader. The rest of
// that page is pinned by cmd/cirak/runbook_w7_test.go, which may not import this package (TestOnlyTheStartupValidationImportsTheWorkspacePackage).

func readW7Runbook(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/runbooks/ADR-038-W7-live-check.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestW7RunbookTemplateLoadsWithTheRealLoader(t *testing.T) {
	rb := readW7Runbook(t)
	blocks := regexp.MustCompile("(?s)```json templates\n(.*?)```").FindAllStringSubmatch(rb, -1)
	if len(blocks) != 1 {
		t.Fatalf("want exactly one templates example, found %d", len(blocks))
	}
	ts, err := ParseTemplates([]byte(blocks[0][1]))
	if err != nil {
		t.Fatalf("the templates example does not load: %v", err)
	}
	if ts.FormatVersion() != 2 {
		t.Errorf("the templates example is format %d, want 2", ts.FormatVersion())
	}
	for _, name := range []string{"w7-claude", "w7-opencode"} {
		if _, ok := ts.Lookup(name); !ok {
			t.Errorf("the templates example has no template %q", name)
		}
	}
	// the example's image placeholder is the only thing the operator replaces: it must be the all-zero digest, never a real-looking one
	if !strings.Contains(blocks[0][1], "@sha256:0000000000000000000000000000000000000000000000000000000000000000") {
		t.Error("the templates example does not use the all-zero digest placeholder")
	}
}

// W7-NO-RESTART (#1645): a user service gets its supplementary groups from the user manager that starts it, so a restart of the unit alone never brings
// `cirak-wsx` or `cirak-ws-sock` into the Bridge. The runbook must say so, give the ordered stop/restart-the-manager/start step, and record the access-list
// alternative as a design question with what the code checks against it.
func TestW7RunbookNewGroupsNeedTheManagerRestartAndSaySo(t *testing.T) {
	rb := readW7Runbook(t)
	for _, want := range []string{
		"### 1.2a New groups reach the Bridge only with a restart of its user manager",
		"restart of `$UNIT` alone does not",
		"user@$(id -u cirak).service",
		"Groups:",
		"stop the workers first",
		"DQ-6",
		"access list",
		"`PinDirs`",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the W7 runbook lacks %q", want)
		}
	}
	if strings.Contains(rb, "only after a restart of\n`$UNIT`") || strings.Contains(rb, "next restart of `$UNIT` (nothing here needs them in the running Bridge)") {
		t.Error("the runbook still says a restart of $UNIT brings the new groups")
	}
}
