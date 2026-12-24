package workspace

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-038 A6 (task #1736): a docs-only PROPOSED amendment on workspace pages in the console (TF1). The record is text, so this test pins its shape and its honesty: the sections,
// the five things the task names, at most three DESIGN-QUESTIONs each with a recommendation, the slices with a "does not ship" column, UNVERIFIED labels, that no closed reason of
// the provider lacks its sentence, that every identifier it cites exists, and the pointer from A2.

const a6Rel = "docs/adr/ADR-038-A6-workspace-pages-in-the-console.md"

func a6Text(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../" + a6Rel)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func a6Section(t *testing.T, s, heading string) string {
	t.Helper()
	i := strings.Index(s, "\n"+heading)
	if i < 0 {
		t.Fatalf("no section %q", heading)
	}
	rest := s[i+1:]
	if j := strings.Index(rest[3:], "\n## "); j >= 0 {
		rest = rest[:j+3]
	}
	return rest
}

func a6Need(t *testing.T, where, s string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(s, w) {
			t.Errorf("%s lacks %q", where, w)
		}
	}
}

func TestADR038A6HasItsSectionsInOrderAndIsProposed(t *testing.T) {
	s := a6Text(t)
	if !strings.HasPrefix(s, "# ADR-038 Amendment A6: workspace pages in the console (TF1)") {
		t.Error("the title is not the amendment's")
	}
	head := s[:strings.Index(s, "## 0.")]
	a6Need(t, "the status", head, "**PROPOSED**", "task #1736", "**Docs only:**", "PORTS-DESIGN", "UNVERIFIED")
	last := -1
	for _, h := range []string{"## 0. Summary", "## 1. What exists", "## 2. List and page of a workspace", "## 3. Actions", "## 4. Chat", "## 5. First use and a missing part", "## 6. Console rules this design keeps",
		"## 7. Script size", "## 8. Slices", "## 9. DESIGN-QUESTIONs", "## 10. Threat rows", "## 11. Facts and their sources", "## 12. Consequences and limitations"} {
		i := strings.Index(s, "\n"+h)
		if i < 0 {
			t.Fatalf("no section %q", h)
		}
		if i < last {
			t.Errorf("section %q is out of order", h)
		}
		last = i
	}
}

func TestADR038A6AnswersTheFiveThingsTheTaskNames(t *testing.T) {
	s := a6Text(t)
	a6Need(t, "section 2 (list and page)", a6Section(t, s, "## 2."), "repository", "State", "Template", "Last use", "Disk", "Sessions", "Open ports", "VS Code", "Stale", "**Redaction.**", "No script is needed")
	a3 := a6Section(t, s, "## 3.")
	a6Need(t, "section 3 (actions)", a3, "Start", "Stop", "Create", "Wake", "Delete", "Wired in the running Bridge today?", "Typed confirmation", "not pushed", "uncommitted files", "stashes", "`unknown` blocks")
	a6Need(t, "section 4 (chat)", a6Section(t, s, "## 4."), "`create_session`", "Stays out of MCP", "Delete.", "Public ports", "Secrets")
	a6Need(t, "section 5 (first use)", a6Section(t, s, "## 5."), "No workspace yet.", "workspace_image", "apps_volume", "profile_missing", "secret_expired", "workspace_quota")
	a6Need(t, "section 7 (script)", a6Section(t, s, "## 7."), "40 960", "649", "D107", "4 096", "Recommendation (DESIGN-QUESTION 2)")
	a8 := a6Section(t, s, "## 8.")
	for _, n := range []string{"TF1a", "TF1b", "TF1c", "TF1d", "TF1e", "TF1f", "TF1g"} {
		a6Need(t, "section 8 (slices)", a8, "**"+n+"**")
	}
	a6Need(t, "section 8 (slices)", a8, "Does not ship", "parallel")
}

