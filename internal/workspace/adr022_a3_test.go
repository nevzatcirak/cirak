package workspace

import (
	"os"
	"strings"
	"testing"
)

// PUSH-REC (task #2125, D150): the record names the decision, the credential rule, the checks, the residual and the slices, and claims nothing it does not build.
func TestADR022A3SaysHowABranchLeavesAWorkspaceAndBuildsNothing(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-022-A3-publishing-an-agents-branch.md")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, w := range []string{"# ADR-022 Amendment A3: the Bridge publishes an agent's branch", "**PROPOSED**", "**no code, nothing built**", "**D150**", "**The merge stays his in every case.**",
		"`publish_branch{project, workspace, agent?, pull_request?}`", "the credential never enters a container", "`cirak/<workspace>/<agent>`", "**No `+`, no `--force`, no `--force-with-lease`",
		"`publish_github_token`", "never written to the profile, never mounted", "`.github/workflows/`", "`publish_workflow_change`", "`refs/cirak/incoming/<ws>/<agent>`", "`published.json`",
		"**This is the real residual.**", "**PUB-DQ-1", "PUB-1: the branch, end to end", "PUB-5", "a machine\n**never holds the publishing credential**", "`publish_credential_rejected`",
		"**UNVERIFIED**", "does not merge", "PR #2052"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record does not say %q", w)
		}
	}
	for _, w := range []string{"## 0. Summary", "## 2. Where the credential lives", "## 4. What the Bridge checks", "## 6. Threat model", "## 7. Errors, in sentences", "## 9. Slices", "## 10. Decided (D150)", "## 11. What this record does not claim"} {
		if !strings.Contains(s, w) {
			t.Errorf("the record lacks the section %q", w)
		}
	}
}
