package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// R1349-REREVIEW-C P2-1 (task #1368): in harness.claude.mode single_user the Claude CLI of a worker has the Bridge's own uid, and D81 protects a worker's approved
// set by denying it ExtensionsDir. console.extensions_socket is a second way to write that set, so its directory is in every worker run's deny paths, as the
// admin socket's directory is, whenever the key is set (and nothing is added when it is not).

func denyEnv(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestExtensionsSocketDirectoryIsInTheClaudeDenyList(t *testing.T) {
	home := t.TempDir()
	sys := func(string) string { return "" }
	sock := "/srv/cirak/ext/ext.sock"
	with := claudeDenyList(denyEnv(map[string]string{"CIRAK_CONSOLE_EXTENSIONS_SOCKET": sock}), sys, home, "")
	without := claudeDenyList(denyEnv(nil), sys, home, "")
	has := func(l []string, p string) bool {
		for _, v := range l {
			if v == p {
				return true
			}
		}
		return false
	}
	if !has(with, filepath.Dir(sock)) {
		t.Fatalf("the directory of console.extensions_socket is not in the deny list: %v", with)
	}
	if has(without, filepath.Dir(sock)) {
		t.Fatalf("the directory is in the deny list without the key: %v", without)
	}
	// nothing else is added by the key: the two lists differ by exactly the directory
	if len(with) != len(without)+1 {
		t.Fatalf("the key added %d entries, want 1: %v vs %v", len(with)-len(without), with, without)
	}
	// a relative path is not a deny entry (the key is refused elsewhere), and an empty key adds nothing
	if l := claudeDenyList(denyEnv(map[string]string{"CIRAK_CONSOLE_EXTENSIONS_SOCKET": "rel/ext.sock"}), sys, home, ""); len(l) != len(without) {
		t.Fatalf("a relative path was added: %v", l)
	}
	// the deny list is what the worker policy and the inline rules are built from
	if !strings.Contains(strings.Join(with, "\n"), "/srv/cirak/ext") {
		t.Fatal("unreachable")
	}
}

// The deny list is also what an acl.roots entry is compared with: a root that holds the socket's directory is refused, as for the admin socket.
func TestARootOverlappingTheExtensionsSocketDirectoryIsRefused(t *testing.T) {
	home := t.TempDir()
	env := denyEnv(map[string]string{"CIRAK_CONSOLE_EXTENSIONS_SOCKET": "/srv/cirak/ext/ext.sock"})
	sys := func(string) string { return "" }
	probs := claudeSingleUserProblems(env, sys, []string{"/srv/cirak"}, 1000, func() (string, error) { return home, nil }, "")
	found := false
	for _, p := range probs {
		found = found || (strings.Contains(p, "overlaps a protected path") && strings.Contains(p, "/srv/cirak/ext"))
	}
	if !found {
		t.Fatalf("a root over the socket directory is not refused: %v", probs)
	}
}
