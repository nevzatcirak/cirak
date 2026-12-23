package workspace

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-038 A4 (task #1593): a docs-only PROPOSED amendment on connecting Claude, GitHub and OpenCode from the console. The record is text, so this test pins its shape and its
// honesty: the sections, the seven things the task names, the eight threat rows, at most three DESIGN-QUESTIONs each with a recommendation, slices with a "does not ship"
// column, the two wireframes, the UNVERIFIED and NOT STATED labels, that the web claims are not presented as run, that the matrix does not contradict its own rule, that every
// code identifier it cites exists, and the pointer from A2.

const a4Rel = "docs/adr/ADR-038-A4-connect-accounts-from-the-console.md"

func a4Text(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../" + a4Rel)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func a4Section(t *testing.T, s, heading string) string {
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

func a4Need(t *testing.T, where, s string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(s, w) {
			t.Errorf("%s lacks %q", where, w)
		}
	}
}

func TestADR038A4HasItsSectionsAndIsProposed(t *testing.T) {
	s := a4Text(t)
	if !strings.HasPrefix(s, "# ADR-038 Amendment A4: connect Claude, GitHub and OpenCode from the console (D99)") {
		t.Error("the title is not the amendment's")
	}
	head := s[:strings.Index(s, "## 0.")]
	a4Need(t, "the status", head, "**PROPOSED**", "task #1593", "docs only", "Nothing was run", "UNVERIFIED", "NOT STATED")
	if strings.Contains(head, "ACCEPTED") {
		t.Error("a proposal may not call itself accepted")
	}
	last := -1
	for _, h := range []string{"## 0. Summary", "## 1. What exists", "## 2. The Connections card", "## 3. Claude", "## 4. GitHub", "## 5. OpenCode provider keys", "## 6. Renewal and expiry",
		"## 7. Where each button is allowed", "## 8. Threats", "## 9. Slices", "## 10. Wireframes", "## 11. DESIGN-QUESTIONs", "## 12. Facts and their sources", "## 13. Consequences and limitations"} {
		i := strings.Index(s, "\n"+h)
		if i < 0 || i < last {
			t.Errorf("section %q missing or out of order", h)
		}
		last = i
	}
}

func TestADR038A4CoversTheSevenThingsTheTaskNames(t *testing.T) {
	s := a4Text(t)
	cl := a4Section(t, s, "## 3. Claude")
	a4Need(t, "section 3", cl, "`claude setup-token`", "pseudo-terminal", "`claude auth login`", "option B", "approval link", "pasted code", "zeroed", "never reaches the browser", "3.5 The probe", "UNVERIFIED", "no mount", "AutoRemove")
	probe := cl[strings.Index(cl, "### 3.5"):]
	probe = probe[:strings.Index(probe, "### 3.6")]
	if n := len(regexp.MustCompile(`(?m)^[0-9]+\. `).FindAllString(probe, -1)); n < 8 {
		t.Errorf("the probe has %d steps, want at least 8", n)
	}
	a4Need(t, "the probe", probe, "never paste the token", "fresh", "exact prompt text")
	gh := a4Section(t, s, "## 4. GitHub")
	a4Need(t, "section 4", gh, "device flow", "https://github.com/login/device/code", "`slow_down`", "`expired_token`", "`access_denied`", "`repo`", "D79", "fine-grained", "no paste", "returned **404**", "UNVERIFIED")
	oc := a4Section(t, s, "## 5. OpenCode provider keys")
	a4Need(t, "section 5", oc, "write-only", "`key missing`", "Set the key", "Add a provider", "no helper")
	rn := a4Section(t, s, "## 6. Renewal and expiry")
	a4Need(t, "section 6", rn, "30, 7 and 0 days", "**Reconnect**", "**Disconnect**", "on restart", "never overwritten", "stale")
	wh := a4Section(t, s, "## 7. Where each button is allowed")
	a4Need(t, "section 7", wh, "`extensionsOwnerGate`", "`workersUIDGate`", "`same_user`", "`owner_unknown`", "`workers_same_user`", "`no_helper_runtime`", "`socket_off`", "Host mode", "Container mode", "task #1481")
}

func TestADR038A4MatrixDoesNotContradictItsRule(t *testing.T) {
	wh := a4Section(t, a4Text(t), "## 7. Where each button is allowed")
	var row string
	for _, l := range strings.Split(wh, "\n") {
		if strings.HasPrefix(l, "| Host mode, OpenCode as another user, Claude workers `single_user`") {
			row = l
		}
	}
	if row == "" {
		t.Fatal("the single_user row is gone")
	}
	cells := strings.Split(row, "|")
	// "", deployment, OpenCode, Claude, GitHub, page, ""
	if len(cells) != 7 {
		t.Fatalf("the row has %d cells: %q", len(cells), row)
	}
	if !strings.Contains(cells[4], "absent") || strings.Contains(cells[4], "enabled") {
		t.Errorf("with the Claude CLI at the Bridge's uid the GitHub button must be absent: %q", cells[4])
	}
	if strings.Contains(wh, "overrides it") {
		t.Error("the matrix is explained by an override of its own cell")
	}
}

func TestADR038A4ThreatsAreEightAndNamed(t *testing.T) {
	th := a4Section(t, a4Text(t), "## 8. Threats")
	rows := regexp.MustCompile(`(?m)^[0-9]+\. \*\*`).FindAllString(th, -1)
	if len(rows) != 8 {
		t.Errorf("%d threat rows, want 8", len(rows))
	}
	a4Need(t, "the threats", th, "hostile page or repository", "phished code", "Two logins at once", "helper that hangs", "token in memory and in the proxy", "`connect_busy`", "Residual")
}

func TestADR038A4HasAtMostThreeQuestionsEachWithARecommendation(t *testing.T) {
	q := a4Section(t, a4Text(t), "## 11. DESIGN-QUESTIONs")
	items := regexp.MustCompile(`(?m)^[0-9]+\. \*\*`).FindAllStringIndex(q, -1)
	if len(items) < 1 || len(items) > 3 {
		t.Fatalf("%d DESIGN-QUESTIONs, want 1 to 3", len(items))
	}
	if n := strings.Count(q, "**Recommendation:"); n != len(items) {
		t.Errorf("%d recommendations for %d questions", n, len(items))
	}
}

func TestADR038A4SlicesHaveAcceptanceAndWhatDoesNotShip(t *testing.T) {
	sl := a4Section(t, a4Text(t), "## 9. Slices")
	for _, n := range []string{"CN1", "CN2", "CN3", "CN4", "CN5", "CN6", "CN7"} {
		var row string
		for _, l := range strings.Split(sl, "\n") {
			if strings.HasPrefix(l, "| **"+n+"**") {
				row = l
			}
		}
		if row == "" {
			t.Errorf("no slice %s", n)
			continue
		}
		cells := strings.Split(row, "|")
		if len(cells) != 6 || strings.TrimSpace(cells[4]) == "" || strings.TrimSpace(cells[3]) == "" {
			t.Errorf("slice %s has no acceptance or no 'does not ship' cell: %q", n, row)
		}
	}
	a4Need(t, "the slices", sl, "canary", "fake daemon", "fake CLI", "fake GitHub", "UNVERIFIED")
}

func TestADR038A4HasBothWireframes(t *testing.T) {
	w := a4Section(t, a4Text(t), "## 10. Wireframes")
	a4Need(t, "the wireframes", w, "**1 440 px**", "**390 px**", "Connections", "[ Reconnect ]", "[ Disconnect ]", "Add a provider")
	if strings.Count(w, "```") != 4 {
		t.Errorf("want two fenced wireframes, got %d fences", strings.Count(w, "```"))
	}
}

func TestADR038A4DoesNotClaimToHaveRunAnything(t *testing.T) {
	s := a4Text(t)
	for _, bad := range []string{"I ran", "was run against", "we ran", "verified live", "VERIFIED live"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record claims %q", bad)
		}
	}
	if regexp.MustCompile(`sk-ant-[a-z0-9]`).MatchString(s) {
		t.Error("the record holds something shaped like a token")
	}
	a4Need(t, "the evidence base", s[:strings.Index(s, "## 0.")], "no `claude`, `gh` or `opencode` binary", "not even `--help`")
}

