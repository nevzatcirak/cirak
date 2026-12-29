package releasecheck

import (
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// NOTES-27 (task #2452): the rc.27 part of docs/RELEASE_NOTES.md is written for a person: what is new first, the way up from rc.26 (`--version`, because `--channel rc`
// fails there), what to do (nearly nothing), the way back and the limits; it holds no inner name (no record, decision, task or pull request number) and names only
// configuration keys that exist.

func rc27Part(t *testing.T) string {
	t.Helper()
	src := read(t, releaseNotes)
	i, j := strings.Index(src, "\n## v0.1.0-rc.27"), strings.Index(src, "\n## v0.1.0-rc.26")
	if i < 0 || j < i {
		t.Fatal("the rc.27 part must come before rc.26")
	}
	return src[i:j]
}

func TestTheRc27PartIsForAPersonAndSaysTheWayUp(t *testing.T) {
	part := rc27Part(t)
	for _, h := range []string{"### Before you upgrade", "### What you will see", "### What is off in this release", "### Going back to rc.26", "### Known limits"} {
		if !strings.Contains(part, h) {
			t.Errorf("the rc.27 part lacks %q", h)
		}
	}
	if strings.Index(part, "### Before you upgrade") > strings.Index(part, "### What you will see") {
		t.Error("the way up comes first")
	}
	for _, w := range []string{
		"cirak upgrade --version v0.1.0-rc.27", "`--channel rc` works again", // the way up from rc.26
		"`cirak/**`", "`feat/cirak-*`", // the rules at GitHub
		"go on under their old names", "The first agent of a new workspace is still `main`", "at most 16 characters", // the names
		"Home, Projects, History and Settings", "asks no outside server", // the console
		"90 days", "Never a conversation, a prompt or an answer", "`workspace.state_dir`", "readable only by Cirak's user", // the history
		"`machines.server_key_file`", "`machines.host`", "`machines.pair_socket`", "`machines.listen`", // off: the walk-up showed the listener is needed too
		"`publish_record_damaged`", "is not read by rc.26", // the way back
		"cirak console login on", "the provider's session stays open",
		// NOTES-27b (task #2462, P2-1 and P3-5 of #2458): whole sentences, so a word written twice cannot hide a changed one
		"**Some things moved, so look for them in their new place:** where your projects run in containers, the Catalog tab is gone", "without containers Projects opens the list of repositories as before", "**Stop, Start and Open in VS Code** are on the page of a project",
		"**publishing to GitHub and its token** are under **Settings**", "a face (or a letter) for each agent", "eighteen names in all",
		"**Cirak keeps a record of your jobs for 90 days.**", "on a phone they are a bar at the bottom of the screen",
		"It needs three settings together, `machines.server_key_file`, `machines.host` and `machines.pair_socket`, and the machine listener of rc.26 (`machines.listen` and `machines.registry_file`) set as well",
		"and, for `off` and `reset`, that everyone signed in through the provider is signed out then", "it is not the History place at the top",
	} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.27 part does not say %q", w)
		}
	}
	for _, bad := range []string{"otherwise what it was", "who, when", "the faces of their agents"} {
		if strings.Contains(part, bad) {
			t.Errorf("the rc.27 part says %q", bad)
		}
	}
	for _, re := range []string{`ADR-\d+`, `\bD\d{2,3}\b`, `(?i)task #\d+`, `#\d{3,5}`, `internal/`, `\.go:\d+`, `UNVERIFIED`, `\bHP\d\b`, `\bS\d[ab]?\b`} {
		if m := regexp.MustCompile(re).FindString(part); m != "" {
			t.Errorf("the rc.27 part holds an inner name: %q", m)
		}
	}
}

func TestTheRc27PartNamesOnlyKeysThatExist(t *testing.T) {
	part := rc27Part(t)
	paths := map[string]bool{}
	for _, k := range config.Keys {
		paths[k.Path] = true
	}
	n := 0
	for _, m := range regexp.MustCompile("`((?:machines|workspace|console|server|auth|harness|publish)\\.[a-z_.]+)`").FindAllStringSubmatch(part, -1) {
		n++
		if !paths[m[1]] {
			t.Errorf("the rc.27 part names a key that does not exist: %s", m[1])
		}
	}
	if n < 4 {
		t.Errorf("the rc.27 part names %d keys; the pairing settings and the state directory are named", n)
	}
}
