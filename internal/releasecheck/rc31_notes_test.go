package releasecheck

import (
	"regexp"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/config"
)

// NOTES-31 (task #2997): the rc.31 part of docs/RELEASE_NOTES.md is written for a person, in the shape of rc.30's, says what is on main and names no setting that does not exist.

func rc31Part(t *testing.T) string {
	t.Helper()
	src := read(t, releaseNotes)
	i, j := strings.Index(src, "\n## v0.1.0-rc.31"), strings.Index(src, "\n## v0.1.0-rc.30")
	if i < 0 || j < i {
		t.Fatal("the rc.31 part must come before rc.30")
	}
	return src[i:j]
}

func TestTheRc31PartHasTheFiveHeadingsInOrderAndSaysTheWayUpFirst(t *testing.T) {
	part := rc31Part(t)
	last := -1
	for _, h := range []string{"### Before you upgrade", "### What you will see", "### What is off in this release", "### Going back to rc.30", "### Known limits"} {
		i := strings.Index(part, h)
		if i < 0 || i < last {
			t.Fatalf("the rc.31 part lacks %q, or has it out of order", h)
		}
		last = i
	}
	up := part[strings.Index(part, "### Before you upgrade"):strings.Index(part, "### What you will see")]
	for _, w := range []string{"From rc.30, `cirak upgrade --channel rc` asks the new program first", "adds no setting to the configuration file", "`CIRAK_APPS`", "outside** `CIRAK_DATA`",
		"first-install.sh upgrade --image", "--apps-dir DIR", "--set-apps-dir DIR", "there is no new key"} {
		if !strings.Contains(up, w) {
			t.Errorf("the way up does not say %q", w)
		}
	}
}

func TestTheRc31PartSaysEachThingAPersonWillFind(t *testing.T) {
	part := rc31Part(t)
	for _, w := range []string{"**Home is one table on a wide screen.**", "\"Show all\"", "**The bar at the bottom of a phone.**", "`9+`", "**Faces for every name.**", "all eighteen",
		"**A Turkish title chooses the agent's name too.**", "**The console in Turkish, further.**", "**An agent's page says why it is empty.**",
		"**The page that removes a project works.**", "**Archives can delete themselves.**", "After 90 days", "`archives-policy.json`",
		"`get_agent_diff`", "`diff_changed`", "`catch_up_branch`", "`publish_remote_changed`", "**A question stands in the page.**", "**Room is said before a start.**",
		"`workspace_quota`", "`workspace_disk_full`", "**The first install brings Cirak's parts.**",
		"**The login page**", "**Several users**", "**A file for an agent**", "**Kubernetes workspaces**", "**your own machines**",
	} {
		if !strings.Contains(part, w) {
			t.Errorf("the rc.31 part does not say %q", w)
		}
	}
	if strings.Contains(rc30Part(t), "get_agent_diff") {
		t.Error("what is new in rc.31 was written into rc.30, which is cut")
	}
	src := read(t, releaseNotes)
	if !strings.Contains(src, "## v0.1.0-rc.30 (released 31 December)") || strings.Count(src, "(not cut yet") != 1 {
		t.Error("rc.30 is released and only rc.31 is not cut yet")
	}
}

func TestTheRc31PartHoldsNoInnerName(t *testing.T) {
	part := rc31Part(t)
	for _, re := range []string{`ADR-\d+`, `\bD\d{2,3}\b`, `(?i)task #\d+`, `#\d{3,5}`, `internal/`, `\.go:\d+`, `UNVERIFIED`, `\bHP\d\b`, `\bS\d[ab]?\b`, `\bDOCKER-\d`, `\b(ONE-LIST|PHONE-BAR|HOME-LIST|LANG-\d|ROOM|AGENT-DIFF|BRANCH-CATCH-UP|NAMES-TR|CONFIRM-IN-PAGE|ARCHIVE-POLICY)\b`} {
		if m := regexp.MustCompile(re).FindString(part); m != "" {
			t.Errorf("the rc.31 part holds an inner name: %q", m)
		}
	}
}

func TestTheRc31PartNamesOnlySettingsThatExist(t *testing.T) {
	part := rc31Part(t)
	paths := map[string]bool{}
	for _, k := range config.Keys {
		paths[k.Path] = true
	}
	n := 0
	for _, m := range regexp.MustCompile("`((?:acl|projects|lifecycle|overlay|writer|token|machines|workspace|console|server|auth|harness|publish|node|settings|limits|liveness|dashboard|doctor)\\.[a-z_.]+)`").FindAllStringSubmatch(part, -1) {
		n++
		if !paths[m[1]] {
			t.Errorf("the rc.31 part names a setting that does not exist: %s", m[1])
		}
	}
	if n < 3 {
		t.Errorf("the rc.31 part names %d settings", n)
	}
}