func TestADR038A6DesignQuestionsAreAtMostThreeAndEachHasARecommendation(t *testing.T) {
	q := a6Section(t, a6Text(t), "## 9.")
	items := regexp.MustCompile(`(?m)^[0-9]+\. \*\*`).FindAllStringIndex(q, -1)
	if len(items) == 0 || len(items) > 3 {
		t.Fatalf("%d DESIGN-QUESTIONs, want 1 to 3", len(items))
	}
	for i, ix := range items {
		end := len(q)
		if i+1 < len(items) {
			end = items[i+1][0]
		}
		if !strings.Contains(q[ix[0]:end], "**Recommendation") {
			t.Errorf("DESIGN-QUESTION %d has no recommendation", i+1)
		}
	}
}

// Every closed reason of the workspace package that a start or a delete can answer has a sentence in section 5 (or is named as out of its scope), so a new reason cannot be added silently.
func TestADR038A6EveryClosedReasonOfAStartOrDeleteHasASentence(t *testing.T) {
	sec := a6Section(t, a6Text(t), "## 5.")
	for _, r := range []string{ReasonImage, ReasonAppsVolume, ReasonDaemonSocket, ReasonDaemonNotRootless, ReasonProfileMissing, ReasonSecretExpired, ReasonSecretMissing, ReasonProfileUntrusted,
		ReasonProfileSecrets, ReasonClaudeAuthDefault, ReasonQuota, ReasonBusy, ReasonStashes, ReasonExportUnverified, ReasonSessionsNotArchived} {
		if !strings.Contains(sec, "`"+r+"`") {
			t.Errorf("section 5 has no sentence for the reason %q", r)
		}
	}
}

// The identifiers the record cites exist, so it does not describe code that is not there.
func TestADR038A6CitedIdentifiersExist(t *testing.T) {
	s := a6Text(t)
	read := func(p string) string {
		b, err := os.ReadFile("../../" + p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for file, ids := range map[string][]string{
		"internal/workspace/registry.go":       {"ProfileVersion", "ProfileFiles", "UpdatedAt"},
		"internal/workspace/wslife/manager.go": {"func (m *Manager) Wake", "func (m *Manager) Candidates"},
		"internal/workspace/wslife/delete.go":  {"func (m *Manager) Delete", "Deleter"},
		"internal/mcp/create.go":               {"WorkspaceSessions", "WorkDir"},
		"internal/lifecycle/config.go":         {"Template string", "WorkspaceStartPerHour"},
		"internal/workspace/docker/delete.go":  {"ReasonStashes"},
		"cmd/cirak/workspacelife.go":           {"no Source, no Sessions and no Deleter"},
	} {
		src := read(file)
		for _, id := range ids {
			if !strings.Contains(src, id) {
				t.Errorf("%s no longer has %q, which the record cites", file, id)
			}
		}
	}
	// the numbers of section 7 are the real ones: a change of the scripts makes this fail and the record is updated.
	sum := 0
	for _, f := range []string{"dashboard.js", "dashboard-list.js", "dashboard-detail.js", "dashboard-audit.js", "dashboard-extensions.js", "dashboard-transcript.js", "dashboard-profiles.js"} {
		sum += len(read("internal/dashboard/assets/" + f))
	}
	if !strings.Contains(s, "**40 311** are used, **649** are free") || sum != 40311 {
		t.Errorf("the record says 40 311 used and 649 free; the scripts hold %d bytes (update section 7)", sum)
	}
	for _, f := range []string{"dashboard-workspaces.js"} {
		if _, err := os.Stat("../../internal/dashboard/assets/" + f); err == nil {
			t.Errorf("%s exists: the record is a proposal and must say it is built", f)
		}
	}
}

func TestADR038A6IsPointedToFromA2AndKeepsTheNotRunHonesty(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A2-container-primary-and-harness-profiles.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "ADR-038-A6-workspace-pages-in-the-console.md") {
		t.Error("A2 does not point to A6 (the TF1 rows)")
	}
	s := a6Text(t)
	if strings.Count(s, "UNVERIFIED") < 5 {
		t.Error("the record says what was not run in fewer than five places")
	}
	a6Need(t, "the record", s, "Nothing was run", "Docs only")
	for _, bad := range []string{"we ran ", "verified live", "was shown live"} {
		if strings.Contains(strings.ToLower(s), bad) {
			t.Errorf("the record claims a run it did not make: %q", bad)
		}
	}
}
