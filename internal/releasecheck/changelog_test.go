package releasecheck

import (
	"regexp"
	"strings"
	"testing"
)

// Task #1418: docs/RELEASE_NOTES.md carries the user-facing entries for v0.1.0-rc.13, rc.14 and rc.15 (rc.15 is what main holds at the cut-off; what is still open is
// marked upcoming), newest first, in plain English, with no secret and no host name that is not already public in the docs.

const releaseNotes = "docs/RELEASE_NOTES.md"

func notesSection(t *testing.T, heading string) string {
	t.Helper()
	src := read(t, releaseNotes)
	i := strings.Index(src, "\n## "+heading)
	if i < 0 {
		t.Fatalf("%s has no section %q", releaseNotes, heading)
	}
	rest := src[i+1:]
	if j := strings.Index(rest[3:], "\n## "); j >= 0 {
		rest = rest[:j+3]
	}
	return rest
}

func TestReleaseNotesHaveTheThreeReleasesNewestFirst(t *testing.T) {
	src := read(t, releaseNotes)
	var at []int
	for _, h := range []string{"## v0.1.0-rc.15", "## v0.1.0-rc.14", "## v0.1.0-rc.13"} {
		loc := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(h) + ` \(`).FindStringIndex(src)
		if loc == nil {
			t.Fatalf("no heading line %q (followed by a parenthesis with its date or status)", h)
		}
		at = append(at, loc[0])
	}
	if !(at[0] < at[1] && at[1] < at[2]) {
		t.Errorf("the releases are not newest first: %v", at)
	}
	old := strings.Index(src, "\n## Earlier notes (before v0.1.0-rc.13)")
	if old < 0 || old < at[2] {
		t.Errorf("the earlier notes must stay below the new sections (old at %d, rc.13 at %d)", old, at[2])
	}
	if !strings.Contains(notesSection(t, "v0.1.0-rc.15"), "cut-off") {
		t.Error("the rc.15 section does not say it is what main holds at the cut-off")
	}
}

func TestEachReleaseNamesWhatItBrought(t *testing.T) {
	want := map[string][]string{
		"v0.1.0-rc.13": {"zero-touch", "cirak upgrade --channel", "--if-idle", "cirak autoupdate", "cirak worker add", "cirak worker remove", "cirak doctor --fix", "account extensions", "template file", "format 2"},
		"v0.1.0-rc.14": {"console.extensions_socket", "/workers/<name>/extensions", "same user", "transcript", "run strip", "search", "on demand", "DISABLE_TELEMETRY", "registry_allow", "own_registries", "toolchain resolver"},
		"v0.1.0-rc.15": {"right rail", "start evidence", "read-only volume", "build step", "Upcoming", "follows a transcript live", "failed and frees the session", "release-guard", "workspace agent", "experimental container", "not supported", "release assets", "snapshot", "code-server in the workspace", "terminal-run", "S4 runbook"},
	}
	for h, words := range want {
		s := notesSection(t, h)
		for _, w := range words {
			if !strings.Contains(s, w) {
				t.Errorf("%s lacks %q", h, w)
			}
		}
	}
}

// Every entry says what changed, who is affected and what to do (or that nothing is needed): the file's own purpose.
func TestEveryEntryTellsTheOperatorWhatToDo(t *testing.T) {
	for _, h := range []string{"v0.1.0-rc.13", "v0.1.0-rc.14", "v0.1.0-rc.15"} {
		s := notesSection(t, h)
		entries := strings.Split(s, "\n### ")[1:]
		if len(entries) < 3 {
			t.Errorf("%s has %d entries", h, len(entries))
		}
		for _, e := range entries {
			title, _, _ := strings.Cut(e, "\n")
			if !strings.Contains(e, "**What to do.**") && !strings.Contains(e, "**Action.**") {
				t.Errorf("%s: the entry %q does not say what to do", h, title)
			}
		}
	}
}

