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

func TestADR038A4HasItsSectionsAndIsAccepted(t *testing.T) {
	s := a4Text(t)
	if !strings.HasPrefix(s, "# ADR-038 Amendment A4: connect Claude, GitHub and OpenCode from the console (D99)") {
		t.Error("the title is not the amendment's")
	}
	head := s[:strings.Index(s, "## 0.")]
	a4Need(t, "the status", head, "**ACCEPTED**", "D100", "task #1593", "docs only", "Nothing was run", "UNVERIFIED", "NOT STATED", "**The four answers of D100.**", "**DQ-1 (a):**", "**DQ-2 (b):**", "**DQ-3 (a):**",
		"**same rule as the secret form**", "does **not** apply to Connect", "**Residual accepted by the maintainer:**")
	if strings.Contains(head, "PROPOSED") {
		t.Error("an accepted record still calls itself proposed")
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
	a4Need(t, "section 7", wh, "`extensionsOwnerGate`", "`same_user`", "`owner_unknown`", "`no_helper_runtime`", "`socket_off`", "`not_built`", "Host mode", "Container mode", "D100 item 4", "is **not** asked", "first** failing one", "no dead button")
	if strings.Contains(wh, "`workers_same_user`") && !strings.Contains(wh, "`workers_same_user` is **not** a Connect word") {
		t.Error("section 7 uses the worker-uid word as a Connect word")
	}
}

// The section 7 matrix is no longer pinned here cell by cell: its seven rows are computed from the rule (internal/profiles ConnectWord and FormWord) by
// TestTheMatrixOfTheADRIsTheMatrixOfTheFunction in internal/profiles, so that a cell cannot be edited without a test failing (D100 item 4 replaced the worker-uid rule this test used to
// check). What stays here is that the worker-uid gate is not part of the rule.
func TestADR038A4RuleHasNoWorkerUIDGate(t *testing.T) {
	wh := a4Section(t, a4Text(t), "## 7. Where each button is allowed")
	for _, bad := range []string{"until #1481", "`prodWorkerUIDs`", "absent in every deployment"} {
		if strings.Contains(wh, bad) {
			t.Errorf("section 7 still says %q", bad)
		}
	}
	a4Need(t, "section 7", wh, "The Claude-worker uid rule (`workersUIDGate`, D91) is **not** asked")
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
	a4Need(t, "the DQs", a4Section(t, s, "## 11. DESIGN-QUESTIONs"), "written before D100, kept as history", "**Answered (D100): (a).**", "**Answered (D100): (b).**")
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

func TestADR038A2PointsToA4AsAccepted(t *testing.T) {
	b, err := os.ReadFile("../../docs/adr/ADR-038-A2-container-primary-and-harness-profiles.md")
	if err != nil {
		t.Fatal(err)
	}
	a4Need(t, "A2", string(b), "(ADR-038-A4-connect-accounts-from-the-console.md)", "**ACCEPTED**", "D100", "task #1593", "It changes nothing in this record")
}

// CN5 (task #1625): the record says what the vendor's pages said on 2026-12-24, what they did not say, and every decision made inside the slice.
func TestADR038A4RecordsCN5AsBuilt(t *testing.T) {
	s := a4Text(t)
	i := strings.Index(s, "## 14. As built: CN5 (task #1625)")
	if i < 0 {
		t.Fatal("A4 lacks the CN5 as-built section")
	}
	a4Need(t, "section 14", s[i:], "internal/githubflow", "no request went to GitHub", "read again on 2026-12-24", "\"The `client_secret` is not needed for the device flow\"", "`slow_down`", "`device_flow_disabled`",
		"\"Grants full access to public and private repositories including read and write access to code", "**So `repo` is confirmed", "**Not stated by those pages**", "`Accept: application/json`",
		"never the answer's `verification_uri`", "`expiring_token`", "`scope_missing`", "`connect_busy`", "`no_client_id`", "**not built**", "40 926 of 40 960", "**Limitations:**", "Least privilege: no")
	a4Need(t, "section 4.2", s[strings.Index(s, "**Scopes.**"):], "returned **404** when this record was written", "read it again on 2026-12-24", "no longer UNVERIFIED")
}

// FIX-CN5 (task #1719, D108 item 3): the documents say what CN5 built and what it did not: the account's name and the 60-second hold of threat 8 are not built, a reconnect replaces a held
// token at once and the row says so before the press, and the code is drawn only for the operator who pressed Connect.
func TestCN5DocsSayWhatIsNotBuiltAndWhoSeesTheCode(t *testing.T) {
	adr, err := os.ReadFile("../../docs/adr/ADR-038-A4-connect-accounts-from-the-console.md")
	if err != nil {
		t.Fatal(err)
	}
	con, err := os.ReadFile("../../docs/internal/CONSOLE.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"**Not built in CN5 (FIX-CN5, D108 item 3):**", "the account's name (`GET /user`) is not read or shown, and there is no 60-second hold",
		"are **not built** in CN5 (stated again in Limitations and in the threat 8 row)", "**only for the operator who pressed Connect, and only on a request that came through the dashboard's Unix socket**", "started by another operator", "`connect_not_waiting` (too late)",
		"honours `HTTPS_PROXY`", "key, in any form"} {
		if !strings.Contains(string(adr), want) {
			t.Errorf("the ADR lacks %q", want)
		}
	}
	for _, want := range []string{"on the console only", "never draws it", "started by another operator", "Reconnecting replaces it at once", "reaches all your repositories", "are **not built** in this version"} {
		if !strings.Contains(string(con), want) {
			t.Errorf("CONSOLE.md lacks %q", want)
		}
	}
}
