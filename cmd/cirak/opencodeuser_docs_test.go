package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-038 Q6 (c): the operator runbook for the separate OpenCode user is documentation of steps nobody has run, so what a test can pin is its honesty and its safety rules:
// every live section says UNVERIFIED, the five choices ADR-038 left open are written as the maintainer's decisions (D71, 2026-12-12, item 1 changed by D102) and no question is left,
// the secrets never meet a command line, the new user is never in cirak-wsx, CONTRACTS names the check as built, and the runbook is the script's runbook (D102): every command, default
// and unit line it states is read back from scripts/ops/opencode-separate-user.sh, so the two cannot drift.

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
		"**writing this document touched no host, user, unit, file mode or network, and no command in it was run on the host.**",
		"`cirak-oc` must **never** be a member",
		"--hostname 127.0.0.1",
		"never `0.0.0.0`",
		"**Do not copy the old user's `auth.json`**",
		"## DESIGN-QUESTION 6, closed by D102",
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
	if strings.Contains(rb, "## Open point arising from the decisions") || !strings.Contains(rb, "`UMask=0007`") || strings.Contains(rb, "UMask=0077\n") {
		t.Error("DESIGN-QUESTION 6 is still open, or the unit's umask is not 0007 (D102 closed it: a default entry replaces the mask in a shared root)")
	}
	di := strings.Index(rb, "## Decisions (maintainer answer D71, 2026-12-12)")
	if di < 0 {
		t.Fatal("the runbook has no decisions section")
	}
	dq := rb[di:]
	for _, n := range []string{
		"1. **The workspace roots are shared by access lists** (**changed by D102**; D71 item 1 said a dedicated group `cirak-ocws` with the setgid bit and no ACLs).",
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
	// D102: the server has no Basic-auth password today and the script keeps it so (its check refuses a password): there is no environment file and no copy of a secret to describe
	for _, bad := range []string{"opencode.env", "BRIDGE_PASSWORD_FILE", "EnvironmentFile=", "cirak-oc/opencode"} {
		if strings.Contains(rb, bad) {
			t.Errorf("the runbook still describes a password copy: %q", bad)
		}
	}
	if !strings.Contains(rb, "no Basic-auth password") {
		t.Error("the runbook does not say that the server has no Basic-auth password and that this stays so")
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
	// the probe table: a row's first cell is the DENIAL, its second the positive CONTROL (row d has none in the script and says so)
	for _, l := range []string{"a", "b", "c"} {
		row := regexp.MustCompile(`(?m)^\| ` + l + ` \| (.+) \| (.+) \|$`).FindStringSubmatch(rb)
		if row == nil || !strings.Contains(row[1], "cannot") || strings.Contains(row[1], "succeeds") || !strings.Contains(row[2], "succeeds") {
			t.Errorf("probe %s: want a denial and a control that succeeds, got %q", l, row)
		}
	}
	if row := regexp.MustCompile(`(?m)^\| d \| (.+) \| (.+) \|$`).FindStringSubmatch(rb); row == nil || !strings.Contains(row[2], "no control in the script") {
		t.Errorf("probe d has no control in the script and must say so: %q", row)
	}
	// D102: access lists, set by the owner of the files, never by root; no group, no setgid, no restart of a user manager
	for _, want := range []string{"`setfacl`", "`u:cirak-oc:---`", "**Root and the roots themselves.**", "runs as the owner of the files", "no shared group", "restarts nothing but the OpenCode server"} {
		if !strings.Contains(rb, want) {
			t.Errorf("section 7 lacks %q", want)
		}
	}
	for _, bad := range []string{"groupadd", "usermod", "chgrp", "chmod g+", "g+s", "gpasswd", "groupdel", "systemctl restart user@", "Option A", "Option G"} {
		if strings.Contains(rb, bad) {
			t.Errorf("the runbook still has %q: D102 replaced the shared group (D71 item 1) by access lists", bad)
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
		"**(1)**", "`cirak-ocws`", "**changed by D102**", "access lists", "`scripts/ops/opencode-separate-user.sh`", "**(2)**", "`cirak-oc`", "nothing under `/etc`", "**(3)**", "**does not read**", "**(4)**", "**no migration**", "**(5)**", "**keeps the warning with exit 1 until H1 is set up**",
		"`result: warnings (exit 1)`", "no acknowledge token", "DESIGN-QUESTION 6", "**closed by D102**", "`0007`"} {
		if !strings.Contains(note, want) {
			t.Errorf("the H1 note lacks %q", want)
		}
	}
}

// D102 (task #1631): the group of D71 item 1 needed the Bridge's and the new user's service managers to restart (review #1156 N1: a process takes a new group only when its manager
// restarts, and the Bridge, the console and every worker run under that manager). Access lists need none of it: the runbook says what stops, and it is the OpenCode server only.
func TestRunbookRestartsNothingButTheOpenCodeServer(t *testing.T) {
	rb := docText(t, "docs/deploy/OPENCODE-SEPARATE-USER.md")
	for _, want := range []string{
		"restarts nothing but the OpenCode server",
		"the Bridge, the console and the workers keep their process ids",
		"inside `tmux` or `screen`",
		"work the server is doing now is lost",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
	for _, bad := range []string{"`systemctl restart user@", "This stops **every** unit of that user", "`grep Groups /proc/<MainPID>/status`", "restart the two managers"} {
		if strings.Contains(rb, bad) {
			t.Errorf("the runbook still says %q: access lists need no manager restart", bad)
		}
	}
}

// D102: the runbook is the script's runbook. What it states about the script is read back from the script, so a change of the script that the text does not follow fails here.
func TestRunbookFollowsTheScript(t *testing.T) {
	rb := docText(t, "docs/deploy/OPENCODE-SEPARATE-USER.md")
	sh := docText(t, "scripts/ops/opencode-separate-user.sh")
	const script = "scripts/ops/opencode-separate-user.sh"
	// every command of the script's case is a command of the runbook, as `script command`
	cs := sh[strings.Index(sh, `case "${1:-check}" in`):]
	cmds := regexp.MustCompile(`(?m)^  ([a-z]+)\)`).FindAllStringSubmatch(cs, -1)
	if len(cmds) != 5 {
		t.Fatalf("the script has %d commands, the runbook is written for 5 (check apply login verify rollback)", len(cmds))
	}
	for _, c := range cmds {
		if !strings.Contains(rb, script+" "+c[1]+"`") && !strings.Contains(rb, script+" "+c[1]+"\n") {
			t.Errorf("the runbook never shows `%s %s`", script, c[1])
		}
	}
	// the defaults the runbook names are the script's
	def := func(name string) string {
		m := regexp.MustCompile(`(?m)^` + name + `=\$\{` + name + `:-"?([^}"]*)"?\}`).FindStringSubmatch(sh)
		if m == nil {
			t.Fatalf("the script no longer sets %s with a default", name)
		}
		return m[1]
	}
	for _, n := range []string{"OLD_USER", "NEW_USER", "SHARED", "PORT", "BIN_DIR"} {
		if v := def(n); !strings.Contains(rb, "`"+v+"`") {
			t.Errorf("the runbook does not name %s's default %q", n, v)
		}
	}
	// the unit the script writes: the runbook shows its lines
	for _, line := range []string{"UMask=0007", "WorkingDirectory=%h", "Environment=OPENCODE_DISABLE_AUTOUPDATE=1", "Restart=on-failure", "NoNewPrivileges=yes", "--hostname 127.0.0.1"} {
		if !strings.Contains(sh, line) {
			t.Errorf("the script no longer writes %q: update the runbook", line)
		}
		if !strings.Contains(rb, line) {
			t.Errorf("the runbook does not show the unit line %q", line)
		}
	}
	// the script is the way: it uses access lists and no group; the runbook's claims about it hold
	// what the runbook says the lists are, read back from the script: the entry on the workspace and the later-entries default, -P on every setfacl, the copy of a file with a second name
	for _, pair := range [][2]string{{`u:$NEW_USER:--x,d:u:$NEW_USER:---`, "`u:cirak-oc:--x`"}, {`u:$NEW_USER:--x,d:u:$NEW_USER:---`, "`d:u:cirak-oc:---`"}, {`setfacl -P -m "u:$NEW_USER:---"`, "`u:cirak-oc:---`"}, {`.h1-later`, "`.h1-later`"}, {`.h1-copy`, "copied to a file of its own"}} {
		if !strings.Contains(sh, pair[0]) {
			t.Errorf("the script no longer has %q, which the runbook states", pair[0])
		}
		if !strings.Contains(rb, pair[1]) {
			t.Errorf("the runbook does not state %q (the script has %q)", pair[1], pair[0])
		}
	}
	for _, m := range regexp.MustCompile(`setfacl -[A-Za-z]+`).FindAllString(sh, -1) {
		if m != "setfacl -P" {
			t.Errorf("the script has %q without -P first: a link would be followed, and the runbook says none is", m)
		}
	}
	for _, want := range []string{"setfacl", "chown -R -P -h --from=", "legacy_tiocsti", "git config --global --add safe.directory"} {
		if !strings.Contains(sh, want) {
			t.Errorf("the script no longer has %q, which the runbook relies on", want)
		}
	}
	for _, bad := range []string{"groupadd", "usermod -aG", "chgrp", "systemctl restart user@"} {
		if strings.Contains(sh, bad) {
			t.Errorf("the script has %q: the runbook says there is no shared group and no manager restart", bad)
		}
	}
	if strings.Contains(sh, "user@$(id -u \"$OLD_USER\")") || strings.Contains(sh, "user@$OLD_UID") {
		t.Error("the script restarts the Bridge's own service manager: the runbook says it does not")
	}
}

// What PR #1605 (review of #1600) said and D102 leaves true stays in the runbook; what the script closes now is gone.
func TestRunbookKeepsWhatIsStillTrueAfterD102(t *testing.T) {
	rb := docText(t, "docs/deploy/OPENCODE-SEPARATE-USER.md")
	for _, want := range []string{"**What is made later in the workspace.**", "`d:u:cirak-oc:---`", "**The shared roots are code the Bridge's user runs.**", "`.git/hooks`", "`core.fsmonitor`", "`core.sshCommand`"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lost %q, which D102 leaves true", want)
		}
	}
	for _, gone := range []string{"**Other entries beside the shared roots.**", "**Everything of the Bridge's home that is world-readable.**", "**A directory made later in the workspace.**"} {
		if strings.Contains(rb, gone) {
			t.Errorf("the runbook still has %q: the script's check and probes close it", gone)
		}
	}
}
