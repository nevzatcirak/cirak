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
		"setfacl -m u:$CUID:r--", // CONTAINER-UID (#1763): the container user's own entry, not the daemon's
		// F1667-FIX (reviews #1672, #1673 P2-1): the 4.2 probe sees what the default entry does not promise, and the page says it
		"echo y > /work/u600 && chmod 600 /work/u600 && echo u600-made",
		"-not-readable-by-cirak",
		"Expected, from the kernel's rule and **not a defect**: `u1` readable (mask `rw-`), `u600` not (mask `---`)",
		"This probe makes **no** claim that every file a container makes is reachable by the Bridge.",
		"the mask is the group bits of the mode the creator asked for",
	} {
		if !strings.Contains(rb, want) {
			t.Errorf("the W7 runbook lacks %q", want)
		}
	}
	for _, banned := range []string{
		"groupadd --system cirak-wsx", "groupadd --system cirak-ws-sock", "usermod -aG cirak-wsx", "usermod -aG cirak-ws-sock",
		"install -d -o cirak -g cirak-wsx", "chgrp cirak-wsx", "### 1.2a", "systemctl restart user@", "restart user@$(id -u cirak).service",
		"2770 cirak:cirak-wsx", "cirak-ws:cirak-ws-sock", "d /run/cirak-ws-sock 2750",
		"is reached by `cirak` through the default entry whoever owns it", "gets them whatever mode it asks for",
	} {
		if strings.Contains(rb, banned) {
			t.Errorf("the W7 runbook still has %q", banned)
		}
	}
}
