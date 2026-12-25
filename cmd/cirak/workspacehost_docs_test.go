package main

import (
	"regexp"
	"strings"
	"testing"
)

// W7-SCRIPT (task #1692): the runbook and the script are one thing said twice. What a test can pin is the commands, the lists and the refusals that appear in both; a line of the
// script outside these is not pinned, and nothing here proves the prose around a pinned fact is still right (as TestRunbookFollowsTheScript says of H1's).

func hostScript(t *testing.T) string { return docText(t, "scripts/ops/workspace-host.sh") }

// shVar reads NAME=${NAME:-default} or NAME="text" of the script.
func shDefault(t *testing.T, sh, name string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^` + name + `=\$\{` + name + `:-"?([^"}]*)"?\}`).FindStringSubmatch(sh)
	if m == nil {
		t.Fatalf("the script has no default for %s", name)
	}
	return m[1]
}

func TestRunbookPartAIsTheScriptAndTheHandStepsAreTheAppendix(t *testing.T) {
	rb, sh := docText(t, "docs/runbooks/ADR-038-W7-live-check.md"), hostScript(t)
	a := strings.Index(rb, "## Part A. Host preparation")
	b := strings.Index(rb, "## Part B. The sitting")
	part := rb[a:b]
	for _, want := range []string{
		"scripts/ops/workspace-host.sh check", "scripts/ops/workspace-host.sh apply", "scripts/ops/workspace-host.sh verify", "scripts/ops/workspace-host.sh rollback",
		"the default, read-only", "it stops with one line and changes nothing when something is not as expected",
		"**What it never does:** restart `cirak`'s user manager, the Bridge, the console or OpenCode",
		"touch the system Docker, its Swarm, its containers or the firewall",
		"`apply` reads `docker.service`, `hb-firewall.service`, the firewall's rules (as a hash) and `cirak`'s manager before and after, and fails loudly if one moved",
		"a check that cannot read what it needs is a refusal", "`delegate.conf` is host-wide", "the first free block of 65,536 subordinate ids",
		"never a package, never a user or its home", "**Appendix A**",
		"a record in /etc/cirak-workspace-host/record, a directory only root can write", "`NEEDRESTART_MODE=l`", "`nft -s list ruleset`", "`cirak doctor`\nruns as `cirak`",
		"podman, nerdctl, cri-o or a firewall's persistence", "any upgrade of any package", "`rollback` reads the same three before and after",
		"**D109: the script changes none of them.**", "`setfacl -m u:cirak-ws:--x -- <dir>`", "`RECORD=` must lie under directories only root can write", "/etc/cirak/workspace-host.record",
	} {
		if !strings.Contains(strings.ReplaceAll(part, "\n", " "), strings.ReplaceAll(want, "\n", " ")) {
			t.Errorf("Part A lacks %q", want)
		}
	}
	// the settings the page names are the script's defaults
	for name, want := range map[string]string{"RECORD": "/etc/cirak-workspace-host/record", "SD": "/var/lib/cirak/ws-state", "BRIDGE_USER": "cirak", "DAEMON_USER": "cirak-ws", "OC_USER": "cirak-oc", "STRANGER": "nobody"} {
		if got := shDefault(t, sh, name); got != want {
			t.Errorf("the script's default %s is %q, the runbook says %q", name, got, want)
		}
		if name != "RECORD" && !strings.Contains(part, "`"+name+"` `"+want+"`") {
			t.Errorf("Part A does not name the default %s %s", name, want)
		}
	}
	// the script's header names the same four commands and the same three things it never moves
	for _, want := range []string{"check      read-only", "apply      does Part A", "verify     the probes", "rollback   undoes what apply recorded", "never restarts that manager, the Bridge, the console or OpenCode",
		"never touches the system Docker, its containers, its Swarm or the firewall", "An access list is set by the owner of the file, never by root", "Root never writes\n# inside cirak-ws's home"} {
		if !strings.Contains(sh, want) {
			t.Errorf("the script does not say %q", want)
		}
	}
	app := strings.Index(rb, "## Appendix A. The hand steps of Part A")
	if app < b || !strings.Contains(rb[app:], "### 1.4 The rootless daemon, with the socket in a dedicated directory") {
		t.Error("the hand steps are not Appendix A, after Part B")
	}
}

