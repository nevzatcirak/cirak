package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// ADR-038 Q6 (c): the operator runbook for the separate OpenCode user is documentation of steps nobody has run, so what a test can pin is its honesty and its safety rules:
// every live section says UNVERIFIED, the five choices ADR-038 left open are written as the maintainer's decisions (D71, 2026-12-12, item 1 changed by D102) and no question is left,
// the secrets never meet a command line, the new user is never in cirak-wsx, CONTRACTS names the check as built, and the runbook is the script's runbook (D102).
// What keeps the two from drifting is what TestRunbookFollowsTheScript and TestRunbookPinsTheScriptsOrderRefusalsAndWayBack read back from
// scripts/ops/opencode-separate-user.sh, and only that: the commands, the defaults, the unit block (both ways, line by line), the order of apply, the refusals of check, the
// way back of the cut-over, what rollback drops, and the positive control of every probe. A line of the script outside those is not pinned, and nothing here proves the
// prose around a pinned fact is still right.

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
	// the unit the script writes, both ways: every line of the script's heredoc is in the runbook's block and every line of the runbook's block is in the heredoc
	scriptUnit, runbookUnit := heredocUnit(t, sh), runbookUnitBlock(t, rb)
	for _, line := range scriptUnit {
		if !inList(runbookUnit, line) {
			t.Errorf("the script writes the unit line %q and the runbook's block does not show it", line)
		}
	}
	for _, line := range runbookUnit {
		if !inList(scriptUnit, line) {
			t.Errorf("the runbook shows the unit line %q and the script does not write it", line)
		}
	}
	for _, line := range []string{"UMask=0007", "NoNewPrivileges=yes", "ExecStart=/usr/local/lib/cirak-opencode/opencode serve --hostname 127.0.0.1 --port 4196"} {
		if !inList(scriptUnit, line) {
			t.Errorf("the script's unit lost %q", line)
		}
	}
	// the environment file: the runbook says what the script does, whichever it is (D102 / #1643: the script of the day decides, so whoever lands second fails here and updates both)
	scriptEnv := strings.Contains(strings.Join(scriptUnit, "\n"), "EnvironmentFile") || strings.Contains(sh, "opencode.env")
	runbookEnv := strings.Contains(rb, "EnvironmentFile") || strings.Contains(rb, "opencode.env")
	if scriptEnv != runbookEnv {
		t.Errorf("the script mentions an environment file: %v; the runbook does: %v", scriptEnv, runbookEnv)
	}
	if !scriptEnv && !strings.Contains(rb, "no Basic-auth password") {
		t.Error("the script writes no environment file and the runbook does not say that the server has no Basic-auth password")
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

// heredocUnit is the lines of the unit the script writes (the heredoc that becomes opencode.service), with its variables as the script's defaults give them.
func heredocUnit(t *testing.T, sh string) []string {
	t.Helper()
	i := strings.Index(sh, "> ~/.config/systemd/user/opencode.service' <<EOF\n")
	if i < 0 {
		t.Fatal("the script no longer writes opencode.service from a heredoc: update the runbook and this test")
	}
	body := sh[i+len("> ~/.config/systemd/user/opencode.service' <<EOF\n"):]
	body = body[:strings.Index(body, "\nEOF\n")]
	var out []string
	for _, l := range strings.Split(body, "\n") {
		if strings.TrimSpace(l) == "" {
			continue
		}
		l = strings.NewReplacer("$BIN", "/usr/local/lib/cirak-opencode/opencode", "$PORT", "4196").Replace(l)
		out = append(out, l)
	}
	return out
}

// runbookUnitBlock is the lines of the first ```ini block of the runbook.
func runbookUnitBlock(t *testing.T, rb string) []string {
	t.Helper()
	i := strings.Index(rb, "```ini\n")
	if i < 0 {
		t.Fatal("the runbook has no ini block for the unit")
	}
	body := rb[i+len("```ini\n"):]
	body = body[:strings.Index(body, "```")]
	var out []string
	for _, l := range strings.Split(body, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

func inList(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// Sections 2, 3, 8 and 9 (review #1651 P2-2): the order of apply, the refusals of check, the way back of the cut-over, what rollback drops and the positive control of the probes
// are read back from the script, so a change of the script in any of them fails here until the runbook follows (and a change of the runbook alone fails too).
func TestRunbookPinsTheScriptsOrderRefusalsAndWayBack(t *testing.T) {
	rb := docText(t, "docs/deploy/OPENCODE-SEPARATE-USER.md")
	sh := docText(t, "scripts/ops/opencode-separate-user.sh")
	// 1. the order of apply: the script's call sequence is the one the runbook numbers, step by step
	m := regexp.MustCompile(`(?m)^    (make_users; [a-z_; ]+)$`).FindStringSubmatch(sh)
	if m == nil {
		t.Fatal("the script's apply line was not found")
	}
	order := []struct{ fn, marker string }{
		{"make_users", "1. **The user.**"}, {"quiet_new_user", "2. **Nothing of the new user runs.**"}, {"install_binary", "3. **The binary.**"},
		{"share_roots", "4. **The workspace lists**"}, {"new_home", "5. **The new user's home**"}, {"start_new_manager", "6. **Linger and its manager.**"},
		{"cut_over", "7. **The cut-over.**"}, {"verify", "8. **`verify`**"},
	}
	var want []string
	for _, o := range order {
		want = append(want, o.fn)
	}
	if got := strings.Split(m[1], "; "); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("the script's apply order is %v, the runbook's steps are numbered for %v", got, want)
	}
	last := -1
	for _, o := range order {
		i := strings.Index(rb, o.marker)
		if i < 0 || i < last {
			t.Errorf("the runbook's step %q is missing or out of order", o.marker)
		}
		last = i
	}
	// 2. what check refuses: a snippet of each refusal in the script and its words in the runbook's section 2 (the tools are read from the script's own list)
	sec2 := rb[strings.Index(rb, "## 2. First look"):strings.Index(rb, "## 3. What `apply` does")]
	for _, r := range []struct{ script, runbook string }{
		{`dev.tty.legacy_tiocsti is on`, "`dev.tty.legacy_tiocsti` is on"},
		{`$WS is not a directory`, "is not a directory or is a link"},
		{`$OLD_USER has no unit $s`, "`cirak-console.service`"},
		{`a Cirak unit depends on $UNIT`, "a Cirak unit depends on `opencode.service`"},
		{`$d is not searchable for other users`, "a parent of the workspace is not searchable"},
		{`is open to other users`, "the old user's home or the workspace is open to other users"},
		{`has access list entries of others`, "an access list entry of anybody but the two users"},
		{`has a second name elsewhere`, "has a second name elsewhere"},
		{`is not a directory"; bad=1`, "a shared directory is missing, is a link or does not belong to"},
		{`is in another group than its own`, "is in a group other than its own"},
		{`nobody listens on 127.0.0.1`, "nobody listens on `127.0.0.1:4196`"},
	} {
		if !strings.Contains(sh, r.script) {
			t.Errorf("the script no longer refuses with %q: update section 2", r.script)
		}
		if !strings.Contains(sec2, r.runbook) {
			t.Errorf("section 2 does not state the refusal %q (the script has %q)", r.runbook, r.script)
		}
	}
	if tools := regexp.MustCompile(`for s in ([a-z ]+); do command -v`).FindStringSubmatch(sh); tools == nil {
		t.Error("the script's list of required tools was not found")
	} else {
		for _, tool := range strings.Fields(tools[1]) {
			if !strings.Contains(sec2, "`"+tool+"`") {
				t.Errorf("section 2 does not name the required tool %s", tool)
			}
		}
	}
	// 3. the way back: the cut-over returns to the old server for each failure it names, and says so
	cut := sh[strings.Index(sh, "cut_over() {"):]
	cut = cut[:strings.Index(cut, "\n}\n")]
	for _, want := range []string{"trap 'back_to_old; exit 1' ERR INT TERM HUP", `wait_listener "$uid" || { back_to_old; die`, `then back_to_old; die "the Bridge is not running"`} {
		if !strings.Contains(cut, want) {
			t.Errorf("the cut-over no longer has %q: the way back of section 3 step 7 is not the script's", want)
		}
	}
	if !strings.Contains(rb, "the script **starts the old server again**") {
		t.Error("section 3 step 7 does not say that the script starts the old server again")
	}
	// 4. rollback: the old server first, then the lists; every list in the shared directories goes, also one added by hand
	if !strings.Contains(sh, "rollback) back_to_old; undo_access ;;") {
		t.Error("rollback is no longer back_to_old then undo_access")
	}
	und := sh[strings.Index(sh, "undo_access() {"):]
	und = und[:strings.Index(und, "\n}\n")]
	if !regexp.MustCompile(`find -P "\$WS/\$s" \\\( -type d -o -type f \\\) -exec setfacl -P -b`).MatchString(und) {
		t.Error("rollback no longer drops every list in the shared directories")
	}
	sec9 := rb[strings.Index(rb, "## 9. Rollback"):strings.Index(rb, "## 10. What the doctor")]
	for _, want := range []string{"**every** list, also one added by hand since", "the new server is disabled and stopped", "**keeps the lists** until it ends"} {
		if !strings.Contains(strings.ToLower(sec9), strings.ToLower(want)) {
			t.Errorf("section 9 lacks %q", want)
		}
	}
	// 5. the probes: private() carries the positive control, and the runbook says every probe has one (and which has none)
	priv := sh[strings.Index(sh, "private() {"):]
	priv = priv[:strings.Index(priv, "\n}\n")]
	if !strings.Contains(priv, `expect "control: $OLD_USER reads $1"`) {
		t.Error("private() no longer carries the positive control: the runbook's probe table says it does")
	}
	if !strings.Contains(rb, "prints `control:` for each control") {
		t.Error("section 8 does not say that the script prints a `control:` line for each control")
	}
}

// Review #1651 P2-1: in a shared root a default entry replaces the umask, so the runbook must not call 0007 "as private as 0077", and must say that only an explicit mode
// makes a file private there (and then the Bridge's user loses it too), with the mitigation that the workspace is closed to others.
func TestRunbookSaysTheUmaskDoesNotMakeASecretPrivateInASharedRoot(t *testing.T) {
	rb := docText(t, "docs/deploy/OPENCODE-SEPARATE-USER.md")
	if strings.Contains(rb, "so it is as private as `0077`") {
		t.Error("the runbook says 0007 is as private as 0077, which does not hold in a shared root")
	}
	for _, want := range []string{"`umask 077` does not make a file private in a shared root", "Only an explicit mode makes a file private there, and then the Bridge's user loses it too", "`$WS` is closed to others"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
}

// #1665 / #1643: the carried-variables file of the script is in the runbook with what the script does to it: the names that are never carried (read from the script's
// own list), the 0600 file written by the new user, the EnvironmentFile= with the dash, the multi-line stop, the probe, and that rollback keeps the home with the keys.
func TestRunbookFollowsTheCarriedVariablesOfTheScript(t *testing.T) {
	rb := docText(t, "docs/deploy/OPENCODE-SEPARATE-USER.md")
	sh := docText(t, "scripts/ops/opencode-separate-user.sh")
	m := regexp.MustCompile(`(?m)^    HOME\|[^)]*\) return 1 ;;$`).FindString(sh)
	if m == "" {
		t.Fatal("the script's own_variable list was not found: update the runbook and this test")
	}
	listed := strings.Split(strings.TrimSuffix(strings.TrimSpace(m), ") return 1 ;;"), "|")
	if !strings.Contains(sh, "env_names \"$opid\" | grep -c '^OPENCODE_SERVER_'") {
		t.Error("check no longer refuses an OPENCODE_SERVER_* variable of the server: the runbook says it is never carried because it is refused")
	}
	for _, n := range []string{"OPENCODE_SERVER_*", "CIRAK_*", "LD_*", "NODE_OPTIONS"} {
		if n != "OPENCODE_SERVER_*" && !inList(listed, n) {
			t.Errorf("the script's own_variable list no longer excludes %s (the runbook says it is never carried)", n)
		}
		if !strings.Contains(rb, "`"+n+"`") {
			t.Errorf("the script never carries %s and the runbook does not name it", n)
		}
	}
	for _, want := range []string{"never carried", "carry_variables", "~/.config/cirak-oc/opencode.env", "`0600`", "`EnvironmentFile=-`", "more than one line", "the server has the variable X", "`rollback` does not remove them"} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q (the script carries variables into opencode.env)", want)
		}
	}
	for _, want := range []string{"umask 077; mkdir -p ~/.config/cirak-oc", `expect "the server has the variable $e" grep -qxF`, "has more than one line"} {
		if !strings.Contains(sh, want) {
			t.Errorf("the script no longer has %q: update the runbook's carried-variables text", want)
		}
	}
}
