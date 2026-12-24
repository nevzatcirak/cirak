package releasecheck

import (
	"path"
	"regexp"
	"strings"
	"testing"
)

// W7 (task #1693): the parts of a Docker workspace's apps volume ship in their own archive. These pins keep that archive out of everything that is about the daemon's binary (the
// `cirak` archive, the packages, the `cirak_*_*.tar.gz` gates) and keep it inside what a verifier needs (checksums.txt). What is NOT yet covered (the provenance attestation, the draft's required-asset list, the independent rebuild, the clean-binary gate) needs `workflow` scope; the exact edits are written down in deploy/cirak-worker/README.md, section "Release follow-up", and the test below pins that text.

// section returns the lines of the top-level key `key:` of a YAML file, up to the next top-level key.
func yamlSection(src, key string) string {
	lines := strings.Split(src, "\n")
	var out []string
	in := false
	for _, l := range lines {
		if !in {
			in = l == key+":"
			continue
		}
		if l != "" && l[0] != ' ' && l[0] != '#' && l[0] != '-' {
			break
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// entry returns the block of the list entry whose `id:` is id inside a section (from its `- id:` line to the next `- id:` or the end).
func entry(section, id string) string {
	re := regexp.MustCompile(`(?m)^  - id: ` + regexp.QuoteMeta(id) + `\n`)
	loc := re.FindStringIndex(section)
	if loc == nil {
		return ""
	}
	rest := section[loc[0]:]
	if next := regexp.MustCompile(`(?m)^  - id: `).FindAllStringIndex(rest, -1); len(next) > 1 {
		rest = rest[:next[1][0]]
	}
	var keep []string // the comments above the next entry are not this entry's
	for _, l := range strings.Split(rest, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(l), "#") {
			keep = append(keep, l)
		}
	}
	return strings.Join(keep, "\n")
}

func TestTheWorkspacePartsShipInTheirOwnLinuxArchiveAndNothingElseTakesThem(t *testing.T) {
	g := read(t, ".goreleaser.yaml")
	builds := yamlSection(g, "builds")
	for _, id := range []string{"cirak-ws-run", "cirak-ws-agent"} {
		b := entry(builds, id)
		if b == "" {
			t.Fatalf("no build %s", id)
		}
		for _, want := range []string{"main: ./cmd/" + id, "binary: " + id, "CGO_ENABLED=0", "- -trimpath", "- -buildid=", "- linux", "- amd64", "- arm64"} {
			if !strings.Contains(b, want) {
				t.Errorf("build %s lacks %q", id, want)
			}
		}
		if strings.Contains(b, "darwin") || strings.Contains(b, "windows") {
			t.Errorf("build %s is not linux only", id)
		}
	}
	archives := yamlSection(g, "archives")
	daemon, parts := entry(archives, "cirak"), entry(archives, "cirak-ws-parts")
	if !strings.Contains(daemon, "ids:\n      - cirak\n") || strings.Contains(daemon, "cirak-ws") {
		t.Errorf("the daemon's archive must name its one build, so that it does not take the parts:\n%s", daemon)
	}
	for _, want := range []string{"- cirak-ws-run", "- cirak-ws-agent", "tar.gz", `name_template: "cirak-ws-parts_{{ .Os }}_{{ .Arch }}"`} {
		if !strings.Contains(parts, want) {
			t.Errorf("the parts archive lacks %q:\n%s", want, parts)
		}
	}
	if strings.Contains(parts, "- cirak\n") || strings.Contains(parts, "README") {
		t.Errorf("the parts archive holds more than the two programs and the licence:\n%s", parts)
	}
	if !strings.Contains(entry(yamlSection(g, "nfpms"), "cirak"), "ids:\n      - cirak\n") {
		t.Error("the .deb and .rpm must take only the daemon's build")
	}
	// the name is not matched by any of the globs that mean "an archive of the daemon"
	for _, glob := range []string{"cirak_*_*.tar.gz", "cirak_*.tar.gz"} {
		for _, arch := range []string{"amd64", "arm64"} {
			if ok, _ := path.Match(glob, "cirak-ws-parts_linux_"+arch+".tar.gz"); ok {
				t.Errorf("%s matches the parts archive of %s: the daemon's gates would take it for a daemon archive", glob, arch)
			}
		}
	}
	// the installer and the formula name the daemon's archives, not these
	for _, f := range []string{"install.sh", "packaging/homebrew/cirak.rb.tmpl"} {
		if strings.Contains(read(t, f), "cirak-ws-parts") {
			t.Errorf("%s names the parts archive", f)
		}
	}
}

// P2-1 of the reviews of PR #1697 (tasks #1705, #1706): the ADR said the parts archive was "attested like the others". It is not: release.yml attests, requires and rebuilds only
// the `cirak_*` archives. What is true, and the exact edits for a person with `workflow` scope, are written down; this pins that text, and says when it must go.
func TestTheWorkspacePartsFollowUpIsWrittenDownAndNotClaimedAsDone(t *testing.T) {
	adr, readme, wf := read(t, "docs/adr/ADR-038-workspace-providers.md"), read(t, "deploy/cirak-worker/README.md"), read(t, ".github/workflows/release.yml")
	if strings.Contains(adr, "attested like the others") {
		t.Error("the ADR says the parts archive is attested like the others; release.yml does not attest it")
	}
	i := strings.Index(adr, "As built (W7 worker image and apps volume")
	if i < 0 {
		t.Fatal("no W7 worker image paragraph in the ADR")
	}
	para := adr[i:]
	for _, want := range []string{"listed in `checksums.txt`", "covered by its cosign signature", "follow-up", "`workflow` scope", "deploy/cirak-worker/README.md"} {
		if !strings.Contains(para, want) {
			t.Errorf("the ADR paragraph lacks %q", want)
		}
	}
	j := strings.Index(readme, "## Release follow-up")
	if j < 0 {
		t.Fatal("the README has no 'Release follow-up' section")
	}
	sec := readme[j:]
	for _, want := range []string{
		"dist/cirak-ws-parts_*.tar.gz", "subject-path", "upload-artifact", "cirak-ws-parts_linux_amd64.tar.gz cirak-ws-parts_linux_arm64.tar.gz", "checksums.txt checksums.txt.sigstore.json install.sh",
		"scripts/release/reproduce.sh", "scripts/release/check-archives.sh", "CIRAK_MAIN", "scripts/release/check-binary.sh", "`workflow` scope", "NOT changed by the pull request",
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("the follow-up section lacks %q", want)
		}
	}
	// once release.yml names the archive the text is stale: the day someone makes the edit they delete the section, and this says so
	if strings.Contains(wf, "cirak-ws-parts") {
		t.Error("release.yml now names the parts archive: delete the README's 'Release follow-up' section and the ADR's follow-up sentence, and pin the real edit instead")
	}
}
