package workspace

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-038 A2 (task #1450, D89 and D90): a docs-only amendment. The record is text, so this test pins its shape and its safety: the sections, the decisions it
// states and the limits it must keep, the two links to it, the tables (every row complete), the slices with their acceptance and their "does not ship"
// outcomes, no secret-shaped string and no host that the docs do not already publish.

const (
	a2File = "../../docs/adr/ADR-038-A2-container-primary-and-harness-profiles.md"
	a2Name = "ADR-038-A2-container-primary-and-harness-profiles.md"
)

func a2Text(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(a2File)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// a2Section is the text of one "## " section (up to the next one).
func a2Section(t *testing.T, s, heading string) string {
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

func a2Need(t *testing.T, where, s string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(s, w) {
			t.Errorf("%s lacks %q", where, w)
		}
	}
}

// a2Rows returns the cells of every table row of s after the header and the rule line.
func a2Rows(s string) [][]string {
	var out [][]string
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "|") || strings.HasPrefix(l, "|---") || strings.HasPrefix(l, "| ---") {
			continue
		}
		var cells []string
		for _, c := range strings.Split(strings.Trim(l, "|"), "|") {
			cells = append(cells, strings.TrimSpace(c))
		}
		out = append(out, cells)
	}
	if len(out) > 0 {
		out = out[1:] // the header
	}
	return out
}