// What the script writes and runs is what Appendix A says to do by hand: the same files, lists, commands and probes.
func TestRunbookAppendixSaysWhatTheScriptDoes(t *testing.T) {
	rb, sh := docText(t, "docs/runbooks/ADR-038-W7-live-check.md"), hostScript(t)
	app := rb[strings.Index(rb, "## Appendix A. The hand steps of Part A"):]
	app = app[:strings.Index(app, "## DESIGN-QUESTIONs")]
	pairs := [][2]string{ // {a line of the script, the same thing in the appendix}
		{`PACKAGES=${PACKAGES:-"uidmap dbus-user-session systemd-container docker-ce-rootless-extras acl"}`, "apt-get install -y uidmap dbus-user-session systemd-container docker-ce-rootless-extras acl"},
		{"useradd --system --create-home --home-dir \"$DAEMON_HOME\" --shell /usr/sbin/nologin \"$DAEMON_USER\"", "useradd --system --create-home --home-dir /var/lib/cirak-ws --shell /usr/sbin/nologin cirak-ws"},
		{"usermod --add-subuids \"$r\" --add-subgids \"$r\" \"$DAEMON_USER\"", "usermod --add-subuids <first>-<last> --add-subgids <first>-<last> cirak-ws"},
		{"d $SOCK_DIR 0700 $DAEMON_USER $DAEMON_USER -", "d /run/cirak-ws-sock 0700 cirak-ws cirak-ws -"},
		{"u:$BRIDGE_USER:--x,d:u::rw-,d:u:$BRIDGE_USER:rw-,d:g::---,d:m::rw-,d:o::---", "u:cirak:--x,d:u::rw-,d:u:cirak:rw-,d:g::---,d:m::rw-,d:o::---"},
		{"Delegate=cpu cpuset io memory pids", "Delegate=cpu cpuset io memory pids"},
		{"ExecStart=/usr/bin/dockerd-rootless.sh --host unix://$SOCK", "ExecStart=/usr/bin/dockerd-rootless.sh --host unix:///run/cirak-ws-sock/docker.sock"},
		{"loginctl enable-linger \"$DAEMON_USER\"", "loginctl enable-linger cirak-ws"},
		{"machinectl shell \"$DAEMON_USER@\" \"$SETUPTOOL\" install", "machinectl shell cirak-ws@ /usr/bin/dockerd-rootless-setuptool.sh install"},
		{"daemon_ctl restart docker", "systemctl --user --machine=cirak-ws@.host restart docker"},
		{"daemon_ctl enable docker", "systemctl --user --machine=cirak-ws@.host enable docker"},
		{"setfacl -m \"u:$DAEMON_USER:--x\" -- \"$SD\"", "setfacl -m u:cirak-ws:--x $SD"},
		{"as_bridge cirak doctor 2>&1", "| grep 'opencode user'"},
		{"WATERMARK_GIB=${WATERMARK_GIB:-10}", "max(10 GiB, 2 × `disk_gib`)"},
		{"API_WANT=${API_WANT:-1.44}", "`v1.44`"},
	}
	for _, p := range pairs {
		if !strings.Contains(sh, p[0]) {
			t.Errorf("the script no longer has %q", p[0])
		}
		if !strings.Contains(app, p[1]) && !strings.Contains(rb, p[1]) { // the state directory's line is 2.2's, the disk bound is Part A's
			t.Errorf("the runbook does not say %q, which the script does (%q)", p[1], p[0])
		}
	}
	// the exact lists verify expects are the ones the appendix's PASS lines state
	for _, l := range []string{"user::rw-", "user:cirak:rw-", "group::---", "mask::rw-", "other::---", "user::rwx", "user:cirak:--x", "mask::--x"} {
		if !strings.Contains(sh, "\""+strings.ReplaceAll(l, "cirak", "$BRIDGE_USER")+"\"") && !strings.Contains(sh, "\""+l+"\"") {
			t.Errorf("verify does not expect the list entry %q", l)
		}
		if !strings.Contains(app, "`"+l+"`") {
			t.Errorf("Appendix A does not state the list entry %q", l)
		}
	}
	// no line of the script restarts what it must not: the unit names of the Bridge's side only ever appear in a read
	for _, bad := range []string{"restart user@", "restart \"$UNIT\"", "restart cirak", "iptables -", "nft add", "nft delete", "nft flush", "docker.service restart", "systemctl restart docker"} {
		if strings.Contains(sh, bad) {
			t.Errorf("the script contains %q", bad)
		}
	}
	// a helper that can address cirak's manager is a liability even unused (R1699-C P3-4): it is not there
	// D109: no setfacl of the script names an ancestor, and nothing records one any more (rollback still undoes an old record's)
	if strings.Contains(sh, `recorded "ancestoracl=`) {
		t.Error("the script records a change of a directory above state_dir")
	}
	for _, l := range strings.Split(sh, "\n") {
		if strings.Contains(l, "setfacl -m") && !strings.HasPrefix(strings.TrimSpace(l), "#") && !strings.Contains(l, `"$SD"`) && !strings.Contains(l, "u:$DAEMON_USER:--x -- $d") {
			t.Errorf("a setfacl -m that is not on state_dir: %s", l)
		}
	}
	if strings.Contains(sh, "bridge_ctl") {
		t.Error("the script defines a helper that addresses cirak's manager")
	}
	// what a root script must not run, and what the plan gate, the firewall read and the installer say in the script itself
	for _, want := range []string{"nft -s list ruleset", "sed 's/\\[[0-9]*:[0-9]*\\]//g'", "NEEDRESTART_MODE=l apt-get install -y", "as_bridge cirak doctor 2>&1", "DOCKERD_ROOTLESS_ROOTLESSKIT_DETACH_NETNS=false", "reset-failed docker", "Unable to locate package", "podman*|nerdctl|cri-o*", `case "$up" in "["*)`} {
		if !strings.Contains(sh, want) {
			t.Errorf("the script no longer has %q", want)
		}
	}
	if strings.Contains(sh, "s=$(cirak doctor") || strings.Contains(sh, "nft list ruleset") {
		t.Error("the script runs cirak doctor as root, or reads the firewall with its counters")
	}
}