func TestReleaseNotesHoldNoSecretAndNoPrivateHost(t *testing.T) {
	src := read(t, releaseNotes)
	for _, pat := range []string{`ghp_[A-Za-z0-9]{20,}`, `github_pat_[A-Za-z0-9_]{20,}`, `sk-ant-[A-Za-z0-9_-]{10,}`, `-----BEGIN [A-Z ]*PRIVATE KEY`, `eyJ[A-Za-z0-9_-]{20,}\.`, `://[^/\s:@]+:[^/\s@]+@`, `(?i)bearer\s+[a-z0-9._-]{16,}`, `\b(?:10|192\.168|172\.(?:1[6-9]|2[0-9]|3[01]))\.\d{1,3}\.\d{1,3}(?:\.\d{1,3})?\b`} {
		if regexp.MustCompile(pat).MatchString(src) {
			t.Errorf("a secret-shaped or private-address string matches %s", pat)
		}
	}
	for _, m := range regexp.MustCompile(`https?://([A-Za-z0-9.-]+)`).FindAllStringSubmatch(src, -1) {
		switch m[1] {
		case "github.com", "api.github.com", "code.claude.com":
		default:
			t.Errorf("a host that the docs do not already publish: %s", m[1])
		}
	}
	for _, bad := range []string{"cws4", "/home/", "/opt/cirak/workspace", "@gmail.com", "nevzatcirak17"} {
		if strings.Contains(src, bad) {
			t.Errorf("the notes name %q (a host user, path or address)", bad)
		}
	}
}

// What is not merged is never described as shipped: the unmerged work is listed only under the upcoming heading, and what is merged is not listed there
// (review #1428 P2-1 and P2-2: #1395 and #1398 merged after the first draft).
func TestUnmergedWorkIsOnlyEverUpcoming(t *testing.T) {
	s := notesSection(t, "v0.1.0-rc.15")
	i := strings.Index(s, "### Upcoming")
	if i < 0 {
		t.Fatal("no Upcoming entry")
	}
	before, after := strings.ToLower(s[:i]), strings.ToLower(s[i:])
	for _, w := range []string{"terminal-run", "workspace agent", "code-server in the workspace"} {
		if strings.Contains(before, w) {
			t.Errorf("%q is described before the Upcoming entry, as if it had shipped", w)
		}
		if !strings.Contains(after, w) {
			t.Errorf("the open work %q is missing from the Upcoming entry", w)
		}
	}
	for _, w := range []string{"refused worker start", "experimental container", "release-guard", "live follow", "s4 runbook"} { // merged: #1395 (20b8a52), #1398 (82f704b), #1382 (bc0865b), #1399 (aa0fac9)
		if strings.Contains(after, w) {
			t.Errorf("%q is merged and must not stay under Upcoming", w)
		}
		if !strings.Contains(before, w) {
			t.Errorf("the merged work %q has no rc.15 entry before Upcoming", w)
		}
	}
	for _, w := range []string{"may change", "not in this release", "snapshot", "rebuilt from the open pull request list"} {
		if !strings.Contains(after, w) {
			t.Errorf("the Upcoming entry lacks %q", w)
		}
	}
}

func entryWith(t *testing.T, section, headingWord string) string {
	t.Helper()
	for _, e := range strings.Split(section, "\n### ")[1:] {
		if title, _, _ := strings.Cut(e, "\n"); strings.Contains(strings.ToLower(title), headingWord) {
			return e
		}
	}
	t.Fatalf("no entry whose heading names %q", headingWord)
	return ""
}

// The two entries that moved out of Upcoming (review #1428) say what an operator needs: the container files are not supported and not in the release assets and
// change nothing for an existing install; the failed-start entry says the new key and that release-guard is no longer needed, in its "What to do".
func TestTheMovedRc15EntriesStateTheirLimits(t *testing.T) {
	s := notesSection(t, "v0.1.0-rc.15")
	c := entryWith(t, s, "container")
	for _, w := range []string{"experimental", "not supported", "**not in the release assets**", "nothing changes for an existing install", "rootful"} {
		if !strings.Contains(c, w) {
			t.Errorf("the container entry lacks %q", w)
		}
	}
	f := entryWith(t, s, "refused worker start")
	do := f[strings.Index(f, "**What to do.**"):]
	for _, w := range []string{"new key", "release-guard", "approve"} {
		if !strings.Contains(do, w) {
			t.Errorf("the failed-start entry's What to do lacks %q", w)
		}
	}
	for _, w := range []string{"`failed`", "`unknown`", "SESSION_BUSY", "builtin"} {
		if !strings.Contains(f, w) {
			t.Errorf("the failed-start entry lacks %q", w)
		}
	}
}
