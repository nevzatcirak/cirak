package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-038 Q6 (c): the operator runbook for the separate OpenCode user is documentation of steps nobody has run, so what a test can pin is its honesty and its safety rules:
// every live section says UNVERIFIED, the five choices ADR-038 left open are written as the maintainer's decisions (D71, 2026-12-12) and no question is left, the secrets never
// meet a command line, the new user is never in cirak-wsx, and CONTRACTS names the check as built.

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
		"## Decisions (maintainer answer D71, 2026-12-12)",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
	// D71: the five choices are decided; the runbook says what was decided and keeps no question
	for _, bad := range []string{"DESIGN-QUESTION 1", "DESIGN-QUESTION 2", "DESIGN-QUESTION 3", "DESIGN-QUESTION 4", "DESIGN-QUESTION 5"} {
		if strings.Contains(rb, bad) {
			t.Errorf("the runbook still holds %q: D71 answered the five", bad)
		}
	}
	if !strings.Contains(rb, "## Open point arising from the decisions (DESIGN-QUESTION 6)") || !strings.Contains(rb, "`UMask=0007`") || strings.Contains(rb, "UMask=0077\n") {
		t.Error("the one open point (the unit's umask under a shared group) is missing or the unit still sets 0077")
	}
	di := strings.Index(rb, "## Decisions (maintainer answer D71, 2026-12-12)")
	if di < 0 {
		t.Fatal("the runbook has no decisions section")
	}
	dq := rb[di:]
	for _, n := range []string{
		"1. **The workspace root is shared by a group.** A dedicated group `cirak-ocws`, with the setgid bit on the shared workspace root; no ACLs.",
		"2. **The user is `cirak-oc`, run by a lingering systemd user unit.** Nothing is written under `/etc` by Cirak.",
		"3. **The doctor does not read the new user's OpenCode data.** The runbook's `stat` step (section 4) is the check.",
		"4. **No migration.** The new user starts clean; the old OpenCode database stays where it is, as the backup.",
		"5. **`cirak doctor` keeps the warning, with exit 1, until H1 is set up** (option (a))",
	} {
		if !strings.Contains(dq, n) {
			t.Errorf("the decisions lack %q", n)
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
	for _, want := range []string{"/proc/net/tcp", "/proc/net/tcp6", "A warning, never a refusal", "docs/deploy/OPENCODE-SEPARATE-USER.md", "uid", "2 MiB", "nothing executed", "proves nothing about file access",
		"`result: warnings (exit 1)`", "until the server runs as another user", "D71"} {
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

// Review #1128 N1: the guard had blind spots (five of six probes passed). It now (1) strips a quoted payload ONLY after `runuser -u cirak-oc -- sh -c` or `runuser -u cirak -- sh -c`
// (what such a shell does is the user's); a root's own `sh -c '...'` is read, quotes and all; (2) skips a statement only when it starts with `runuser -u cirak-oc ` or `runuser -u cirak `
// (`runuser -u root` is root); (3) knows chgrp, setfacl, getfacl, cd and the `~cirak-oc` spelling of the home.
var rootVerbOnHome = regexp.MustCompile(`(^|[\s{(])(chown|chgrp|chmod|install|mkdir|ln|cp|mv|rm|rmdir|tee|touch|truncate|dd|sed|cat|ls|stat|head|tail|less|more|find|tar|rsync|shred|setfacl|getfacl|cd|pushd)\s[^\n]*(/var/lib/cirak-oc/|~cirak-oc)`)
var rootRedirectIntoHome = regexp.MustCompile(`>>?\s*("|')?(/var/lib/cirak-oc/|~cirak-oc|~|\$HOME)`)
var userShellPayload = regexp.MustCompile(`runuser -u (cirak-oc|cirak) -- sh -c '[^']*'`)

func rootLevelStatements(line string) []string {
	line = userShellPayload.ReplaceAllString(line, "runuser -u USER -- sh -c ''")
	line = strings.NewReplacer("'", " ", `"`, " ").Replace(line) // a root's own quoted text is still root's: keep its words, drop the quote characters
	var out []string
	for _, st := range regexp.MustCompile(`\|\||&&|;|\|`).Split(line, -1) {
		st = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(st), "{("))
		if st == "" {
			continue
		}
		out = append(out, st)
	}
	return out
}

// guardViolates is the guard's decision for one candidate: does a statement of it make ROOT act inside the OpenCode user's home? isCode says the candidate is
// code (a fenced block line, or an inline span with a space in it), where ANY use of a path inside the home is refused whatever the verb (review #1156 N4: the verb
// list was open: `echo ... | xargs rm`, `chattr +i`, `dd of=`, `mount --bind`); in prose only the verb rule applies (a sentence may name the home). In both, a REDIRECT whose target is
// inside the home (or `~`, or `$HOME`) is refused, **also in a statement that starts with `runuser -u cirak-oc|cirak`**: the user's command is the user's, but root's shell opens
// the redirect (review #1156 N2: `runuser -u cirak-oc -- true > /var/lib/cirak-oc/x`; a `<` input is opened by root too).
var homeInside = regexp.MustCompile(`(/var/lib/cirak-oc/|~cirak-oc/)`)
var homeDirChange = regexp.MustCompile(`(^|[\s{(])(cd|pushd)\s+(/var/lib/cirak-oc|~cirak-oc)(\s|$)`)
var placeholder = regexp.MustCompile(`<[A-Za-z][A-Za-z0-9_-]*>`)
var redirectOp = regexp.MustCompile(`(?:&>>?|[0-9]*>>?|<)\s*(\S+)`)

func redirectIntoHome(st string) bool {
	st = placeholder.ReplaceAllString(st, "PLACEHOLDER")
	for _, m := range redirectOp.FindAllStringSubmatch(st, -1) {
		tgt := m[1]
		if homeInside.MatchString(tgt) || strings.HasPrefix(tgt, "~cirak-oc") || strings.HasPrefix(tgt, "~") && m[0][0] != '<' || strings.HasPrefix(tgt, "$HOME") {
			return true
		}
	}
	return false
}

func guardViolates(cand string, isCode bool) bool {
	for _, st := range rootLevelStatements(cand) {
		if redirectIntoHome(st) || rootRedirectIntoHome.MatchString(st) {
			return true
		}
		if exemptStatement(st) {
			continue
		}
		if rootVerbOnHome.MatchString(st) || homeDirChange.MatchString(st) || isCode && homeInside.MatchString(st) {
			return true
		}
	}
	return false
}

func exemptStatement(st string) bool {
	return strings.HasPrefix(st, "runuser -u cirak-oc ") || strings.HasPrefix(st, "runuser -u cirak ") || strings.HasPrefix(st, "runuser -u USER ")
}

func TestRunbookNeverLetsRootActInsideTheOpenCodeUsersHome(t *testing.T) {
	rb := docText(t, "docs/deploy/OPENCODE-SEPARATE-USER.md")
	inFence := false
	for n, line := range strings.Split(rb, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		type cand struct {
			text   string
			isCode bool
		}
		cands := []cand{{line, inFence}}
		if !inFence {
			// the prose has inline code: each `...` span with a space in it is a statement too (a span without one only names a path)
			for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(line, -1) {
				cands = append(cands, cand{m[1], strings.Contains(m[1], " ")})
			}
		}
		for _, c := range cands {
			if guardViolates(c.text, c.isCode) {
				t.Errorf("line %d: root acts on a path inside /var/lib/cirak-oc (it would follow a link planted by cirak-oc): %q", n+1, strings.TrimSpace(c.text))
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
		// review #1128 N1: the five forms that passed the first guard
		"sh -c 'umask 077; cat \"$F\" > /var/lib/cirak-oc/.config/cirak-oc/opencode.env'",
		"cd /var/lib/cirak-oc/.config/cirak-oc && cat \"$F\" > opencode.env",
		"chgrp cirak-oc /var/lib/cirak-oc/.config/cirak-oc/opencode.env",
		"chown cirak-oc ~cirak-oc/.config/cirak-oc/opencode.env",
		"setfacl -m u:cirak-oc:rw /var/lib/cirak-oc/.config/cirak-oc/opencode.env",
		"runuser -u root -- chown cirak-oc /var/lib/cirak-oc/.config/x",
		// review #1156 N2: the user's command is the user's, but the REDIRECT of a statement that starts with runuser is opened by root's shell
		"runuser -u cirak-oc -- true > /var/lib/cirak-oc/.config/x",
		"runuser -u cirak-oc -- sh -c 'id' > /var/lib/cirak-oc/.config/x",
		"runuser -u cirak -- cat \"$F\" >> /var/lib/cirak-oc/.config/cirak-oc/opencode.env",
		"runuser -u cirak-oc -- id &> /var/lib/cirak-oc/.config/x",
		"runuser -u cirak-oc -- id 2> /var/lib/cirak-oc/.config/x",
		"runuser -u cirak-oc -- sh -c 'id' > \"/var/lib/cirak-oc/.config/x\"",
		"runuser -u cirak-oc -- cat < /var/lib/cirak-oc/.config/cirak-oc/opencode.env", // root opens the input: a link there leaks any file root can read
		// review #1156 N4: the verb list is open, so any use of a path inside the home by root is refused whatever the verb
		"echo /var/lib/cirak-oc/x | xargs rm",
		"chattr +i /var/lib/cirak-oc/x",
		"dd if=/dev/zero of=/var/lib/cirak-oc/.config/x",
		"mount --bind /var/lib/cirak-oc/data /mnt",
		"ln -s /etc/shadow ~cirak-oc/.config/cirak-oc/x",
	} {
		if !guardViolates(bad, true) {
			t.Errorf("the guard does not catch %q (as code)", bad)
		}
	}
	for _, ok := range []string{
		"runuser -u cirak-oc -- chmod 0700 ~/.local",
		"{ printf x; runuser -u cirak -- cat \"$F\"; } | runuser -u cirak-oc -- sh -c 'umask 077; cat > ~/.config/cirak-oc/opencode.env'",
		"chmod 0700 /var/lib/cirak-oc",
		"useradd --system --create-home --home-dir /var/lib/cirak-oc cirak-oc",
		// the safe forms the new rules must keep: a redirect target outside the home, the user's own arguments and payloads
		"runuser -u cirak-oc -- sh -c 'umask 022; mkdir -p ~/.config/systemd/user; cat > ~/.config/systemd/user/opencode.service' < opencode.service",
		"runuser -u cirak-oc -- stat -c '%a %n' ~/.local/share/opencode/opencode.db",
		"runuser -u cirak-oc -- sh -c ': > <state>/.h1-probe' > /tmp/out",
		"runuser -u cirak -- test -r <root>/.h1-probe",
	} {
		if guardViolates(ok, true) {
			t.Errorf("the guard refuses a safe form %q (as code)", ok)
		}
		if guardViolates(ok, false) {
			t.Errorf("the guard refuses a safe form %q (as prose)", ok)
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
	for _, want := range []string{"`chgrp -R -P cirak-ocws <root>`", "`find <root> -type d -exec chmod g+s {} +`", "**Root and the roots themselves.**", "before the server first starts"} {
		if !strings.Contains(rb, want) {
			t.Errorf("section 7 lacks %q", want)
		}
	}
	// D71 DQ1: no ACLs anywhere (review #1128 N2, the rollback's setfacl without -P, goes with them)
	for _, bad := range []string{"setfacl", "getfacl", "Option A", "Option G"} {
		if strings.Contains(rb, bad) {
			t.Errorf("the runbook still has %q: the shared root is a group, with no ACLs (D71 DQ1)", bad)
		}
	}
	// D71 DQ5 (a): the exit status stays 1 until the server runs as another user; the other two options are gone
	for _, want := range []string{"`result: warnings (exit 1)`", "until the server runs as another user"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q (D71 DQ5 a)", want)
		}
	}
	for _, bad := range []string{"(b) a `doctor.acknowledge` token", "(c) `ok`/UNVERIFIED until H1 is merged"} {
		if strings.Contains(rb, bad) {
			t.Errorf("the runbook still offers %q", bad)
		}
	}
}

// ADR-038 section 12: H1 as built records what was built, what was not, the five decisions of D71 and the one open point.
func TestADR038H1AsBuiltRecordsTheDecisions(t *testing.T) {
	a := docText(t, "docs/adr/ADR-038-workspace-providers.md")
	i := strings.Index(a, "**As built (H1, tasks #1116 and #1153).**")
	if i < 0 {
		t.Fatal("ADR-038 lacks the H1 as-built note")
	}
	note := a[i:]
	if j := strings.Index(note, "\n## "); j >= 0 {
		note = note[:j]
	}
	for _, want := range []string{"A **warning and a runbook, nothing more.**", "UNVERIFIED on a live host", "**Not built:**", "D71, 2026-12-12",
		"**(1)**", "`cirak-ocws`", "**no ACLs**", "**(2)**", "`cirak-oc`", "nothing under `/etc`", "**(3)**", "**does not read**", "**(4)**", "**no migration**", "**(5)**", "**keeps the warning with exit 1 until H1 is set up**",
		"`result: warnings (exit 1)`", "no acknowledge token", "DESIGN-QUESTION 6", "`0007`", "`0077`"} {
		if !strings.Contains(note, want) {
			t.Errorf("the H1 note lacks %q", want)
		}
	}
}

// Review #1156 N1 and N3: a group added with usermod -aG is not seen by a process whose parent is a running `systemd --user` manager (the manager cannot change its own
// groups and its children inherit them), so the runbook restarts both user managers, says what that stops, checks the group the process really has, and orders it:
// usermod, manager restarts, check, probe (d). Section 5 sends the operator to section 7 first.
func TestRunbookRestartsTheUserManagersAfterTheGroupChange(t *testing.T) {
	rb := docText(t, "docs/deploy/OPENCODE-SEPARATE-USER.md")
	for _, want := range []string{
		"`systemctl restart user@$(id -u cirak-oc).service`", "`systemctl restart user@$(id -u cirak).service`",
		"This stops **every** unit of that user", "`grep Groups /proc/<MainPID>/status`", "group ids only",
		"usermod`, then the manager restarts, then the check, then probe (d)",
		"only when that user's `systemd --user` manager restarts",
		"**Run section 7 first**",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
	for _, bad := range []string{"restart the Bridge (`cirak restart`) and the new user's server after this", "picks up a group added with `usermod -aG` only when it restarts"} {
		if strings.Contains(rb, bad) {
			t.Errorf("the runbook still says %q: a service restart does not renew the groups of its user manager", bad)
		}
	}
	// the order in the text: the usermod line comes before the manager restarts, which come before the group check and probe (d)
	i, j, k := strings.Index(rb, "`usermod -aG cirak-ocws cirak`"), strings.Index(rb, "`systemctl restart user@$(id -u cirak-oc).service`"), strings.Index(rb, "`grep Groups /proc/<MainPID>/status`")
	if !(i >= 0 && j > i && k > j) {
		t.Errorf("order: usermod at %d, the manager restarts at %d, the group check at %d", i, j, k)
	}
}