// The first real apply (#1770): what the runbook says by hand is what the script does, and every pasted systemctl and journalctl line has --no-pager.
func TestRunbookSaysWhatTheFirstRealApplyTaught(t *testing.T) {
	rb := docText(t, "docs/runbooks/ADR-038-W7-live-check.md")
	for _, want := range []string{
		"docker-ce-rootless-extras` is not in the distribution's sources", "Pin-Priority: -1", "conflicts with `rootlesskit`", "libsubid4 uidmap",
		"without `--from-unit`", "was not checked", "older than 29.5.0", "DOCKERD_ROOTLESS_ROOTLESSKIT_DETACH_NETNS=false",
		"needs no drop-in", "every other `ok` line is a warning here", "not** the unit's `Environment=` lines", "After a Docker upgrade run `check` again", "No registry is needed on this host", "/var/lib/cirak/parts", "A left-over socket file is not a running daemon", "reset-failed docker", "machinectl shell",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the runbook lacks %q", want)
		}
	}
	for i, l := range strings.Split(rb, "\n") {
		if (strings.HasPrefix(l, "systemctl ") || strings.HasPrefix(l, "journalctl ")) && !strings.Contains(l, "--no-pager") {
			t.Errorf("line %d has no --no-pager: %s", i+1, l)
		}
	}
}