func TestADR038A4CitesCodeThatExists(t *testing.T) {
	for _, c := range []struct{ file, id string }{
		{"cmd/cirak/profilessocket.go", "ownerGate"},
		{"cmd/cirak/opencodeuser.go", "extensionsOwnerGate"},
		{"cmd/cirak/workersocket.go", "workersUIDGate"},
		{"cmd/cirak/workersocket.go", "prodWorkerUIDs"},
		{"internal/workspace/docker/profile.go", "claudeTokenName"},
		{"internal/workspace/docker/profile.go", "claudeCredsName"},
		{"internal/profiles/store.go", "maxExpiryYear"},
		{"internal/profiles/store.go", "PutSecret"},
		{"internal/adapters/claudecode/state.go", "APIKeySource"},
	} {
		b, err := os.ReadFile("../../" + c.file)
		if err != nil {
			t.Errorf("%s: %v", c.file, err)
			continue
		}
		if !strings.Contains(string(b), c.id) {
			t.Errorf("%s no longer holds %s, which A4 cites", c.file, c.id)
		}
		if !strings.Contains(a4Text(t), c.id) {
			t.Errorf("A4 does not cite %s", c.id)
		}
	}
}

func TestADR038A2PointsToA4AsProposed(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A2-container-primary-and-harness-profiles.md")
	if err != nil {
		t.Fatal(err)
	}
	a4Need(t, "A2", string(b), "(ADR-038-A4-connect-accounts-from-the-console.md)", "**PROPOSED**", "task #1593", "It changes nothing in this record")
}
