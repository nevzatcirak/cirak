package releasecheck

import (
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// NOTES-28 (task #2560): the rc.28 part of docs/RELEASE_NOTES.md is written for a person: what they will see, the way up from rc.27 (nothing to do), what is off, the way back (shown
// by the walk-up: rc.27 refuses a merge setting in the publishing file and every new key) and the limits. It holds no inner name and names only keys that exist; rc.27 is marked released.

func rc28Part(t *testing.T) string {
	t.Helper()
	src := read(t, releaseNotes)
	i, j := strings.Index(src, "\n## v0.1.0-rc.28"), strings.Index(src, "\n## v0.1.0-rc.27")
	if i < 0 || j < i {
		t.Fatal("the rc.28 part must come before rc.27")
	}
	return src[i:j]
}

func TestTheRc28PartIsForAPersonAndSaysTheWayUpAndBack(t *testing.T) {
	part := rc28Part(t)
	for _, h := range []string{"### Before you upgrade", "### What you will see", "### What is off in this release", "### Going back to rc.27", "### Known limits"} {
		if !strings.Contains(part, h) {
			t.Errorf("the rc.28 part lacks %q", h)
		}
	}
	if strings.Index(part, "### Before you upgrade") > strings.Index(part, "### What you will see") {
		t.Error("the way up comes first")
	}
	for _, w := range []string{
		"From rc.27, `cirak upgrade --channel rc` works", "rc.28 reads the configuration of rc.27 without a change", // the way up
		"**History is a page now.**", "the last 90 days", "**The page of one agent and its Changes tab.**",
		"set merging to **ask**", "**There is no \"allow\" level**", "**Chat cannot make a merge request yet**", "A request is good for 30 minutes and at most ten wait at once",
		"All checks passed. The pull request changes 3 files in cirak.", "What Cirak checks", // the merge card
		"**A message can wait for an agent.**", "never written to the audit trail",
		"`workspace.start_min_free_gib`", "**Disk for workspaces**", // the start space
		"With one person nothing changes; a second person is still refused",
		"`server.role`", "`node.listen`", "`node.state_dir`", "`cirak docker-filter`", "`deploy/kubernetes/`", // off
		"the switches file is not the shape the Bridge writes", "set merging back to off before you go back", // the way back, as the walk-up found it
		"it refuses to start with them", "Chat cannot ask for a merge yet",
		// NOTES-28b (task #2613): what came since
		"**The changed lines of a file.**", "never sent through Chat", "A stopped workspace is not started to show them",
		"**A first start in Docker, and a sign-in with your own password.**", "for new installs only; an existing host changes nothing",
		"**Ordinary Docker and Docker Desktop for workspaces.**", "**Several users and your own machines** are built in parts and not switched on",
	} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.28 part does not say %q", w)
		}
	}
	if src := read(t, releaseNotes); !strings.Contains(src, "## v0.1.0-rc.27 (released 29 December)") || strings.Contains(src, "rc.27 (not cut yet") {
		t.Error("rc.27 is released: its heading says so")
	}
	if !strings.Contains(read(t, releaseNotes), "## v0.1.0-rc.28 (released 30 December)") { // NOTES-29: rc.28 is cut; the part still not cut is rc.29's (rc29_notes_test.go)
		t.Error("rc.28 is released: its heading says so")
	}
}

func TestTheRc28PartHoldsNoInnerName(t *testing.T) {
	part := rc28Part(t)
	for _, re := range []string{`ADR-\d+`, `\bD\d{2,3}\b`, `(?i)task #\d+`, `#\d{3,5}`, `internal/`, `\.go:\d+`, `UNVERIFIED`, `\bHP\d\b`, `\bS\d[ab]?\b`, `\b(MRG|MSG|NODE|FIT|DF|K8S)-\d\b`} {
		if m := regexp.MustCompile(re).FindString(part); m != "" {
			t.Errorf("the rc.28 part holds an inner name: %q", m)
		}
	}
}

func TestTheRc28PartNamesOnlyKeysThatExist(t *testing.T) {
	part := rc28Part(t)
	paths := map[string]bool{}
	for _, k := range config.Keys {
		paths[k.Path] = true
	}
	n := 0
	for _, m := range regexp.MustCompile("`((?:machines|workspace|console|server|auth|harness|publish|node)\\.[a-z_.]+)`").FindAllStringSubmatch(part, -1) {
		n++
		if !paths[m[1]] {
			t.Errorf("the rc.28 part names a key that does not exist: %s", m[1])
		}
	}
	if n < 5 {
		t.Errorf("the rc.28 part names %d keys; the space bound and the node form are named", n)
	}
}
