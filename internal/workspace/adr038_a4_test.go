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

// Every cell of the section 7 matrix is pinned (review #1603 P2-1): 7 rows by 4 columns. The rule is that a Connect button needs ownerGate clear and workersUIDGate clear, and in
// production workersUIDGate is never clear in host mode (prodWorkerUIDs: single_user is the Bridge's own uid, every other mode is undeterminable), nor in container mode until
// task #1481, so no host-mode row and no row of today may show a Claude or a GitHub button as enabled.
func TestADR038A4MatrixHasEveryCellAsTheRuleGivesIt(t *testing.T) {
	wh := a4Section(t, a4Text(t), "## 7. Where each button is allowed")
	type want struct{ prefix, oc, claude, gh string }
	wants := []want{
		{"| Host mode, OpenCode as the Bridge's own user |", "**absent** (`same_user`)", "absent (`same_user`)", "absent (`same_user`)"},
		{"| Host mode, OpenCode as another user, Claude workers `single_user`", "enabled", "absent (`workers_same_user`)", "absent (`workers_same_user`)"},
		{"| Host mode, OpenCode as another user, any other Claude mode or none |", "enabled", "absent (`owner_unknown`)", "absent (`owner_unknown`)"},
		{"| Container mode **today**", "enabled", "absent (`owner_unknown`, until #1481)", "absent (`owner_unknown`, until #1481)"},
		{"| Container mode **once #1481", "enabled", "enabled", "enabled"},
		{"| Any, the profiles socket not configured", "absent (`socket_off`)", "absent (`socket_off`)", "absent (`socket_off`)"},
		{"| Any, the owner of the harness listener cannot be determined |", "absent (`owner_unknown`)", "absent (`owner_unknown`)", "absent (`owner_unknown`)"},
	}
	rows := 0
	for _, l := range strings.Split(wh, "\n") {
		if strings.HasPrefix(l, "|") && !strings.HasPrefix(l, "| Deployment") && !strings.HasPrefix(l, "|---") {
			rows++
		}
	}
	if rows != len(wants) {
		t.Errorf("the matrix has %d rows, want %d", rows, len(wants))
	}
	for _, w := range wants {
		var row string
		for _, l := range strings.Split(wh, "\n") {
			if strings.HasPrefix(l, w.prefix) {
				row = l
			}
		}
		if row == "" {
			t.Errorf("no row %q", w.prefix)
			continue
		}
		c := strings.Split(row, "|")
		if len(c) != 7 {
			t.Errorf("row %q has %d cells", w.prefix, len(c))
			continue
		}
		for i, exp := range []string{w.oc, w.claude, w.gh} {
			if got := strings.TrimSpace(c[i+2]); got != exp {
				t.Errorf("row %q column %d: %q, want %q", w.prefix, i+2, got, exp)
			}
		}
		// no row of host mode or of today may enable a button the rule keeps shut
		if strings.HasPrefix(w.prefix, "| Host mode") || strings.HasPrefix(w.prefix, "| Container mode **today**") {
			for _, col := range []int{3, 4} {
				if strings.Contains(c[col], "enabled") && !strings.Contains(c[col], "absent") {
					t.Errorf("row %q enables column %d although workersUIDGate is never clear there", w.prefix, col)
				}
			}
		}
	}
	a4Need(t, "section 7", wh, "in host mode the worker gate is never clear", "`prodWorkerUIDs`", "fails closed", "first** failing one", "absent in every deployment")
	if strings.Contains(wh, "overrides it") {
		t.Error("the matrix is explained by an override of its own cell")
	}
}

// The reviewer's P3s of #1603 (task #1609) are in the text and cannot drift out of it.
func TestADR038A4CarriesTheReviewFixes(t *testing.T) {
	s := a4Text(t)
	cl := a4Section(t, s, "## 3. Claude")
	// P3-1: the store takes a string
	a4Need(t, "3.3", cl, "`PutSecret(profile, secret, value string, replace bool, expires time.Time)`", "cannot be zeroed", "the record does not claim more")
	if strings.Contains(cl, "for well under a second;") {
		t.Error("3.3 still claims the token is in memory for well under a second")
	}
	// P3-2: the container's main process, its log driver, the Engine change
	a4Need(t, "3.2", cl, "main process is an idle one", "`LogConfig` type `none`", "`{\"Detach\":false,\"Tty\":false}`", "CN2 adds an exec start with `Tty: true`")
	// P3-3: the helper's environment
	a4Need(t, "3.2", cl, "`DISABLE_AUTOUPDATER=1`", "`DISABLE_UPDATES=1`", "`CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`")
	// P3-4: the allow-list semantics and the link never followed
	a4Need(t, "3.2", cl, "label boundary", "`evilclaude.ai`", "`claude.ai.evil.com`", "**lower case**", "`xn--`", "never fetches, resolves or opens it", "counting HTTP client")
	sl := a4Section(t, s, "## 9. Slices")
	a4Need(t, "CN2", sl, "a table of hosts pins the allow-list", "**0** requests", "its `LogConfig` type is `none`", "**DESIGN-QUESTION 1 (where the helper runs) and 3 (the routes' socket) answered")
	// P3-5: the slices that wait for a decision say so
	var cn5 string
	for _, l := range strings.Split(sl, "\n") {
		if strings.HasPrefix(l, "| **CN5**") {
			cn5 = l
		}
	}
	a4Need(t, "CN5", cn5, "**DESIGN-QUESTION 2 answered by the maintainer as (b) or (c)**", "CN5 does not ship under (a)")
	a4Need(t, "CN1", sl, "7 rows by 4 columns, 28 cells")
	// P3-7: a GitHub token waits in the Bridge's own memory
	th := a4Section(t, s, "## 8. Threats")
	a4Need(t, "threat 8", th, "in the Bridge's own memory for a GitHub token", "a **residual**")
	a4Need(t, "DQ-2", a4Section(t, s, "## 11. DESIGN-QUESTIONs"), "absent in every deployment today")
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
