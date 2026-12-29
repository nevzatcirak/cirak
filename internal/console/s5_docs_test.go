package console

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// ADR-031 slice S5: docs/internal/CONSOLE.md is the operator runbook (moved from docs/deploy by task 2354; the user guide is there now). These tests keep it honest: the acceptance checklist is
// complete, nothing claims the OpenCode attach form is verified, the unverified code-server flags stay marked, the proxy and
// forward-auth settings are a prepared change only, and no secret value is written in it.

func readDoc(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + rel)
	if err != nil {
		t.Fatalf("%s: %v", rel, err)
	}
	return string(b)
}

func sentences(doc string) []string {
	var out []string
	for _, para := range regexp.MustCompile(`\n\s*\n`).Split(doc, -1) {
		para = strings.Join(strings.Fields(para), " ")
		for _, s := range regexp.MustCompile(`(?:[.!?])\s+`).Split(para, -1) {
			out = append(out, s)
		}
	}
	return out
}

func TestConsoleRunbookHasTheAcceptanceChecklistAndTheKeys(t *testing.T) {
	doc := readDoc(t, "docs/internal/CONSOLE.md")
	for _, h := range []string{"## Configuration keys", "## Prepared change", "## Deep link", "## Terminal commands", "## Acceptance checklist"} {
		if !strings.Contains(doc, h) {
			t.Errorf("the runbook lacks the section %q", h)
		}
	}
	for i := 1; i <= 10; i++ {
		if !regexp.MustCompile(`(?m)^\| ` + regexp.QuoteMeta(itoa(i)) + ` \|`).MatchString(doc) {
			t.Errorf("the acceptance checklist has no row %d", i)
		}
	}
	for _, status := range []string{"`401`", "`403`", "`405`", "`404`", "`400`", "`200`"} {
		if !strings.Contains(doc, status) {
			t.Errorf("the checklist never names the status %s", status)
		}
	}
	for _, k := range []string{"console.code_url", "console.code_hosts", "CIRAK_CONSOLE_CODE_URL", "CIRAK_CONSOLE_CODE_HOSTS", "console.listen", "console.gate_secret_file", "console.allowed_identities", "X-Cirak-Console-Gate", "X-Auth-Request-User"} {
		if !strings.Contains(doc, k) {
			t.Errorf("the runbook does not mention %s", k)
		}
	}
	if !strings.Contains(doc, "MFA") {
		t.Error("the runbook does not state the MFA precondition (D43)")
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

// no sentence claims the OpenCode attach form is verified: every sentence that names `attach` says UNVERIFIED (or that it was
// not checked), and the runbook says UNVERIFIED at least once.
func TestConsoleRunbookNeverClaimsTheOpenCodeAttachFormIsVerified(t *testing.T) {
	doc := readDoc(t, "docs/internal/CONSOLE.md")
	n := 0
	// a paragraph (or list item) that names the attach form must say it is unverified; no sentence may claim it is verified
	for _, para := range regexp.MustCompile(`\n\s*\n|\n- `).Split(doc, -1) {
		para = strings.Join(strings.Fields(para), " ")
		low := strings.ToLower(para)
		if !strings.Contains(low, "attach") {
			continue
		}
		n++
		if !strings.Contains(para, "UNVERIFIED") && !strings.Contains(low, "not checked") && !strings.Contains(low, "not verified") {
			t.Errorf("a paragraph names the attach form without saying it is unverified: %q", para)
		}
	}
	for _, s := range sentences(doc) {
		low := strings.ToLower(s)
		if strings.Contains(low, "attach") && regexp.MustCompile(`(?i)\b(is|was|been|are) verified\b|\bverified (in|against|by|on)\b`).MatchString(s) && !strings.Contains(s, "UNVERIFIED") && !strings.Contains(low, "not verified") {
			t.Errorf("a sentence claims the attach form is verified: %q", s)
		}
	}
	if n == 0 {
		t.Error("the runbook never mentions the OpenCode attach form")
	}
}

func TestConsoleRunbookDocumentsTheResumeWarningAndTheUnverifiedFlags(t *testing.T) {
	doc := readDoc(t, "docs/internal/CONSOLE.md")
	i := strings.Index(doc, "claude --resume")
	if i < 0 {
		t.Fatal("the runbook does not show claude --resume")
	}
	win := doc[max(0, i-500):min(len(doc), i+700)]
	if !strings.Contains(strings.ToLower(win), "do not resume") {
		t.Error("the do-not-resume-concurrently sentence (ADR-021 D14 Q1) is not next to claude --resume")
	}
	for _, flag := range []string{"--disable-update-check", "--disable-file-uploads", "--disable-workspace-trust"} {
		j := strings.Index(doc, flag)
		if j < 0 {
			t.Errorf("the runbook does not mention %s (it must say it was not found in the documentation)", flag)
			continue
		}
		w := doc[max(0, j-300):min(len(doc), j+400)]
		if !strings.Contains(w, "not found") || !strings.Contains(w, "code-server --help") {
			t.Errorf("%s is not marked as not found / to be checked with code-server --help", flag)
		}
	}
	for _, s := range sentences(doc) {
		if strings.Contains(s, "--auth none") {
			low := strings.ToLower(s)
			if !strings.Contains(low, "not") && !strings.Contains(low, "never") && !strings.Contains(low, "against") {
				t.Errorf("a sentence mentions --auth none without refusing it: %q", s)
			}
		}
	}
	flat := strings.ToLower(strings.Join(strings.Fields(doc), " "))
	if !strings.Contains(flat, "do not disable workspace trust") && !strings.Contains(flat, "do **not** disable") {
		t.Error("the runbook does not say not to disable Workspace Trust")
	}
}

func TestConsoleRunbookIsAPreparedChangeAndHoldsNoSecret(t *testing.T) {
	doc := readDoc(t, "docs/internal/CONSOLE.md")
	if !strings.Contains(doc, "prepared change") || !strings.Contains(strings.ToLower(doc), "no host, proxy or dns change") {
		t.Error("the runbook does not say that the proxy, forward-auth and DNS settings are a prepared change only")
	}
	for _, flag := range []string{"--cookie-samesite=lax", "--cookie-httponly=true", "--cookie-secure=true", "__Host-", "--authenticated-emails-file", "--reverse-proxy", "--trusted-proxy-ip"} {
		if !strings.Contains(doc, flag) {
			t.Errorf("the prepared change does not name %s", flag)
		}
	}
	for _, bad := range []string{`(?i)hashed-password:\s*\S*\$argon2`, `\$argon2[a-z]*\$`, `-----BEGIN [A-Z ]*PRIVATE KEY`, `(?i)X-Cirak-Console-Gate:\s*[A-Za-z0-9+/=_-]{16,}`, `(?i)(ghp_|sk-ant-|AKIA)[A-Za-z0-9]{8,}`, `(?i)client[-_]secret[=:]\s*[A-Za-z0-9]{12,}`} {
		if regexp.MustCompile(bad).MatchString(doc) {
			t.Errorf("the runbook holds something that looks like a secret value (%s)", bad)
		}
	}
}

func TestReadmeAndContractsPointAtTheConsoleRunbookAndKeys(t *testing.T) {
	if !strings.Contains(readDoc(t, "README.md"), "docs/deploy/CONSOLE.md") {
		t.Error("README.md does not point at docs/deploy/CONSOLE.md")
	}
	c := readDoc(t, "docs/CONTRACTS.md")
	for _, k := range []string{"console.code_url", "console.code_hosts", "docs/deploy/CONSOLE.md"} {
		if !strings.Contains(c, k) {
			t.Errorf("docs/CONTRACTS.md does not mention %s", k)
		}
	}
}
