package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// R1482-SEC-D P2-1 (task #1487): in harness.claude.mode single_user the Claude CLI of a worker has the Bridge's own uid, so the 0600 secret files of the
// profile store and the profiles socket would be reachable by it. Both are in every worker run's deny paths, as the extensions socket's directory is.
func TestTheProfileStoreAndItsSocketDirectoryAreInTheClaudeDenyList(t *testing.T) {
	home := t.TempDir()
	sys := func(string) string { return "" }
	sock, state := "/srv/cirak/prof/p.sock", "/srv/cirak/wsstate"
	without := claudeDenyList(denyEnv(nil), sys, home, "")
	has := func(l []string, p string) bool {
		for _, v := range l {
			if v == p {
				return true
			}
		}
		return false
	}
	both := claudeDenyList(denyEnv(map[string]string{"CIRAK_CONSOLE_PROFILES_SOCKET": sock, "CIRAK_WORKSPACE_STATE_DIR": state}), sys, home, "")
	if !has(both, filepath.Dir(sock)) || !has(both, filepath.Join(state, "profiles")) {
		t.Fatalf("the socket directory or the store is not denied: %v", both)
	}
	if len(both) != len(without)+3 { // the socket's directory, the profile store and the History store (CONSOLE-S5a)
		t.Errorf("the two keys added %d entries, want 3", len(both)-len(without))
	}
	// each key alone adds its own entry; the store is denied whether or not the socket is configured
	onlyState := claudeDenyList(denyEnv(map[string]string{"CIRAK_WORKSPACE_STATE_DIR": state}), sys, home, "")
	if !has(onlyState, filepath.Join(state, "profiles")) || has(onlyState, filepath.Dir(sock)) {
		t.Errorf("state_dir alone: %v", onlyState)
	}
	onlySock := claudeDenyList(denyEnv(map[string]string{"CIRAK_CONSOLE_PROFILES_SOCKET": sock}), sys, home, "")
	if !has(onlySock, filepath.Dir(sock)) || has(onlySock, filepath.Join(state, "profiles")) {
		t.Errorf("the socket alone: %v", onlySock)
	}
	// nothing is added without a key, and a relative path is not a deny entry
	if l := claudeDenyList(denyEnv(map[string]string{"CIRAK_CONSOLE_PROFILES_SOCKET": "rel/p.sock", "CIRAK_WORKSPACE_STATE_DIR": "rel/state"}), sys, home, ""); len(l) != len(without) {
		t.Errorf("a relative path was added: %v", l)
	}
}

// A root that holds the profile store or the socket's directory is refused, as for the admin socket.
func TestARootOverlappingTheProfileStoreOrItsSocketIsRefused(t *testing.T) {
	home := t.TempDir()
	sys := func(string) string { return "" }
	for name, env := range map[string]map[string]string{
		"store":  {"CIRAK_WORKSPACE_STATE_DIR": "/srv/cirak/wsstate"},
		"socket": {"CIRAK_CONSOLE_PROFILES_SOCKET": "/srv/cirak/prof/p.sock"},
	} {
		probs := claudeSingleUserProblems(denyEnv(env), sys, []string{"/srv/cirak"}, 1000, func() (string, error) { return home, nil }, "")
		found := false
		for _, p := range probs {
			found = found || (strings.Contains(p, "overlaps a protected path") && (strings.Contains(p, "/srv/cirak/wsstate/profiles") || strings.Contains(p, "/srv/cirak/prof")))
		}
		if !found {
			t.Errorf("%s: a root over it is not refused: %v", name, probs)
		}
	}
}
