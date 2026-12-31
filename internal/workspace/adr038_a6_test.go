package workspace

import (
	"os"
	"path/filepath"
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
	a6Need(t, "section 7 (script)", a6Section(t, s, "## 7."), "40 960", "**26**", "D107", "4 096", "Recommendation (DESIGN-QUESTION 2)")
	a8 := a6Section(t, s, "## 8.")
	for _, n := range []string{"TF1a", "TF1b", "TF1c", "TF1d", "TF1e", "TF1f", "TF1g", "TF1h"} {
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

// Every closed reason of the workspace package that a start or a delete can answer (the 20 of this list; the other Reason* constants are answers of other paths and show the generic
// line, section 5.2) has a sentence in section 5, so a new reason of a start or a delete cannot be added silently: add it here in the same change.
func TestADR038A6EveryClosedReasonOfAStartOrDeleteHasASentence(t *testing.T) {
	sec := a6Section(t, a6Text(t), "## 5.")
	for _, r := range []string{ReasonImage, ReasonAppsVolume, ReasonDaemonSocket, ReasonDaemonNotRootless, ReasonProfileMissing, ReasonSecretExpired, ReasonSecretMissing, ReasonProfileUntrusted,
		ReasonProfileSecrets, ReasonClaudeAuthDefault, ReasonOwnership, ReasonAppCannotRun, ReasonContainerExited, ReasonWrapperOld, ReasonProfileInvalid, ReasonQuota, ReasonBusy, ReasonStashes, ReasonExportUnverified, ReasonSessionsNotArchived} {
		found := false
		for _, line := range strings.Split(sec, "\n") { // a row of the table, not the prose around it
			if strings.HasPrefix(line, "|") && strings.Contains(line, "`"+r+"`") {
				found = true
			}
		}
		if !found {
			t.Errorf("section 5 has no table row with a sentence for the reason %q", r)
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
	// The D94 sum is every dashboard*.js but dashboard-connections.js (D107's own cap) and theme.js (not matched). The record cites it, so a change of any script makes this fail and
	// section 7 is updated: that coupling is deliberate (task #1753, #1747 P3-5). The list is read from the directory, not repeated here.
	sum := 0
	files, err := filepath.Glob("../../internal/dashboard/assets/dashboard*.js")
	if err != nil || len(files) < 7 {
		t.Fatalf("the dashboard scripts were not found: %v %v", files, err)
	}
	for _, f := range files {
		if filepath.Base(f) == "dashboard-time.js" || filepath.Base(f) == "dashboard-merge.js" || filepath.Base(f) == "dashboard-ask.js" || filepath.Base(f) == "dashboard-archived.js" || filepath.Base(f) == "dashboard-remove.js" || filepath.Base(f) == "dashboard-publish-key.js" || filepath.Base(f) == "dashboard-connections.js" || filepath.Base(f) == "dashboard-workspaces.js" || filepath.Base(f) == "dashboard-projects.js" || filepath.Base(f) == "dashboard-wsactions.js" || filepath.Base(f) == "dashboard-publish.js" || filepath.Base(f) == "dashboard-signin.js" || filepath.Base(f) == "dashboard-agents.js" || filepath.Base(f) == "dashboard-worklimits.js" { // D107's, D112's, the project form's (LIMITS-FORM) and the Publishing card's (PUB-3) and the Sign-in page's (LOGIN-L2b-page) and the form of how long agents work's (LIMITS-IN-CONSOLE) own caps, outside the sum
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		sum += len(b)
	}
	if !strings.Contains(s, "**40 934** are used, **26** are free") || sum != 40934 {
		t.Errorf("the record says 40 934 used and 26 free; the scripts hold %d bytes (update section 7)", sum)
	}
	// WS-CLEAN-2 (task #1956) built dashboard-workspaces.js for the Clear downloads button only: the record says so, and that start, stop and delete have no button yet
	if _, err := os.Stat("../../internal/dashboard/assets/dashboard-workspaces.js"); err == nil && !strings.Contains(s, "`dashboard-workspaces.js` **exists** (WS-CLEAN-2, task #1956)") {
		t.Error("dashboard-workspaces.js exists: the record must say what of it is built")
	}
	// STOP-BTN (task #2123): the Start, Stop and Stop anyway script has a cap of its own and the record says what is built
	for _, w := range []string{"`dashboard-wsactions.js`", "STOP-BTN, task #2123", "Stop anyway", "`workspace_in_use`", "`stop_anyway`", "`daemon_stopped`", "never stops a run of its own"} {
		if !strings.Contains(s, w) {
			t.Errorf("the A6 record does not say %q", w)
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

// The decisions, not only the words (#1747 focus 4, task #1753): each exact sentence below is what a mutant that flips the decision has to change.
func TestADR038A6PinsTheDecisionsNotOnlyTheWords(t *testing.T) {
	s := a6Text(t)
	a6Need(t, "section 4 (Chat)", a6Section(t, s, "## 4."),
		"- **Delete.** Irreversible, and it needs a typed confirmation that only a page shows.",
		"**Stays out of MCP, by rule",
		"- **Public ports** (A5): Chat can never make a port public")
	q := a6Section(t, s, "## 9.")
	a6Need(t, "DQ-3", q, "**Recommendation: (a).** A stop that kills an agent's work", "**Decided by D112** (the planner, under the ADR delegation; the maintainer may change it).")
	a6Need(t, "DQ-2", q, "its own 4 096-byte script, loaded only on the workspace pages and only when writes are on, as D107 did. **Decided by D112**")
	a6Need(t, "DQ-1", q, "**Still open with the maintainer; TF1e waits for it.**")
	a6Need(t, "the status", s[:strings.Index(s, "## 0.")], "**DQ-1 stays open with the maintainer**", "**D112**", "8037955439")
	a6Need(t, "section 7", a6Section(t, s, "## 7."), "**Recommendation (DESIGN-QUESTION 2): (b), decided by D112**")
	a6Need(t, "section 8", a6Section(t, s, "## 8."), "ships **with two security reviews**; without them TF1c does not ship", "**TF1a is gated by DQ-3:**", "**delete stays off until the operator turns it on** (D67 Q2)")
	a6Need(t, "section 10", a6Section(t, s, "## 10."), "delete is off until the operator turns it on", "**Residual:** a hostile or odd workspace can understate its own list")
	a6Need(t, "section 10", a6Section(t, s, "## 10."), "cannot delete unless the operator turned delete on")
	a6Need(t, "section 12", a6Section(t, s, "## 12."), "**PORTS-DESIGN (A5) is not decided here;**")
	a6Need(t, "section 3.4", s, "**the list is advisory.**", "reported by the workspace", "**a new agent verb**", "is run **by absolute path**, with `-c core.fsmonitor=false -c core.hooksPath=/dev/null`", "`--no-optional-locks`, a **closed environment**", "**The hard protection is not this list:**")
	a6Need(t, "section 3.2", s, "**A binding lives exactly as long as its workspace record:**", "a stolen console login that made a binding widens what Chat may open")
}

// LIVE-23-D (task #2122): the record says why a workspace stays up and what the Bridge does about an earlier release's container.
func TestADR038A6SaysWhyAWorkspaceStaysUp(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A6-workspace-pages-in-the-console.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"LIVE-23-D, task #2122", "`agentUntrusted`", "`idle_hold`", "`held_attached_unsure`", "`LeftoverIdleMinutes`", "HOTFIX-HOLDER (#1930)"} {
		if !strings.Contains(s, w) {
			t.Errorf("the A6 record does not say %q", w)
		}
	}
}
