package releasecheck

import (
	"regexp"
	"strings"
	"testing"
)

// NOTES-32 (task #3101): the rc.32 part of docs/RELEASE_NOTES.md has the headings of rc.31's, says plainly what a person who upgrades does and what does not change, names what is on its way apart from what is on main,
// and holds no inner name.

func rc32Part(t *testing.T) string {
	t.Helper()
	src := read(t, releaseNotes)
	a, b := strings.Index(src, "\n## v0.1.0-rc.32"), strings.Index(src, "\n## v0.1.0-rc.31")
	if a < 0 || b < a {
		t.Fatal("the rc.32 part must stand before rc.31")
	}
	return src[a:b]
}

func TestTheRc32PartHasTheHeadingsInOrderAndSaysNothingIsToBeDoneOnTheWayUp(t *testing.T) {
	p := rc32Part(t)
	last := -1
	for _, h := range []string{"### Before you upgrade", "### What you will see", "### On its way (not on main yet)", "### What is off in this release", "### Going back to rc.31", "### Known limits"} {
		i := strings.Index(p, h)
		if i < 0 || i < last {
			t.Fatalf("the rc.32 part lacks %q, or has it out of order", h)
		}
		last = i
	}
	up := p[strings.Index(p, "### Before you upgrade"):strings.Index(p, "### What you will see")]
	for _, w := range []string{"nothing to do", "no new setting", "`cirak upgrade --channel rc`"} {
		if !strings.Contains(up, w) {
			t.Errorf("the way up does not say %q", w)
		}
	}
}

func TestTheRc32PartSaysEachThingAPersonWillFind(t *testing.T) {
	p := rc32Part(t)
	for _, w := range []string{
		"**The live map on Home.**", "Claude Code agents only", "OpenCode agents are not drawn", "**An agent's own live map.**", "red ring",
		"**Home's words for an agent.**", "Waiting for you", "`short_job`", "**Archives lists what a removal kept.**", "Delete by itself", "**Six small things the console showed wrongly.**",
		"**The first install reads what dpkg says.**", "install ok installed",
	} {
		if !strings.Contains(p, w) {
			t.Errorf("the rc.32 part does not say %q", w)
		}
	}
	way := p[strings.Index(p, "### On its way"):strings.Index(p, "### What is off")]
	for _, w := range []string{"`model_ran`", "`create_session`", "`--add-docker-apt-source`", "Docker's own apt source"} {
		if !strings.Contains(way, w) {
			t.Errorf("what is on its way does not say %q", w)
		}
	}
	// what is on its way is not said as done above it
	if head := p[:strings.Index(p, "### On its way")]; strings.Contains(head, "model_ran") || strings.Contains(head, "--add-docker-apt-source") {
		t.Error("something that is not on main is said above the part that says it is on its way")
	}
	back := p[strings.Index(p, "### Going back to rc.31"):strings.Index(p, "### Known limits")]
	for _, w := range []string{"`workspaces.json`", "`first_requests`", "`short_jobs`", "`archives-policy.json`", "`also`"} {
		if !strings.Contains(back, w) {
			t.Errorf("going back does not say %q", w)
		}
	}
	if strings.Count(read(t, releaseNotes), "(not cut yet") != 1 {
		t.Error("only rc.32 is not cut yet")
	}
	for _, re := range []string{`ADR-\d+`, `\bD\d{2,3}\b`, `#\d{3,5}`, `internal/`, `AGENT-WIDE`, `LIVE-\d`, `HOME-WORDS`} {
		if m := regexp.MustCompile(re).FindString(p); m != "" {
			t.Errorf("the rc.32 part holds an inner name: %q", m)
		}
	}
}
