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
		"### 2.5 Chat and MCP", "## 3. Terminal-free operation", "## 4. Resource targets", "## 5. Slices", "## 6. Threat model rows", "## 7. Decisions (D92)", "## 8. Facts and their sources", "## 9. Consequences and limitations"} {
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
		"account plugin", "`api_key_source`", "internal/adapters/claudecode/state.go", "`claude_config_dir`", "refresh", "does not ship", "D92 item 1")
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

// D92 (2026-12-21): the six DESIGN-QUESTIONs are answered, all as recommended. Section 7 quotes the six decisions, and the record is ACCEPTED.
func TestADR038A2IsAcceptedAndSection7QuotesD92(t *testing.T) {
	s := a2Text(t)
	head := s[:strings.Index(s, "## 0. Summary")]
	a2Need(t, "the status", head, "**ACCEPTED**", "**D92**", "2026-12-21")
	for _, bad := range []string{"PROPOSED", "until the maintainer answers"} {
		if strings.Contains(head, bad) {
			t.Errorf("the header still says %q", bad)
		}
	}
	sec := a2Section(t, s, "## 7. Decisions (D92)")
	if strings.Contains(sec, "*Recommendation:*") || strings.Contains(sec, "DESIGN-QUESTION") && !strings.Contains(sec, "were DESIGN-QUESTIONs") {
		t.Error("section 7 still asks questions")
	}
	want := []string{
		"`claude setup-token` token", "apiKeySource", "completed worker-profile run", "option B", "account plugins/connectors", "`default` carries no Claude auth",
		"One GitHub credential per profile", "different profile named by a different template", "no per-workspace secret override",
		"`untrusted` template may not use a profile with a secret", "enforced at create",
		"`profile` is an optional key of template format 2",
		"separate console write socket for profiles (`console.profiles_socket`)", "one socket per write surface",
		"macOS and Windows stay host-binary only", "container mode is Linux-only", "document it once the gate is met"}
	a2Need(t, "section 7", sec, want...)
	for _, l := range strings.Split(sec, "\n") {
		if strings.HasPrefix(l, "6. ") {
			a2Need(t, "item 6 of section 7", l, "\"macOS and Windows stay host-binary only; container mode is Linux-only; document it once the gate is met.\"")
		}
	}
	n := 0
	for _, l := range strings.Split(sec, "\n") {
		if m := regexp.MustCompile(`^([0-9]+)\. .*\(D92 item ([0-9]+)\)`).FindStringSubmatch(l); m != nil && m[1] == m[2] {
			n++
		}
	}
	if n != 6 {
		t.Errorf("%d decisions marked with their D92 item, want 6", n)
	}
	// the other sections point at the decisions and no longer wait for an answer
	for _, bad := range []string{"unless DESIGN-QUESTION 5", "Six DESIGN-QUESTIONs", "(section 7)."} {
		if strings.Contains(s, bad) {
			t.Errorf("the record still says %q", bad)
		}
	}
	sum := a2Section(t, s, "## 0. Summary")
	a2Need(t, "summary rows 5 and 9", sum, "the choice is D92 item 1", "Decided (D92)")
	if strings.Contains(sec+sum, "DESIGN-QUESTION 5 of this ADR is not yet answered") || strings.Contains(a2Section(t, s, "## 10. As built: HP1 (task #1472)"), "is not yet answered") {
		t.Error("HP1's as-built note still says DESIGN-QUESTION 5 is open")
	}
	a2Need(t, "HP1's as-built note", a2Section(t, s, "## 10. As built: HP1 (task #1472)"), "answered by D92 item 5", "`console.profiles_socket`", "D92 item 4")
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

// Review #1458 (task #1469). P1-1: D91 decided that the console "Add worker" is a real write action; the record must list it as "console via D91", with D91's rules
// and without the old "waits for a decision" sentences.
func TestADR038A2WorkerAddIsConsoleViaD91(t *testing.T) {
	s := a2Text(t)
	a2Need(t, "the record", s, "console via D91 (different-user deployments only), otherwise `cirak worker add`", "**console via D91**", "a real write action", "ADR-040/D87 owner gate",
		"a dedicated 0700 write socket and gate route", "CSRF", "one audit line per step", "the same single-writer rules", "enabled only where the Bridge runs as a different uid than the workers",
		"shown disabled with the reason", "single_user", "the two links and the live login state", "container mode", "restart pending", "the existing restart path with a health check", "never inside the request",
		"`console.workers_socket`", "ADR-031 and ADR-040 amendment", "two independent security reviews", "#1466")
	for _, bad := range []string{"waits for a maintainer decision", "waits for a decision"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record still says %q (D91 decided it)", bad)
		}
	}
	found := false
	for _, r := range a2Rows(a2Section(t, s, "## 3. Terminal-free operation")) {
		if strings.EqualFold(r[0], "Worker add") {
			found = true
			if !strings.Contains(r[2], "console via D91") {
				t.Errorf("the worker add row does not say console via D91: %v", r)
			}
		}
	}
	if !found {
		t.Error("no worker add row")
	}
}

