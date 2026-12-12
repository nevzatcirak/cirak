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
	// the Bridge's password file is read AS the Bridge's user and piped into a command run AS the new user: nothing prints it, root writes nothing, and the new file is born owned by its user
	if !regexp.MustCompile(`runuser -u cirak -- cat "\$BRIDGE_PASSWORD_FILE"; \} \| runuser -u cirak-oc -- sh -c 'umask 077;[^']*cat > ~/\.config/cirak-oc/opencode\.env'`).MatchString(rb) {
		t.Error("the password copy is not read as the Bridge's user and written by the new user")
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

// ---- review #1117: the runbook never lets root act inside the OpenCode user's own directories --------------------------------------------------------------------------
//
// /var/lib/cirak-oc belongs to cirak-oc, whose code (an injected OpenCode session, H1's whole threat model) can plant a symbolic link at any path inside it. A command that
// ROOT runs on such a path (a redirect, chown, chmod, install, mkdir, rm, a read) follows the link: root would write a password to /etc/..., hand the target to cirak-oc, or
// delete a file elsewhere. The runbook therefore runs every such step AS the user (`runuser -u cirak-oc -- ...`, or `runuser -u cirak -- ...` to read the Bridge's own file), and
// root only orchestrates. The guard reads every line, strips the quoted strings (what a `sh -c '...'` of the user does is the user's), splits the rest into statements, and
// refuses a root-level statement that names a path INSIDE the home with a writing, permission, ownership or reading verb, or a redirect into it.

var rootVerbOnHome = regexp.MustCompile(`(^|[\s{(])(chown|chmod|install|mkdir|ln|cp|mv|rm|rmdir|tee|touch|truncate|dd|sed|cat|ls|stat|head|tail|less|more|find|tar|rsync|shred)\s[^\n]*/var/lib/cirak-oc/`)
var rootRedirectIntoHome = regexp.MustCompile(`>>?\s*("|')?(/var/lib/cirak-oc/|~|\$HOME)`)

func rootLevelStatements(line string) []string {
	line = regexp.MustCompile(`'[^']*'`).ReplaceAllString(line, "''")
	var out []string
	for _, st := range regexp.MustCompile(`\|\||&&|;|\|`).Split(line, -1) {
		st = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(st), "{("))
		if st == "" || strings.HasPrefix(st, "runuser -u ") {
			continue
		}
		out = append(out, st)
	}
	return out
}

func TestRunbookNeverLetsRootActInsideTheOpenCodeUsersHome(t *testing.T) {
	rb := docText(t, "docs/deploy/OPENCODE-SEPARATE-USER.md")
	for n, line := range strings.Split(rb, "\n") {
		// the prose has inline code: look at each `...` span as a statement too
		var spans []string
		for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(line, -1) {
			spans = append(spans, m[1])
		}
		for _, cand := range append([]string{line}, spans...) {
			for _, st := range rootLevelStatements(cand) {
				if rootVerbOnHome.MatchString(st) || rootRedirectIntoHome.MatchString(st) {
					t.Errorf("line %d: root acts on a path inside /var/lib/cirak-oc (it would follow a link planted by cirak-oc): %q", n+1, strings.TrimSpace(cand))
				}
			}
		}
	}
	// the guard is not vacuous: the two forms the first draft had are caught
	for _, bad := range []string{
		"chown cirak-oc:cirak-oc /var/lib/cirak-oc/.config/cirak-oc/opencode.env",
		"( umask 077; { printf x; cat \"$F\"; } > /var/lib/cirak-oc/.config/cirak-oc/opencode.env )",
		"install -d -m 0700 -o cirak-oc /var/lib/cirak-oc/.config/cirak-oc",
		"rm /var/lib/cirak-oc/.config/cirak-oc/opencode.env",
		"chmod 0700 /var/lib/cirak-oc/.local /var/lib/cirak-oc/.config",
		"cat /var/lib/cirak-oc/.config/cirak-oc/opencode.env",
		"stat -c '%a' /var/lib/cirak-oc/.local/share/opencode",
	} {
		hit := false
		for _, st := range rootLevelStatements(bad) {
			hit = hit || rootVerbOnHome.MatchString(st) || rootRedirectIntoHome.MatchString(st)
		}
		if !hit {
			t.Errorf("the guard does not catch %q", bad)
		}
	}
	for _, ok := range []string{
		"runuser -u cirak-oc -- chmod 0700 ~/.local",
		"{ printf x; runuser -u cirak -- cat \"$F\"; } | runuser -u cirak-oc -- sh -c 'umask 077; cat > ~/.config/cirak-oc/opencode.env'",
		"chmod 0700 /var/lib/cirak-oc",
		"useradd --system --create-home --home-dir /var/lib/cirak-oc cirak-oc",
	} {
		for _, st := range rootLevelStatements(ok) {
			if rootVerbOnHome.MatchString(st) || rootRedirectIntoHome.MatchString(st) {
				t.Errorf("the guard refuses a safe form %q (statement %q)", ok, st)
			}
		}
	}
}

func TestRunbookCitationsAndTheParserLimitsAreStated(t *testing.T) {
	rb := docText(t, "docs/deploy/OPENCODE-SEPARATE-USER.md")
	if strings.Contains(rb, "ADR-033 section 7") || !strings.Contains(rb, "ADR-033 item 2 (the \"same OS user\" residual)") {
		t.Error("the runbook cites ADR-033 section 7 (instruction files) for the same-user residual; it is ADR-033 item 2")
	}
	if strings.Contains(rb, "`docs/deploy/CREDENTIAL_FILES.md` and `docs/QUICKSTART.md` use for the client") || !strings.Contains(rb, "`docs/QUICKSTART.md` (the client's `OPENCODE_SERVER_USERNAME` and `OPENCODE_SERVER_PASSWORD_FILE`)") {
		t.Error("the runbook still says CREDENTIAL_FILES.md names OPENCODE_SERVER_USERNAME")
	}
	for _, want := range []string{"only `127.0.0.1` (and the wildcard `0.0.0.0`)", "no IPv4-mapped listener", "little-endian", "fails open", "check was not made"} {
		if !strings.Contains(rb, want) {
			t.Errorf("section 10 does not state the parser limit %q", want)
		}
	}
	// the probe table: row d's first cell is the DENIAL, its second the positive CONTROL
	row := regexp.MustCompile(`(?m)^\| d \| (.+) \| (.+) \|$`).FindStringSubmatch(rb)
	if row == nil || !strings.Contains(row[1], "Permission denied") || strings.Contains(row[1], "succeeds") || !strings.Contains(row[2], "succeeds") {
		t.Errorf("probe d: denial %q, control %q", row[1:], "")
	}
	// root over the shared roots: no link followed, and said why
	for _, want := range []string{"`chgrp -R -P cirak-ocws <root>`", "`setfacl -R -P -m u:cirak-oc:rwX <root>`", "**Root and the roots themselves.**", "before the server first starts"} {
		if !strings.Contains(rb, want) {
			t.Errorf("section 7 lacks %q", want)
		}
	}
	// the open questions: the doctor's exit status is DQ 5, with the options and no decision
	for _, want := range []string{"DESIGN-QUESTION 1 to 5", "5. **Exit status of `cirak doctor`", "(a) keep it", "(b) a `doctor.acknowledge` token", "(c) `ok`/UNVERIFIED until H1 is merged"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
}
