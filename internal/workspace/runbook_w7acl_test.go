package workspace

import (
	"strings"
	"testing"
)

// W7-ACL (task #1659, D103): Part A of the W7 runbook makes no group, restarts no user manager, and gives the daemon's and the Bridge's entries by access lists, each as an exact line a
// reader can run; the state directory's check says the profile store, bridge-id and the password files stay unreadable for cirak-ws.
func TestW7RunbookUsesAccessListsAndNoGroupAndNoManagerRestart(t *testing.T) {
	rb := readW7Runbook(t)
	for _, want := range []string{
		"No group is made, and nobody is added to one",
		"setfacl -m u:cirak-ws:--x $SD",
		"a+ /run/cirak-ws-sock - - - - u:cirak:--x,d:u::rw-,d:u:cirak:rw-,d:g::---,d:m::rw-,d:o::---",
		"getfacl -p $SOCK /run/cirak-ws-sock",
		"getfacl -p $SD",
		"ws test -r $SD && echo SD-READABLE || echo sd-not-readable",
		"`user:cirak-ws:--x`",
		"no restart of\nanything is part of this sitting",
		"setfacl -m u:cirak-ws:r--",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the W7 runbook lacks %q", want)
		}
	}
	for _, banned := range []string{
		"groupadd --system cirak-wsx", "groupadd --system cirak-ws-sock", "usermod -aG cirak-wsx", "usermod -aG cirak-ws-sock",
		"install -d -o cirak -g cirak-wsx", "chgrp cirak-wsx", "### 1.2a", "systemctl restart user@", "restart user@$(id -u cirak).service",
		"2770 cirak:cirak-wsx", "cirak-ws:cirak-ws-sock", "d /run/cirak-ws-sock 2750",
	} {
		if strings.Contains(rb, banned) {
			t.Errorf("the W7 runbook still has %q", banned)
		}
	}
}