// P2-1: the write sockets are counted with D91's, and DESIGN-QUESTION 5 is a real choice.
func TestADR038A2CountsTheWriteSocketsWithD91AndLeavesTheChoiceToTheMaintainer(t *testing.T) {
	s := a2Text(t)
	a2Need(t, "section 2.2", a2Section(t, s, "## 2. Harness profiles (D90)"), "HP1 adds a fourth", "`console.workers_socket`", "D92 item 5")
	for _, bad := range []string{"HP1 adds a third", "A third console write socket", "a third, dedicated"} {
		if strings.Contains(s, bad) {
			t.Errorf("the record still counts the profiles socket as the third: %q", bad)
		}
	}
	dq := a2Section(t, s, "## 7. Decisions (D92)")
	a2Need(t, "D92 item 5", dq, "5. **A fourth console write socket, or profiles and worker add on one?**", "(a) one socket per surface", "(b) profiles and worker add share", "projects, extensions, workers and profiles")
	a2Need(t, "section 6", a2Section(t, s, "## 6. Threat model rows"), "its own socket (D92 item 5)")
}

// P2-2: whether the rootless container user can read a Bridge-owned secret file is UNVERIFIED and the slices that depend on it do not ship without an answer.
func TestADR038A2SecretFileReadabilityIsAnUnverifiedDependency(t *testing.T) {
	s := a2Text(t)
	for _, id := range []string{"HP2", "HP3"} {
		var cell string
		for _, r := range a2Rows(a2Section(t, s, "## 5. Slices")) {
			if strings.Trim(r[0], "* ") == id && len(r) == 4 {
				cell = r[3]
			}
		}
		a2Need(t, id+"'s does-not-ship cell", cell, "UNVERIFIED", "sub-uid", "0600", "0640", "`cirak-wsx`", "read a Bridge-owned secret file")
	}
	a2Need(t, "section 5", a2Section(t, s, "## 5. Slices"), "Live-check steps these slices need", "docs/runbooks/ADR-038-W7-live-check.md", "next to the probe container of 4.1", "not edited here")
}

// P3-1: the quotes of the authentication page; P3-2: D89's own wording and macOS and Windows; P3-3: acceptance; P3-4: pins of C's four mutants; P3-5: the untrusted consequence.
func TestADR038A2FollowsTheCitedPageAndPinsWhatTheReviewFound(t *testing.T) {
	s := a2Text(t)
	if strings.Contains(s, "prints it once") {
		t.Error("\"prints it once\" is not on the authentication page")
	}
	a2Need(t, "section 2.3", s, "the token prints to the terminal after you approve access in the browser", "`claude auth status --text`", "Sign-in ends", "generates \"a one-year OAuth token\"", "it ranks fifth")
	a2Need(t, "section 1", a2Section(t, s, "## 1. Container mode is the primary target (D89)"), "D84 / A1 row 2", "**macOS and Windows.**", "(they stay host-only)")
	a2Need(t, "section 2.1", s, "`profiles.json` (mode 0600, in a 0700 directory", "(0600, created `O_EXCL|O_NOFOLLOW`")
	a2Need(t, "section 2.5", a2Section(t, s, "## 2. Harness profiles (D90)"), "an untrusted workspace gets no GitHub login and cannot push")
	rows := map[string][]string{}
	for _, r := range a2Rows(a2Section(t, s, "## 5. Slices")) {
		if len(r) == 4 {
			rows[strings.Trim(r[0], "* ")] = r
		}
	}
	if r := rows["HP1"]; len(r) == 4 {
		a2Need(t, "HP1's acceptance", r[2], "30, 7 and 0 days", "`cirak doctor` lines")
	}
	if r := rows["HP2"]; len(r) == 4 {
		a2Need(t, "HP2's acceptance", r[2], "a stale marker")
	}
	a2Need(t, "section 7", a2Section(t, s, "## 7. Decisions (D92)"), "6. **Does D89 change anything on macOS and Windows?**")
}
