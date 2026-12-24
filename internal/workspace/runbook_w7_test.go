package workspace

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The template example of the W7 live-check runbook (docs/runbooks/ADR-038-W7-live-check.md, task #1451) loads with the real loader. The rest of
// that page is pinned by cmd/cirak/runbook_w7_test.go, which may not import this package (TestOnlyTheStartupValidationImportsTheWorkspacePackage).

func readW7Runbook(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../docs/runbooks/ADR-038-W7-live-check.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestW7RunbookTemplateLoadsWithTheRealLoader(t *testing.T) {
	rb := readW7Runbook(t)
	blocks := regexp.MustCompile("(?s)```json templates\n(.*?)```").FindAllStringSubmatch(rb, -1)
	if len(blocks) != 1 {
		t.Fatalf("want exactly one templates example, found %d", len(blocks))
	}
	ts, err := ParseTemplates([]byte(blocks[0][1]))
	if err != nil {
		t.Fatalf("the templates example does not load: %v", err)
	}
	if ts.FormatVersion() != 2 {
		t.Errorf("the templates example is format %d, want 2", ts.FormatVersion())
	}
	for _, name := range []string{"w7-claude", "w7-opencode"} {
		if _, ok := ts.Lookup(name); !ok {
			t.Errorf("the templates example has no template %q", name)
		}
	}
	// the example's image placeholder is the only thing the operator replaces: it must be the all-zero digest, never a real-looking one
	if !strings.Contains(blocks[0][1], "@sha256:0000000000000000000000000000000000000000000000000000000000000000") {
		t.Error("the templates example does not use the all-zero digest placeholder")
	}
}

// F1652-FIX (#1666, after review #1656 and D103): Part A restarts nothing and asks the manager that runs the unit. The pins below are whole lines of the page (not substrings that
// also occur in prose), so that removing a step or reversing its meaning fails a test. The access-list lines themselves are pinned by runbook_w7acl_test.go (W7-ACL, #1659).

func w7Lines(rb string) map[string]bool {
	m := map[string]bool{}
	for _, l := range strings.Split(rb, "\n") {
		m[l] = true
	}
	return m
}

func TestW7RunbookPartAAsksTheUserManagerAndRestartsNothing(t *testing.T) {
	rb := readW7Runbook(t)
	lines := w7Lines(rb)
	for _, want := range []string{
		`UCTL="systemctl --user --machine=cirak@.host"   # the manager that runs $UNIT when the Bridge is a ` + "`systemd --user`" + ` unit (as docs/deploy/OPENCODE-SEPARATE-USER.md assumes); for a system unit such as packaging/cirak.service set UCTL=systemctl`,
		`ps -o rss=,vsz=,etimes= -p "$($UCTL show -p MainPID --value $UNIT)"`,
		`ps -o rss=,vsz= -p "$($UCTL show -p MainPID --value $UNIT)"`,
		"- **DQ-6 (decided by D103; built by W7-ACL, #1659).** Whether an access list could replace the groups `cirak-wsx` and `cirak-ws-sock` was this page's question in #1652; the maintainer chose named access-list entries, so no group is added to `cirak` and nothing restarts its user manager. The entries and modes in 1.4 and 2.2 are the ones `PinDirs` and `CheckSocket` check (PR #1667, merged as `9efe711`). What stays open is only what that PR marks UNVERIFIED: the rootless daemon's own `bind` taking the socket's default entries (DQ-2), and a sub-uid's files (4.2, 4.5).",
	} {
		if !lines[want] {
			t.Errorf("the W7 runbook has no line %q", want)
		}
	}
	// the central sentence of the intro: whole, in order
	for _, want := range []string{
		"**No step of this page restarts the live Bridge, and none restarts `cirak`'s user manager** (which also carries the workers and the console): no group is added to `cirak` (D103), and an\n  access-list entry takes effect at once. Two things would restart the Bridge,",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the W7 runbook lacks the intro sentence %q", want)
		}
	}
	// no line of the page asks the system manager about the Bridge's unit, and none restarts a user manager or brings a group into cirak
	for l := range lines {
		if strings.Contains(l, "systemctl show -p MainPID --value $UNIT") || strings.Contains(l, "restart user@") || strings.Contains(l, "usermod -aG") || strings.Contains(l, "gpasswd -a") {
			t.Errorf("a line of the W7 runbook asks the wrong manager, restarts one or adds a group: %q", l)
		}
	}
	for _, banned := range []string{"### 1.2a", "(a) the groups of 1.2 reach the running Bridge"} {
		if strings.Contains(rb, banned) {
			t.Errorf("the W7 runbook still has %q", banned)
		}
	}
}

// M1652-RETAKE (#1686, after review #1671 P3-1): the access-list lines of Part A are those of `main` at 9efe711 (W7-ACL, #1659, with #1675's effective-rights wording). They are pinned
// here as well as in runbook_w7acl_test.go, whole as the page states them, so that this page cannot drift from what PinDirs and CheckSocket check without one of the two tests failing.
func TestW7RunbookPartAStatesTheListsThatTheCodePins(t *testing.T) {
	rb := readW7Runbook(t)
	for _, want := range []string{
		// 1.4: the socket and its directory
		"the socket is `660 cirak-ws:cirak-ws socket` and `getfacl` shows exactly `user::rw-`, `user:cirak:rw-`, `group::---`, `mask::rw-`, `other::---`",
		"`/run/cirak-ws-sock` is `710 cirak-ws:cirak-ws` with exactly `user::rwx`, `user:cirak:--x`, `group::---`, `mask::--x`, `other::---`",
		"a socket made 0660 gives the Bridge `rw-`; one made 0600 gives it nothing and the Bridge's check refuses it",
		// 2.2: the state directory
		"PASS: `710 cirak:cirak` for `$SD` with exactly `user::rwx`, `user:cirak-ws:--x`, `group::---`, `mask::--x`, `other::---`",
		// 4.2: what a file made in /work names, and what it allows
		"0666 gives `cirak` `rw-`, 0644 only `r--`, 0600 nothing",
		"Only if 4.2 printed `work-ok` and `u600-made`",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the W7 runbook lacks the list statement %q", want)
		}
	}
}
