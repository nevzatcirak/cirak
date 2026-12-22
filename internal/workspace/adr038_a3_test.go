package workspace

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// ADR-038 A3 (task #1509): a docs-only PROPOSED amendment on the Upstream into a workspace. The record is text, so this test pins its shape and its honesty: the sections, the three options
// compared on the six criteria the task names, one recommendation, at most three DESIGN-QUESTIONs, slices with acceptance, what W7 must show, the UNVERIFIED label, that every code
// path it cites exists, and the two links from the records that left the question open.

const a3Rel = "docs/adr/ADR-038-A3-upstream-into-a-workspace.md"

func a3Text(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../" + a3Rel)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func a3Section(t *testing.T, s, heading string) string {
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

func a3Need(t *testing.T, where, s string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(s, w) {
			t.Errorf("%s lacks %q", where, w)
		}
	}
}

func TestADR038A3HasItsSectionsAndIsAccepted(t *testing.T) {
	s := a3Text(t)
	if !strings.HasPrefix(s, "# ADR-038 Amendment A3: the Upstream into a workspace") {
		t.Error("the title is not the amendment's")
	}
	head := s[:strings.Index(s, "## 1.")]
	a3Need(t, "the status", head, "**ACCEPTED (D96, 2026-12-22)**", "task #1509", "task #1530", "no port published", "the maintainer accepted it as D96")
	if strings.Contains(head, "**PROPOSED**") {
		t.Error("the status still says PROPOSED")
	}
	last := -1
	for _, h := range []string{"## 1. What exists", "## 2. The three options", "## 3. Recommendation", "## 4. Slices", "## 5. What W7 must show live", "## 6. DESIGN-QUESTIONs and their answers (D96", "## 7. Facts and their sources", "## 8. Consequences and limitations", "## 9. As built: UP1 (task #1530)"} {
		i := strings.Index(s, "\n"+h)
		if i < 0 {
			t.Errorf("no heading %q", h)
			continue
		}
		if i < last {
			t.Errorf("heading %q is out of order", h)
		}
		last = i
	}
}

// The task's six criteria, for each of the three options.
func TestADR038A3ComparesTheThreeOptionsOnTheSixCriteria(t *testing.T) {
	sec := a3Section(t, a3Text(t), "## 2. The three options")
	for _, o := range []string{"### A. An exec-attach relay", "### B. The workspace agent dials back", "### C. A per-workspace Unix socket on a bind mount"} {
		a3Need(t, "section 2", sec, o)
	}
	a3Need(t, "section 2", sec, "| Criterion |")
	rows := map[string]bool{}
	for _, l := range strings.Split(sec, "\n") {
		if !strings.HasPrefix(l, "| ") {
			continue
		}
		cells := strings.Split(strings.Trim(l, "| "), " | ")
		if len(cells) == 4 && !strings.HasPrefix(cells[0], "Criterion") && !strings.HasPrefix(cells[0], "---") {
			rows[cells[0]] = true
			for i, c := range cells {
				if strings.TrimSpace(c) == "" {
					t.Errorf("row %q has an empty cell %d", cells[0], i)
				}
			}
		}
	}
	for _, c := range []string{"The engine allowlist", "Who can reach it", "Reachability from a container-user sub-uid", "Behaviour at restart", "Idle cost", "Carries over to Kubernetes"} {
		if !rows[c] {
			t.Errorf("no row for the criterion %q", c)
		}
	}
	if len(rows) != 6 {
		t.Errorf("%d criteria rows, want 6", len(rows))
	}
}