func TestADR038A2HasItsSectionsAndIsLinkedFromADR038AndA1(t *testing.T) {
	s := a2Text(t)
	if !strings.HasPrefix(s, "# ADR-038 Amendment A2: container mode as the primary target, harness profiles, terminal-free operation (D89, D90)") {
		t.Error("the title is not the amendment's")
	}
	var last int
	for _, h := range []string{"## 0. Summary", "## 1. Container mode is the primary target (D89)", "## 2. Harness profiles (D90)", "### 2.1 The profile", "### 2.2 Secrets", "### 2.3 Claude authentication", "### 2.4 Applying a profile",
		"### 2.5 Chat and MCP", "## 3. Terminal-free operation", "## 4. Resource targets", "## 5. Slices", "## 6. Threat model rows", "## 7. DESIGN-QUESTIONs", "## 8. Facts and their sources", "## 9. Consequences and limitations"} {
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
	for _, f := range []string{"../../docs/adr/ADR-038-workspace-providers.md", "../../docs/adr/ADR-038-A1-deployment-and-toolchain.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		head := string(b)
		if len(head) > 4000 {
			head = head[:4000]
		}
		if !strings.Contains(head, a2Name) {
			t.Errorf("%s does not link to %s near the top", f, a2Name)
		}
	}
}

func TestADR038A2ContainerPrimaryKeepsTheGatesAndChangesNoDItem(t *testing.T) {
	s := a2Text(t)
	a2Need(t, "the summary", a2Section(t, s, "## 0. Summary"), "D89", "D90", "changes no D-item", "writes no code")
	a2Need(t, "section 1", a2Section(t, s, "## 1. Container mode is the primary target (D89)"),
		"Coder is neither used nor forked", "supersedes", "the host binary is the default", "A1 1.2", "W0 to W7", "H1", "workspace agent", "rootless-socket-only mount", "shown live",
		"Kubernetes", "KS0", "not scheduled", "`workspace.provider` stays `host`", "docs/runbooks/ADR-038-A1-docker-live-check.md", "no write-capable host-mode harness",
		"README", "QUICKSTART")
}

func TestADR038A2ProfilesKeepSecretsWriteOnlyAndOutOfChat(t *testing.T) {
	s := a2Text(t)
	a2Need(t, "section 2.1", a2Section(t, s, "## 2. Harness profiles (D90)"),
		"`profile`", "A format-2 template without the field uses `default`", "reason `profile_missing`", "0700", "profiles.json", "format 2", "closed list of keys", "pinned `settings.json`", "stays authoritative", "never merged as an array",
		"approved extension set", "names only", "opencode.json", "secret references", "gh login", "#1448", "git identity")
	a2Need(t, "section 2.2", a2Section(t, s, "### 2.2 Secrets"),
		"**Write-only in the console.**", "never displayed back", "fingerprint", "set-at", "expiry", "never accepted from Chat", "never in templates", "labels", "args", "the Bridge's own environment",
		"/run/secrets", "read-only", "CLAUDE_CODE_OAUTH_TOKEN", "cirak-ws-run", "never in the exec's `Env`", "same-uid", "console.profiles_socket", "ADR-031", "never echoed", "AUDIT-01",
		"bind source is a path of the daemon's host", "UNVERIFIED")
	a2Need(t, "section 2.5", a2Section(t, s, "### 2.5 Chat and MCP"), "name and description only", "list_catalog", "cannot create, change or read", "`untrusted`", "no secret")
}

func TestADR038A2ClaudeAuthSeparatesVerifiedFromUnverified(t *testing.T) {
	s := a2Text(t)
	c := a2Section(t, s, "## 2. Harness profiles (D90)")
	i := strings.Index(c, "### 2.3 Claude authentication")
	if i < 0 {
		t.Fatal("no 2.3")
	}
	c = c[i:]
	if j := strings.Index(c, "### 2.4"); j > 0 {
		c = c[:j]
	}
	a2Need(t, "section 2.3", c, "**VERIFIED**", "**UNVERIFIED**", "claude setup-token", "one-year", "CLAUDE_CODE_OAUTH_TOKEN", "can't establish Remote Control sessions", "claude.ai connectors",
		"account plugin", "`api_key_source`", "internal/adapters/claudecode/state.go", "`claude_config_dir`", "refresh", "does not ship", "DESIGN-QUESTION 1")
}

func TestADR038A2ApplyRulesAndTheTerminalFreeTable(t *testing.T) {
	s := a2Text(t)
	a2Need(t, "section 2.4", s[strings.Index(s, "### 2.4"):strings.Index(s, "### 2.5")], "new workspaces", "on restart", "`profile_version`", "stale", "expiry", "30 days", "refused while a template or a workspace names it")
	sec := a2Section(t, s, "## 3. Terminal-free operation")
	a2Need(t, "section 3", sec, "break-glass", "a gap that forces a terminal", "installing and upgrading Cirak itself")
	rows := a2Rows(sec)
	if len(rows) < 12 {
		t.Fatalf("the operations table has %d rows, want at least 12", len(rows))
	}
	want := []string{"workspace create", "workspace start", "workspace stop", "workspace delete", "worker add", "login", "token", "extension approval", "permission", "transcript", "terminal", "VS Code"}
	var ops []string
	for _, r := range rows {
		if len(r) != 3 {
			t.Errorf("a row of the operations table has %d cells: %v", len(r), r)
			continue
		}
		for _, c := range r {
			if c == "" {
				t.Errorf("an empty cell in %v", r)
			}
		}
		ops = append(ops, strings.ToLower(r[0]))
	}
	all := strings.Join(ops, "\n")
	for _, w := range want {
		if !strings.Contains(all, strings.ToLower(w)) {
			t.Errorf("the operations table has no row for %q", w)
		}
	}
}

func TestADR038A2ResourceTargetsAreTargetsWithAMeasurement(t *testing.T) {
	a2Need(t, "section 4", a2Section(t, a2Text(t), "## 4. Resource targets"), "64 MB", "idle", "0 CPU", "code-server", "stops on idle", "GC", "disk", "W7", "CC1", "measured", "a missed target is a finding")
}

func TestADR038A2SlicesHaveAcceptanceAndADoesNotShipOutcome(t *testing.T) {
	sec := a2Section(t, a2Text(t), "## 5. Slices")
	rows := a2Rows(sec)
	got := map[string][]string{}
	for _, r := range rows {
		if len(r) != 4 {
			t.Errorf("a slice row has %d cells: %v", len(r), r)
			continue
		}
		got[strings.Trim(r[0], "* ")] = r
	}
	for _, id := range []string{"HP1", "HP2", "HP3", "HP4"} {
		r, ok := got[id]
		if !ok {
			t.Errorf("no slice %s", id)
			continue
		}
		for i, c := range r {
			if c == "" || (i > 0 && len(c) < 40) {
				t.Errorf("slice %s has an empty or too short cell %d: %q", id, i, c)
			}
		}
	}
	if r := got["HP3"]; len(r) == 4 && !strings.Contains(r[3], "UNVERIFIED") {
		t.Errorf("HP3 depends on the Claude token and its does-not-ship cell does not say UNVERIFIED: %q", r[3])
	}
	a2Need(t, "section 5", sec, "W7", "CC1", "gate", "docs/runbooks/ADR-038-A1-docker-live-check.md")
}

func TestADR038A2DesignQuestionsEachHaveARecommendation(t *testing.T) {
	sec := a2Section(t, a2Text(t), "## 7. DESIGN-QUESTIONs")
	n := 0
	for _, l := range strings.Split(sec, "\n") {
		if regexp.MustCompile(`^[0-9]+\. \*\*`).MatchString(l) {
			n++
		}
	}
	if n < 5 {
		t.Errorf("%d design questions, want at least 5", n)
	}
	if got := strings.Count(sec, "*Recommendation:*"); got != n {
		t.Errorf("%d questions but %d recommendations", n, got)
	}
}

func TestADR038A2NamesItsSourcesAndHoldsNoSecretOrPrivateHost(t *testing.T) {
	s := a2Text(t)
	a2Need(t, "section 8", a2Section(t, s, "## 8. Facts and their sources"), "https://code.claude.com/docs/en/authentication", "read-only fetch", "treated as data", "main `")
	for _, pat := range []string{`ghp_[A-Za-z0-9]{20,}`, `github_pat_[A-Za-z0-9_]{20,}`, `sk-ant-[A-Za-z0-9_-]{10,}`, `sk-[A-Za-z0-9]{20,}`, `-----BEGIN [A-Z ]*PRIVATE KEY`, `eyJ[A-Za-z0-9_-]{20,}\.`, `://[^/\s:@]+:[^/\s@]+@`,
		`\b(?:10|192\.168|172\.(?:1[6-9]|2[0-9]|3[01]))\.\d{1,3}\.\d{1,3}(?:\.\d{1,3})?\b`} {
		if regexp.MustCompile(pat).MatchString(s) {
			t.Errorf("a secret-shaped or private-address string matches %s", pat)
		}
	}
	for _, m := range regexp.MustCompile(`https?://([A-Za-z0-9.-]+)`).FindAllStringSubmatch(s, -1) {
		switch m[1] {
		case "github.com", "code.claude.com", "docs.github.com", "docs.docker.com", "kubernetes.io", "agent-sandbox.sigs.k8s.io":
		default:
			t.Errorf("a host that the docs do not already publish: %s", m[1])
		}
	}
	for _, bad := range []string{"/home/", "/opt/cirak/workspace", "@gmail.com"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record names %q", bad)
		}
	}
}
