package releasecheck

import (
	"path"
	"regexp"
	"strings"
	"testing"
)

// W7 (task #1693): the parts of a Docker workspace's apps volume ship in their own archive. These pins keep that archive out of everything that is about the daemon's binary (the
// `cirak` archive, the packages, the `cirak_*_*.tar.gz` gates) and keep it inside what a verifier needs (checksums.txt, the attestation, the draft's file list).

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

func TestTheWorkspacePartsAreAttestedAndRequiredInTheDraft(t *testing.T) {
	w := read(t, ".github/workflows/release.yml")
	for _, want := range []string{"dist/cirak-ws-parts_*.tar.gz", "cirak-ws-parts_linux_amd64.tar.gz cirak-ws-parts_linux_arm64.tar.gz checksums.txt"} {
		if !strings.Contains(w, want) {
			t.Errorf("release.yml lacks %q", want)
		}
	}
}