func TestADR038A3HasOneRecommendationAndSlicesWithAcceptance(t *testing.T) {
	s := a3Text(t)
	rec := a3Section(t, s, "## 3. Recommendation")
	if n := strings.Count(rec, "**Recommendation:**"); n != 1 {
		t.Errorf("%d recommendations, want exactly 1", n)
	}
	a3Need(t, "section 3", rec, "option A", "the `Upstream` seam", "does not change the engine allowlist")
	sl := a3Section(t, s, "## 4. Slices")
	var n int
	for _, l := range strings.Split(sl, "\n") {
		if m := regexp.MustCompile(`^\| \*\*(UP[0-9]+)\*\* \|`).FindStringSubmatch(l); m != nil {
			n++
			if cells := strings.Split(strings.Trim(l, "| "), " | "); len(cells) != 4 || strings.TrimSpace(cells[2]) == "" || strings.TrimSpace(cells[3]) == "" {
				t.Errorf("slice %s lacks acceptance or a does-not-ship outcome", m[1])
			}
		}
	}
	if n < 3 {
		t.Errorf("%d slices, want at least 3", n)
	}
	a3Need(t, "section 4", sl, "RED first", "unchanged")
}

func TestADR038A3W7AndTheDesignQuestionsAreBounded(t *testing.T) {
	s := a3Text(t)
	w7 := a3Section(t, s, "## 5. What W7 must show live")
	a3Need(t, "section 5", w7, "docs/runbooks/ADR-038-W7-live-check.md", "not edited here", "throwaway", "ExecIDs", "half-close", "restart", "`Engine.Refused()`")
	dq := a3Section(t, s, "## 6. DESIGN-QUESTIONs and their answers (D96")
	n := 0
	for _, l := range strings.Split(dq, "\n") {
		if regexp.MustCompile(`^[0-9]+\. \*\*`).MatchString(l) {
			n++
		}
	}
	if n < 1 || n > 3 {
		t.Errorf("%d DESIGN-QUESTIONs, want 1 to 3", n)
	}
	if got := strings.Count(dq, "*D96:*"); got != n {
		t.Errorf("%d questions but %d answers of D96", n, got)
	}
	if strings.Contains(dq, "*Recommendation:*") {
		t.Error("a question of an accepted record still carries a recommendation instead of the decision")
	}
	a3Need(t, "section 6", dq, "off until then", "left to KS1", "**yes**")
}

func TestADR038A3LabelsWhatItDidNotVerifyAndCitesRealCode(t *testing.T) {
	s := a3Text(t)
	if strings.Count(s, "UNVERIFIED") < 6 {
		t.Error("fewer than six UNVERIFIED labels: the claims about the daemon, the kernel and the servers are not all read from code")
	}
	a3Need(t, "section 7", a3Section(t, s, "## 7. Facts and their sources"), "main `f9e832b`", "nothing was run", "Docker daemon")
	// every repository path in backticks exists at this head
	re := regexp.MustCompile("`((?:internal|cmd|docs)/[A-Za-z0-9_./-]+\\.(?:go|md))(?::[0-9]+)?`")
	seen := 0
	for _, m := range re.FindAllStringSubmatch(s, -1) {
		seen++
		if _, err := os.Stat(filepath.Join("../..", m[1])); err != nil {
			t.Errorf("the record cites %s, which does not exist", m[1])
		}
	}
	if seen < 12 {
		t.Errorf("%d cited paths, want at least 12", seen)
	}
	// the facts the options rest on
	a3Need(t, "section 1", a3Section(t, s, "## 1. What exists"), "`internal/workspace/docker/engine.go`", "`reExecNew`", "`DisableKeepAlives`", "`CheckNoPorts`", "`maxExecInspects`", "`opencode serve --hostname 0.0.0.0 --port 4096`", "`cirak-ws-run`")
	if regexp.MustCompile(`(?i)(password|secret|token)\s*[:=]\s*\S{12,}`).MatchString(s) {
		t.Error("a secret-shaped string")
	}
}

