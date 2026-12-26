package workspace

import (
	"os"
	"strings"
	"testing"
)

// Task #1937 (ADR-042): the record of workspaces on several machines. A record only: these pins keep its facts, its refusals and its questions from being edited away.

func adr042(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/adr/ADR-042-workspaces-on-several-machines.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func adr042Need(t *testing.T, where, s string, words ...string) {
	t.Helper()
	for _, w := range words {
		if !strings.Contains(s, w) {
			t.Errorf("%s lacks %q", where, w)
		}
	}
}

func adr042Section(t *testing.T, s, heading string) string {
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

func TestADR042TheRecordHasItsSectionsAndChangesNoDItem(t *testing.T) {
	s := adr042(t)
	adr042Need(t, "the head", s, "# ADR-042: Workspaces on several machines", "Status: **PROPOSED**", "task #1937", "**no code, nothing built**", "D131", "D128", "D129", "D130", "It changes **no D-item**")
	for _, h := range []string{"## 1.", "## 2. Facts", "## 3. The machine agent", "## 4. Where a workspace lives", "## 5. A machine that sleeps", "## 6. Secrets", "## 7. Platforms", "## 8. Limits", "## 9. The seam for several users", "## 10. Compared honestly", "## 11. Slices", "## 12. DESIGN-QUESTIONs"} {
		if !strings.Contains(s, "\n"+h) {
			t.Errorf("no section %q", h)
		}
	}
	// every fact row is marked
	facts := adr042Section(t, s, "## 2. Facts")
	for _, row := range strings.Split(facts, "\n") {
		if strings.HasPrefix(row, "| F") && !strings.Contains(row, "**VERIFIED**") && !strings.Contains(row, "**UNVERIFIED**") {
			t.Errorf("a fact row is not marked: %.60s", row)
		}
	}
}

func TestADR042TheLinkIsOutboundClosedAndNeverTheDockerSocket(t *testing.T) {
	s := adr042(t)
	agent := adr042Section(t, s, "## 3. The machine agent")
	adr042Need(t, "section 3", agent, "`cirak machine join <server> --code <code>`", "one HTTPS connection, HTTP/2, on port 443, opened by the machine", "**separate** host name and port",
		"one-time code", "valid 10 minutes", "usable once", "Ed25519", "TLS channel binding", "rotates over the link every 30 days", "**revokes** one",
		"**There is no frame that means \"run this", "the Docker socket is never exposed, forwarded or mentioned on the link", "builds the command line itself",
		"**The machine's own policy is the ceiling.**", "What a compromised central Cirak can do to a machine", "What a compromised machine can do to Cirak and to other machines",
		"the server never forwards a request from one machine to another", "`workspace id -> machine id`", "`Spec.Root` stays the server's path")
}

func TestADR042SecretsGoOnlyToAllowedMachinesByFrameInMemory(t *testing.T) {
	s := adr042(t)
	adr042Need(t, "section 6", adr042Section(t, s, "## 6. Secrets"), "per profile", "The default is the server only", "only to machines allowed for that profile", "by frame at the moment a run starts", "in memory", "never written to the machine's disk")
	adr042Need(t, "section 5", adr042Section(t, s, "## 5. A machine that sleeps"), "`unreachable`", "**not** `stopped`", "**UNKNOWN_OUTCOME**", "the session's **guard**", "`resume <run id> since <byte offset>`", "run **by the machine's agent**")
}

func TestADR042SeveralUsersAreRefusedUntilFiveConditionsAndTheTermsAreQuoted(t *testing.T) {
	s := adr042(t)
	users := adr042Section(t, s, "## 9. The seam for several users")
	adr042Need(t, "section 9", users, "Slice **M0**", "`owner`", "`OwnerOf`", "`owners_not_supported`", "**Isolation.**", "**Quota.**", "**Identity.**", "**Audit.**", "**Secrets.**", "refused at start",
		"per-person tokens only", "a login per person", "not a legal reading")
	facts := adr042Section(t, s, "## 2. Facts")
	adr042Need(t, "the quotes", facts, "You may not share your Account login information, Anthropic API key, or Account credentials with anyone else", "or make your Account available to anyone else.",
		"developers may not collect, store, or intermediate Claude.ai credentials or session tokens", "Your login may only be used by one person", "not on the page I read", "Always free for personal use")
}

func TestADR042TheComparisonNamesWhatIsBorrowedAndTheQuestionsStayQuestions(t *testing.T) {
	s := adr042(t)
	cmp := adr042Section(t, s, "## 10. Compared honestly")
	for _, w := range []string{"A Docker context over SSH", "Kubernetes with nodes at home", "GitHub's self-hosted runner", "Coder's provisioners and agents", "What we borrow"} {
		adr042Need(t, "section 10", cmp, w)
	}
	adr042Need(t, "section 7", adr042Section(t, s, "## 7. Platforms"), "**Recommendation: the machine agent always runs on Linux.**", "inside a Linux virtual machine on macOS", "inside a WSL2 distribution on Windows", "`daemon_not_rootless`", "**UNVERIFIED, to be probed in the macOS slice:**")
	adr042Need(t, "section 11", adr042Section(t, s, "## 11. Slices"), "**M0 (no link): the owner seam**", "**M1: one second Linux machine, tested on the server itself.**", "**M3: the Mac**", "**M4: Windows through WSL2.**", "**M5 (not before the five conditions of section 9):**", "nothing is built before the maintainer records the D-item")
	qs := adr042Section(t, s, "## 12. DESIGN-QUESTIONs")
	adr042Need(t, "section 12", qs, "**DQ-1:", "**DQ-2:", "**DQ-3:", "**DQ-4:", "*Recommendation:*")
	if n := strings.Count(qs, "**DQ-"); n != 4 {
		t.Errorf("%d questions, want 4 (few, in plain words)", n)
	}
	for _, bad := range []string{"sk-ant-", "oat01", "Bearer sk"} {
		if strings.Contains(s, bad) {
			t.Errorf("a secret-shaped string: %q", bad)
		}
	}
}
