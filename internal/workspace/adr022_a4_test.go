package workspace

import (
	"os"
	"strings"
	"testing"
)

// MERGE-FROM-CHAT (task #2340, D167): the record names the decision, the three states of the switch, every rule with what happens when it cannot be checked, the injection residual, the two levels with
// the recommendation, the token permissions beyond today's, the slices and the questions, and claims nothing it does not build.
func TestADR022A4SaysWhenChatMayMergeAndBuildsNothing(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-022-A4-merging-from-chat.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-022 Amendment A4: Chat may merge a pull request the Bridge opened", "**PROPOSED**", "**no code, nothing built**", "**D167**", "off by default", "D150's \"the merge stays his in every case\"",
		"`merge_pull_request{project, workspace, agent?, expected_head}`", "`expected_head` (40 hex digits) is **required**", "registered **only where publishing is available**", "**off** (the default", "**ask**", "**allow**",
		"set only from the console", "never by a tool", "`merge_requests.json`", "**30 minutes**", "(the **twentieth**)", "`can_merge`",
		// the rules (section 4): each with its word, and fail closed
		"**fail closed, nothing merged, a closed word**", "`merge_not_ours`", "`merge_head_mismatch`", "`merge_head_not_pushed`", "`merge_changed`", "`merge_checks_failed`", "`merge_checks_pending`", "`merge_checks_none`",
		"`merge_checks_unreadable`", "`merge_protected_path`", "`merge_files_unreadable`", "`merge_blocked`", "`merge_rule_unknown`", "`merge_queue_required`", "`merge_draft`", "`merge_method_not_allowed`",
		"`merge_base_not_default`", "`merge_limit`", "`merge_unknown`", "`merge_audit_failed`", "`workspace_merge`", "never repeats the `PUT` on its own", "**Not the name**", "`previous_filename`",
		"as `sha` in the merge call", "`mergeable_state` is **`clean`**", "never relies on GitHub refusing",
		// the injection section and the residual
		"## 6. Prompt injection", "**The real residual of level \"allow\"**", "The report is not believed", "no tool can change it", "code nobody read",
		// the levels and the recommendation
		"**Recommendation: offer both, build them on one engine, and let him start at \"ask\".**", "DQ-MRG-1", "DQ-MRG-7",
		// the token
		"**Commit statuses: read**", "**Checks: read**", "**Contents: write**", "**never granted.**", "Never `workflows`, never `administration`",
		// facts and what is not claimed
		"**UNVERIFIED**", "**VERIFIED (docs)**", "MRG-1: the guard engine", "MRG-4", "**nothing is**"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	for _, w := range []string{"## 0. Summary", "## 2. The switch, in the console's words", "## 4. The rules", "## 5. The order of a merge", "## 6. Prompt injection", "## 7. Two levels", "## 8. What the token needs",
		"## 9. Errors, in sentences", "## 11. Slices", "## 12. DESIGN-QUESTIONs", "## 13. What this record does not claim"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record lacks the section %q", w)
		}
	}
	// it builds nothing and changes no D-item: the words that would say otherwise are absent
	for _, w := range []string{"**BUILT**", "has been built", "Status: **ACCEPTED**"} {
		if strings.Contains(s, w) {
			t.Errorf("the record claims %q", w)
		}
	}
}

// D150 stays where the switch is off: A3 still says the merge is never the Bridge's, and A4 is the only place that says where that changes.
func TestADR022A4ChangesD150OnlyWhereTheSwitchIsOn(t *testing.T) {
	a4, err := os.ReadFile("../../docs/adr/ADR-022-A4-merging-from-chat.md")
	if err != nil {
		t.Fatal(err)
	}
	a3, err := os.ReadFile("../../docs/adr/ADR-022-A3-publishing-an-agents-branch.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(a3), "**The merge stays his in every case.**") {
		t.Error("A3 no longer says the merge stays his: A4 must not be the record that removes it")
	}
	if !strings.Contains(string(a4), "true everywhere until a project's switch is turned on") {
		t.Error("A4 does not say that D150 holds until a project's switch is turned on")
	}
}
