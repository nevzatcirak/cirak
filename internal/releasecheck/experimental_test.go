package releasecheck

import (
	"regexp"
	"strings"
	"testing"
)

// EXPERIMENTAL (D257): v0.1.0 is one way, Cirak in Docker with agents in containers running Claude Code, for one person. The README and the quickstart say that way first and alone,
// name what is experimental in one place with what is missing, and write no version anywhere (the install asks GitHub), so no page can stay at an old release candidate again.

// the order of the README: the main way, the way without containers, then what is experimental
func TestTheReadmeSaysTheMainWayFirstAndAloneAndTheExperimentalOnesInOnePlace(t *testing.T) {
	readme := read(t, "README.md")
	main, host, first, exp := strings.Index(readme, "\n## Install\n"), strings.Index(readme, "\n## Install on the host, without containers\n"), strings.Index(readme, "\n## First steps on the host\n"), strings.Index(readme, "\n## Experimental, off by default\n")
	if main < 0 || host < 0 || first < 0 || exp < 0 || !(main < host && host < first && first < exp) {
		t.Fatalf("the parts of the README are not in order: main way %d, host %d, first steps %d, experimental %d", main, host, first, exp)
	}
	docker := readme[main:host]
	if strings.Contains(strings.ToLower(docker), "experimental") {
		t.Error("the main way is called experimental")
	}
	status := readme[:strings.Index(readme, "## What you can do")]
	for _, w := range []string{"Cirak in Docker", "Claude Code", "for one person", "#experimental-off-by-default"} {
		if !strings.Contains(status, w) {
			t.Errorf("the status line does not say %q", w)
		}
	}
	section := readme[exp+1:]
	section = section[:strings.Index(section[3:], "\n## ")+3]
	for _, want := range []string{"**Kubernetes.**", "**Your other machines.**", "**Several users.**", "**OAuth for the connector.**", "**The editor in the browser.**", "off by default", "deploy/kubernetes/README.md", "docs/deploy/MACHINES.md", "docs/deploy/OAUTH.md", "docs/deploy/EDITOR_LIVE.md"} {
		if !strings.Contains(section, want) {
			t.Errorf("the experimental part does not say %q", want)
		}
	}
	items := 0
	for _, l := range strings.Split(section, "\n") {
		if strings.HasPrefix(l, "- ") {
			items++
			if !strings.Contains(l, "not ") && !strings.Contains(l, "never ") && !strings.Contains(l, "no ") {
				t.Errorf("a line does not say what is missing: %q", l)
			}
		}
	}
	if items != 5 {
		t.Errorf("the experimental part has %d lines, want the five of D257", items)
	}
	// the host's install stays, described as the way without containers
	if !strings.Contains(readme[host:first], "releases/download/$TAG/install.sh") {
		t.Error("the host's install is gone")
	}
}

// no page holds a release tag: the install commands ask GitHub for the newest release, so nothing is left at an old candidate
func TestNoFrontPageWritesAReleaseTag(t *testing.T) {
	re := regexp.MustCompile(`v\d+\.\d+\.\d+-rc\.\d+`)
	for _, f := range []string{"README.md", "docs/QUICKSTART.md"} {
		if m := re.FindString(read(t, f)); m != "" {
			t.Errorf("%s writes the release tag %s: the install asks GitHub for it", f, m)
		}
	}
	for _, f := range []string{"README.md", "docs/QUICKSTART.md"} {
		if !strings.Contains(read(t, f), "releases?per_page=1") {
			t.Errorf("%s does not ask GitHub for the newest release", f)
		}
	}
}

// the places where a document said what the code does not (D257 item 3): each is mended
func TestTheDocumentsThatContradictedTheCodeAreMended(t *testing.T) {
	for _, c := range []struct{ file, stale string }{
		{"docs/CONTRACTS.md", "No pull request in this slice."},
		{"deploy/kubernetes/README.md", "the provider that does is the next slice"},
		{"docs/deploy/CLAUDE_CODE_RUNBOOK.md", "The adapter is still not wired into the Bridge"},
		{"docs/runbooks/ADR-038-A1-docker-live-check.md", "**The Bridge does not use the Docker provider.**"},
		{"docs/adr/ADR-042-workspaces-on-several-machines.md", "a record only: **no code, nothing built**)"},
		{"docs/adr/ADR-031-A5-password-sign-in-from-a-setup-code.md", "built in its PR (draft)"},
		{"docs/deploy/CIRAK_CONTAINER.md", "none (`v0.1.0-rc.27` is the latest) contains them"},
		{"docs/RELEASE_NOTES.md", "**an access token issued there is not yet accepted at `/mcp`**"},
		{"README.md", "`cirak/<workspace>/<agent>`"},
	} {
		if strings.Contains(read(t, c.file), c.stale) {
			t.Errorf("%s still says %q", c.file, c.stale)
		}
	}
	// and the statuses stay PROPOSED: a mended sentence is not an acceptance
	for _, f := range []string{"docs/adr/ADR-042-workspaces-on-several-machines.md", "docs/adr/ADR-031-A5-password-sign-in-from-a-setup-code.md"} {
		if !regexp.MustCompile(`Status: \*\*PROPOSED`).MatchString(read(t, f)) {
			t.Errorf("%s is no longer PROPOSED", f)
		}
	}
}

// the first lines of the documents of the experimental ways say the same word, and the console's labels do too
func TestTheExperimentalGuidesAndTheConsoleSayExperimentalFirst(t *testing.T) {
	for _, f := range []string{"docs/deploy/MACHINES.md", "docs/deploy/OAUTH.md", "docs/deploy/EDITOR_LIVE.md", "deploy/kubernetes/README.md", "docs/adr/ADR-044-several-users.md"} {
		lines := strings.Split(read(t, f), "\n")
		if len(lines) > 6 {
			lines = lines[:6]
		}
		words := regexp.MustCompile(`\]\([^)]*\)`).ReplaceAllString(strings.Join(lines, "\n"), "]") // a link's address does not count as a word
		if !strings.Contains(strings.ToLower(words), "experimental") {
			t.Errorf("%s does not say experimental in its first lines", f)
		}
	}
	for _, f := range []string{"internal/i18n/locales/en.json", "internal/i18n/locales/tr.json"} {
		doc := read(t, f)
		for _, key := range []string{`"settings.row.machines": "`, `"side.machines": "`} {
			i := strings.Index(doc, key)
			if i < 0 {
				t.Fatalf("%s lacks %s", f, key)
			}
			line := doc[i : i+strings.Index(doc[i:], "\n")]
			if !strings.Contains(line, "experimental") && !strings.Contains(line, "deneysel") {
				t.Errorf("%s: %s", f, line)
			}
		}
	}
}
