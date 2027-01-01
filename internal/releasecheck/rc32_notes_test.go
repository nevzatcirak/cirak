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
	for _, h := range []string{"### Before you upgrade", "### What you will see", "### What is off in this release", "### Going back to rc.31", "### Known limits"} {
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
	// D's read of #3104 (FIX-3104, #3110): the sentences say what the code does
	for _, w := range []string{"`model_ran`", "`create_session`", "`--add-docker-apt-source`", "Docker's own apt source", "no package `docker-ce-rootless-extras`", "unless `--yes` is given",
		"your browser keeps your choice, on this device only", "until a later test ends without an error", "the model its last run named as it ran", "where the agent has no record", "the answer has no `model`",
		"how long it was idle when the idle timer stopped it", "at most 64 agents, those that work first", "the sentence about failed tests stands on its own line under the counters",
		"**The login page**", "**The second yes**", "if a picture is off, tell us"} {
		if !strings.Contains(strings.ToLower(p), strings.ToLower(w)) {
			t.Errorf("the rc.32 part does not say %q", w)
		}
	}
	for _, not := range []string{"#view=list", "is not kept in the browser", "until a later test passes", "Where the host has Docker but not", "idle for an hour", "On its way", "each stand on their own line"} {
		if strings.Contains(p, not) {
			t.Errorf("the rc.32 part still says %q", not)
		}
	}
	for _, w := range []string{"desk", "worker"} { // our own words: a person who runs Cirak has no desk and no workers
		if regexp.MustCompile(`(?i)\b` + w + `s?\b`).MatchString(p) {
			t.Errorf("the rc.32 part holds our inner word %q", w)
		}
	}
	back := p[strings.Index(p, "### Going back to rc.31"):strings.Index(p, "### Known limits")]
	for _, w := range []string{"`workspaces.json`", "`first_requests`", "`short_jobs`", "`agent_models`", "`ran_models`", "`archives-policy.json`", "`also`"} {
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
