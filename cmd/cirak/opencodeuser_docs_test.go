package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-038 Q6 (c): the operator runbook for the separate OpenCode user is documentation of steps nobody has run, so what a test can pin is its honesty and its safety rules:
// every live section says UNVERIFIED, the choices ADR-038 leaves open are DESIGN-QUESTIONs and not decisions, the secrets never meet a command line, the new user is
// never in cirak-wsx, and CONTRACTS names the check as built.

func docText(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + rel)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestOpenCodeSeparateUserRunbookIsHonestAndSafe(t *testing.T) {
	rb := docText(t, "docs/deploy/OPENCODE-SEPARATE-USER.md")
	// every numbered live section (2 to 9) says UNVERIFIED in its own text
	secs := regexp.MustCompile(`(?m)^## (\d+)\. `).FindAllStringSubmatchIndex(rb, -1)
	if len(secs) < 10 {
		t.Fatalf("expected the numbered sections 0 to 10, found %d", len(secs))
	}
	for i, m := range secs {
		end := len(rb)
		if i+1 < len(secs) {
			end = secs[i+1][0]
		}
		num := rb[m[2]:m[3]]
		if num >= "2" && num <= "9" && len(num) == 1 && !strings.Contains(rb[m[0]:end], "UNVERIFIED") {
			t.Errorf("section %s does not say UNVERIFIED:\n%s", num, rb[m[0]:end])
		}
	}
	for _, want := range []string{
		"Every live step below is UNVERIFIED.",
		"**no host, user, unit, file mode or network was touched, and no command here was run.**",
		"`cirak-oc` must **never** be a member",
		"--hostname 127.0.0.1",
		"never `0.0.0.0`",
		"**Do not copy the old user's `auth.json`**",
		"A probe that lacks its control fails the slice",
		"## DESIGN-QUESTIONs (maintainer)",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
	// the four open choices are questions, each numbered
	dq := rb[strings.Index(rb, "## DESIGN-QUESTIONs (maintainer)"):]
	for _, n := range []string{"1. **How is the workspace root shared", "2. **The new user's name", "3. **The OpenCode data check", "4. **Existing OpenCode sessions"} {
		if !strings.Contains(dq, n) {
			t.Errorf("DESIGN-QUESTIONs lack %q", n)
		}
	}
	// the safety rules: no shell trace, no world-writable grant, no secret printed or on a command line
	for _, bad := range []string{"set -x", "chmod 777", "chmod -R 777", "o+w", "a+w", "docker.sock", "--password", "OPENCODE_SERVER_PASSWORD=$", "echo $", "cat <state", "-G cirak-wsx", "cirak-wsx cirak-oc"} {
		if strings.Contains(rb, bad) {
			t.Errorf("the runbook contains %q", bad)
		}
	}
	// the one place that reads the password file does not print it: its output goes into the file
	if !regexp.MustCompile(`cat "\$BRIDGE_PASSWORD_FILE"; \} > `).MatchString(rb) {
		t.Error("the password copy does not redirect the file's content into the private file")
	}
	// each probe row has a denial AND a control: five rows a to e with three cells
	rows := regexp.MustCompile(`(?m)^\| ([a-e]) \| .+ \| .+ \|$`).FindAllString(rb, -1)
	if len(rows) != 5 {
		t.Errorf("the probe table has %d rows, want 5 (a to e)", len(rows))
	}
}

func TestContractsNamesTheOpenCodeUserCheck(t *testing.T) {
	c := docText(t, "docs/CONTRACTS.md")
	i := strings.Index(c, "**The OpenCode user check (ADR-038 Q6 (c), slice H1).**")
	if i < 0 {
		t.Fatal("CONTRACTS does not describe the OpenCode user check")
	}
	para := c[i:]
	if j := strings.Index(para[10:], "\n- **"); j >= 0 {
		para = para[:j+10]
	}
	for _, want := range []string{"/proc/net/tcp", "/proc/net/tcp6", "A warning, never a refusal", "docs/deploy/OPENCODE-SEPARATE-USER.md", "uid", "2 MiB", "nothing executed", "proves nothing about file access"} {
		if !strings.Contains(para, want) {
			t.Errorf("the CONTRACTS paragraph lacks %q", want)
		}
	}
}
