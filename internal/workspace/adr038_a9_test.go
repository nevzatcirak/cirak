package workspace

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-038 A9 (task #1859): a docs-only design record. This test pins its shape and its honesty: every fact is marked VERIFIED or UNVERIFIED, the attack table is complete, the
// official quotes and the host experiments it rests on are in it, the code it cites exists, the slices carry an acceptance, the questions stay questions, and no secret-shaped string.

const a9File = "../../docs/adr/ADR-038-A9-the-claude-token-and-a-runs-commands.md"

func a9Text(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(a9File)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func a9Section(t *testing.T, s, heading string) string {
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

func a9Need(t *testing.T, where, s string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(s, w) {
			t.Errorf("%s lacks %q", where, w)
		}
	}
}

func TestADR038A9EveryFactIsMarkedVerifiedOrUnverified(t *testing.T) {
	sec := a9Section(t, a9Text(t), "## 2. Facts")
	rows := 0
	for _, l := range strings.Split(sec, "\n") {
		if !regexp.MustCompile(`^\| F\d+ \|`).MatchString(l) {
			continue
		}
		rows++
		cells := strings.Split(strings.Trim(l, "| "), " | ")
		if len(cells) != 3 {
			t.Errorf("a fact row is not three cells: %.80s", l)
			continue
		}
		if st := cells[2]; !strings.Contains(st, "VERIFIED") {
			t.Errorf("%s has no VERIFIED or UNVERIFIED mark: %s", cells[0], st)
		}
	}
	if rows != 21 {
		t.Errorf("%d fact rows, want 21 (F1 to F21)", rows)
	}
}

func TestADR038A9TheAttackTableIsCompleteAndTheOfficialQuotesAreThere(t *testing.T) {
	s := a9Text(t)
	att := a9Section(t, s, "## 3. The attacks")
	rows := 0
	for _, l := range strings.Split(att, "\n") {
		if regexp.MustCompile(`^\| [a-j] \|`).MatchString(l) {
			rows++
			if n := len(strings.Split(strings.Trim(l, "| "), " | ")); n != 7 {
				t.Errorf("an attack row has %d cells, want 7: %.60s", n, l)
			}
		}
	}
	if rows != 10 {
		t.Errorf("%d attack rows, want 10 (a to j)", rows)
	}
	facts := a9Section(t, s, "## 2. Facts")
	a9Need(t, "section 2", facts,
		"\"strip credentials from the environments of the subprocesses Claude Code starts\"",
		"On Linux, the scrub also runs Bash subprocesses in an isolated PID namespace so they can't read host process environments through `/proc`.",
		"`bubblewrap is required for subprocess env scrubbing and isolation",
		"#50167", "#73786", "#96664",
		"**no Anthropic maintainer confirmed or fixed any of the three**",
		"A `claude -p` run inside a hook or Bash command doesn't inherit `CLAUDE_CODE_OAUTH_TOKEN`, even with the scrub off.",
		"\"a saved claude.ai login remains the active credential\"",
		"\"route requests through Free, Pro, Max, or Ultra plan credentials on behalf of their users\"",
		"\"developers may not collect, store, or intermediate Claude.ai credentials or session tokens\"",
		"`CLAUDE_CODE_SHELL_PREFIX` exists:",
		"so the wrapper must re-evaluate `$1` with a shell, for example `exec bash -c \"$1\"`.",
		"PowerShell hooks and exec-form hooks run without the prefix",
		"`/etc/claude-code/managed-settings.json`",
		"\"Read and Edit deny rules apply to Claude's built-in file tools\"",
		"\"a one-year OAuth token\"", "\"Processes that are not dumpable can not be attached via ptrace(2) PTRACE_ATTACH\"",
		"is reset by the exec", "LD_PRELOAD", "`EACCES`", "ptrace_scope", "**0** (run)", "no container, no daemon, a fake token string")
}

func TestADR038A9TheCodeItCitesExists(t *testing.T) {
	read := func(p string) string {
		b, err := os.ReadFile("../../" + p)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	a9Need(t, "wsrun/run.go", read("internal/workspace/wsrun/run.go"), "ClaudeTokenFile", "ClaudeTokenEnv", "func readToken", "--claude-token-file")
	a9Need(t, "claudecode/state.go", read("internal/adapters/claudecode/state.go"), `i.APIKeySource != "none"`)
	a9Need(t, "egressproxy", read("internal/workspace/egressproxy/proxy.go"), "HTTP CONNECT proxy")
	a9Need(t, "wsrun frames", read("internal/workspace/wsrun/protocol.go"), "FrameData", "FrameEOF")
}

func TestADR038A9TheSlicesCarryAnAcceptanceAndTheQuestionsStayQuestions(t *testing.T) {
	s := a9Text(t)
	rec := a9Section(t, s, "## 5. Recommendation")
	for _, id := range []string{"TH1", "TH2", "TH3", "TH4"} {
		i := strings.Index(rec, "**"+id+" (")
		if i < 0 {
			t.Errorf("no slice %s", id)
			continue
		}
		part := rec[i:]
		if j := strings.Index(part[4:], "\n- **TH"); j >= 0 {
			part = part[:j+4]
		}
		if !strings.Contains(part, "*Acceptance:*") {
			t.Errorf("slice %s has no acceptance", id)
		}
	}
	a9Need(t, "section 5", rec, "**TH1 (S): a shell prefix that needs no namespace", "`cirak-ws-clean`", "`CLAUDE_CODE_SHELL_PREFIX`", "removes a closed list of credential variables", "it never falls back to an unscrubbed shell", "carries it in its `env`", "**PR #1868's `ScrubEnv` must not set `CLAUDE_CODE_SUBPROCESS_ENV_SCRUB` (D123);**", "`abad5bed`", "**TH1 is not credited with closing d until that live check is done.**", "**TH5 (L, blocked): the gateway**", "Do not build the gateway yet", "**UNVERIFIED for the real CLI until each layer's live check is done**")
	dq := a9Section(t, s, "## 7. DESIGN-QUESTIONs")
	a9Need(t, "section 7", dq, "**TH-DQ-1:**", "**TH-DQ-2:**", "**TH-DQ-3:**", "**TH-DQ-4:**", "**TH-DQ-5:**", "`/etc/claude-code/managed-settings.json`, F20, outranking everything", "none is decided here")
	a9Need(t, "the head", s, "# ADR-038 A9: keeping the Claude token away", "Status: **PROPOSED**", "**D119**", "task #1859", "It changes **no D-item**", "**Numbered A9:** A8 is WS-WRITE (D121", "**Corrected by task #1889 (D123):**", "must **not** be set for a run in a workspace")
	for _, gone := range []string{"Already built in PR #1868", "it is the Bridge that sets it", "ADR-038 A8: keeping", "ADR-038 A8: the Claude token", "cheap, adopt**.\n"} {
		if strings.Contains(s, gone) {
			t.Errorf("a withdrawn or wrong statement is back: %q", gone)
		}
	}
	for _, bad := range []string{"sk-ant-", "oat01", "Bearer sk"} {
		if strings.Contains(s, bad) {
			t.Errorf("a secret-shaped string: %q", bad)
		}
	}
}
