package config

import (
	"sort"
	"strings"
	"testing"
)

// SETTINGS-S1 (D202): the class of every key is data in the code; a key without a class fails, and so does a class for a key that is not in the schema.
func TestEveryKeyOfTheSchemaHasAClassAndNoClassIsWithoutAKey(t *testing.T) {
	inSchema := map[string]bool{}
	for _, k := range Keys {
		inSchema[k.Path] = true
		c, ok := ClassOf(k.Path)
		if !ok || c.Class < ClassFree || c.Class > ClassSignIn5 {
			t.Errorf("the key %s has no class (add it to classes.go)", k.Path)
		}
	}
	var extra []string
	for p := range classes {
		if !inSchema[p] {
			extra = append(extra, p)
		}
	}
	sort.Strings(extra)
	if len(extra) > 0 {
		t.Errorf("a class for a key that is not in the schema: %v", extra)
	}
	if len(classes) != len(Keys) {
		t.Errorf("%d classes for %d keys", len(classes), len(Keys))
	}
}

// The classes of the table were accepted as they stand (D202; the D256 key workspace.docker.uid_map came after it, sign-in+5 like its neighbour workspace.docker.daemon_uid): 15 free, 37 second yes, 75 sign-in+5; the four workspace.kubernetes keys (K8S-6) came after it, all sign-in+5, and so did the operator-only keys of SETTINGS-S1 3/3 (settings.dir, console.locked_keys; DQ-S1-1). A count that moves is a decision, not a drive-by.
func TestTheCountsOfTheClassesAreThoseOfTheAcceptedTable(t *testing.T) {
	n := map[Class]int{}
	for _, c := range classes {
		n[c.Class]++
	}
	if n[ClassFree] != 15 || n[ClassSecondYes] != 38 || n[ClassSignIn5] != 83 || len(classes) != 136 {
		t.Errorf("free %d, second yes %d, sign-in+5 %d, all %d; want 15, 38, 83, 136", n[ClassFree], n[ClassSecondYes], n[ClassSignIn5], len(classes))
	}
}

func TestSomeKeysAreOfTheClassTheTableGivesThem(t *testing.T) {
	for path, want := range map[string]Class{
		"server.listen": ClassSignIn5, "server.read_only": ClassFree, "harness.opencode.models": ClassSecondYes, "harness.claude.mode": ClassSignIn5,
		"harness.claude.lang": ClassFree, "console.allowed_identities": ClassSignIn5, "acl.roots": ClassSignIn5, "token.file": ClassSignIn5,
	} {
		if c, ok := ClassOf(path); !ok || c.Class != want {
			t.Errorf("%s: %v %v, want %v", path, c.Class, ok, want)
		}
	}
	if _, ok := ClassOf("no.such.key"); ok {
		t.Error("a path that is not a key has a class")
	}
	for c, w := range map[Class]string{ClassFree: "free", ClassSecondYes: "second yes", ClassSignIn5: "sign-in+5 min", 0: "unclassified", 9: "unclassified"} {
		if c.String() != w {
			t.Errorf("%d: %q", c, c.String())
		}
	}
}

// The one key the console never changes (FIX-2269, DQ-SETTINGS-3): the overlay may not carry it, the operator's file only.
func TestOnlyTheOperatorsOwnKeysAreClosedToTheConsole(t *testing.T) {
	var closed []string
	for p, c := range classes {
		if c.Closed {
			closed = append(closed, p)
		}
	}
	sort.Strings(closed)
	if strings.Join(closed, ",") != "console.locked_keys,console.login_allow_private_issuer,console.settings_socket,settings.dir" {
		t.Errorf("closed: %v", closed)
	}
	if ConsoleMayChange("console.login_allow_private_issuer") || ConsoleMayChange("no.such.key") || !ConsoleMayChange("server.read_only") {
		t.Error("ConsoleMayChange is wrong")
	}
	for p, c := range classes {
		if strings.TrimSpace(c.Why) == "" && c.Class == ClassSecondYes && strings.Contains(p, "permissions") {
			t.Errorf("%s has no reason", p)
		}
	}
}