func TestADR038A3IsLinkedFromTheRecordsThatLeftTheQuestionOpen(t *testing.T) {
	for _, f := range []string{"docs/adr/ADR-038-workspace-providers.md", "docs/adr/ADR-038-A1-deployment-and-toolchain.md"} {
		b, err := os.ReadFile("../../" + f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "ADR-038-A3-upstream-into-a-workspace.md") {
			t.Errorf("%s does not point at A3", f)
		}
		if !strings.Contains(string(b), "(**ACCEPTED, D96**: option A, the exec-attach relay") || strings.Contains(string(b), "taken up, as a proposal, by [ADR-038 A3]") {
			t.Errorf("%s still presents A3 as a proposal", f)
		}
	}
}

// Review #1519 F1: A3 says the allowlist needs no change, and the W3 and A1 CS1 remarks (an allowlist change) are older: A3 says so, and the two links say so too.
func TestADR038A3SupersedesTheOlderAllowlistRemark(t *testing.T) {
	s := a3Text(t)
	a3Need(t, "section 1", a3Section(t, s, "## 1. What exists"), "**This supersedes the older remark.**", "so A3 supersedes the older remark", "ADR-038 W3", "A1 CS1", "W4", "AG1", "an allowlist change")
	for _, f := range []string{"docs/adr/ADR-038-workspace-providers.md", "docs/adr/ADR-038-A1-deployment-and-toolchain.md"} {
		b, err := os.ReadFile("../../" + f)
		if err != nil {
			t.Fatal(err)
		}
		i := strings.Index(string(b), "ADR-038-A3-upstream-into-a-workspace.md")
		if i < 0 || !strings.Contains(string(b)[i:min(len(b), i+400)], "supersedes the allowlist remark") {
			t.Errorf("the link to A3 in %s does not say that it supersedes the allowlist remark", f)
		}
	}
}

// Review #1519 F2: a relay exec is a process in the workspace's cgroup, so it counts against the template's PidsLimit and memory; the cost is named and W7 step 3 measures it.
func TestADR038A3NamesThePidsAndMemoryCostOfARelayExec(t *testing.T) {
	s := a3Text(t)
	a3Need(t, "section 2", a3Section(t, s, "## 2. The three options"), "`PidsLimit`", "memory", "64 concurrent relays")
	a3Need(t, "W7 step 3", a3Section(t, s, "## 5. What W7 must show live"), "`PidsLimit`", "refused by the container's own limits")
}

// Review #1519 F3: the sentences the options rest on are pinned, so a flipped fact fails the test (the mutants of the review survived).
func TestADR038A3PinsTheFactualSentences(t *testing.T) {
	s := a3Text(t)
	a3Need(t, "A3", s,
		"The code gate sets `DisableKeepAlives` (true)",
		"more than `maxExecInspects` (64) foreign instance ids are not inspected and all counted",
		"which the Kubernetes Role of ADR-038 section 8 deliberately leaves out",
		"`reExecNew`", "`reExecStart`", "`reExecJSON`")
}

// UP1 (task #1530): section 9 states what the code does; its numbers are the code's constants, so a changed constant or a changed sentence fails here.
func TestADR038A3Section9MatchesTheRelayCode(t *testing.T) {
	s := a3Text(t)
	sec := a3Section(t, s, "## 9. As built: UP1 (task #1530)")
	a3Need(t, "section 9", sec, "`cirak-ws-run relay <port>`", "`RelayPorts`", "`4096` or `8080`", "exit **125**", "exits **1**", "exits **0**", "`127.0.0.1:<port>`", "`RelayChunk` (32 KiB", "`DefaultRelayIdle`, 5 minutes",
		"never reads or prints the environment", "Nothing selects the relay for a workspace", "no change to the engine allowlist", "no published port", "keep-alive off")
	b, err := os.ReadFile("../../internal/workspace/wsrun/relay.go")
	if err != nil {
		t.Fatal(err)
	}
	a3Need(t, "relay.go", string(b), `var RelayPorts = [...]string{"4096", "8080"}`, `RelayHost = "127.0.0.1"`, "RelayChunk = 32 << 10", "DefaultRelayIdle = 5 * time.Minute", "return refuse(o)")
}
