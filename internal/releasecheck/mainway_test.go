package releasecheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// EXP-FIX (#3174, D257): the main way is not called experimental where a person reads about it, and the sentence that says what is true is the same everywhere.
const mainWay = "The main way to run Cirak from v0.1.0 on. Until v0.1.0 is out it is being finished: expect changes."

func TestTheMainWayIsNotCalledExperimentalAndSaysWhatIsTrue(t *testing.T) {
	for _, f := range []string{"docs/deploy/CIRAK_CONTAINER.md", "deploy/cirak-container/first-install.sh", "deploy/cirak-container/compose.filtered.yaml", "deploy/cirak-container/compose.workspaces.yaml", "deploy/cirak-container/compose.yaml", "deploy/cirak-container/Containerfile"} {
		lines := strings.Split(read(t, f), "\n")
		head := strings.Join(lines[:4], "\n")
		if !strings.Contains(strings.Join(strings.Fields(strings.ReplaceAll(head, "# ", "")), " "), mainWay) {
			t.Errorf("%s: the first lines lack %q:\n%s", f, mainWay, head)
		}
		if regexp.MustCompile(`(?i)experimental`).MatchString(head) {
			t.Errorf("%s: the first lines still call the main way experimental:\n%s", f, head)
		}
	}
	// the other ways keep the word
	for _, f := range []string{"deploy/kubernetes/README.md", "docs/deploy/MACHINES.md"} {
		if !regexp.MustCompile(`(?i)experimental`).MatchString(strings.Join(strings.Split(read(t, f), "\n")[:6], "\n")) {
			t.Errorf("%s lost the word experimental", f)
		}
	}
}

// the install line takes the tag out of GitHub's answer whether the JSON is pretty-printed or compact, and stops when there is none
func TestTheInstallLineReadsTheTagOfPrettyAndCompactJSONAndStopsWithoutOne(t *testing.T) {
	dir := t.TempDir()
	pretty := "[\n  {\n    \"url\": \"x\",\n    \"tag_name\": \"v0.1.0-rc.32\",\n    \"name\": \"n\"\n  }\n]\n"
	compact := `[{"url":"x","tag_name":"v0.1.0-rc.32","name":"n"},{"tag_name":"v0.1.0-rc.31"}]`
	limited := `{"message":"API rate limit exceeded","documentation_url":"x"}`
	for _, f := range []string{"README.md", "docs/QUICKSTART.md"} {
		src := read(t, f)
		line := regexp.MustCompile(`(?m)^TAG=\$\(curl [^\n]*$`).FindString(src)
		if line == "" {
			t.Fatalf("%s has no TAG= line", f)
		}
		if !strings.Contains(src, `[ -n "$TAG" ]`) {
			t.Errorf("%s does not stop when the tag is empty", f)
		}
		stub := regexp.MustCompile(`curl [^|]*\|`).ReplaceAllString(line, "cat "+filepath.Join(dir, "answer")+" |")
		for name, c := range map[string]struct{ body, want string }{"pretty": {pretty, "v0.1.0-rc.32"}, "compact": {compact, "v0.1.0-rc.32"}, "rate limited": {limited, ""}} {
			if err := os.WriteFile(filepath.Join(dir, "answer"), []byte(c.body), 0o600); err != nil {
				t.Fatal(err)
			}
			out, err := exec.Command("bash", "-c", stub+`; printf %s "$TAG"`).Output()
			if err != nil || string(out) != c.want {
				t.Errorf("%s, %s answer: TAG = %q (%v), want %q", f, name, out, err, c.want)
			}
		}
	}
}

// the release notes of a shipped release are a record: the sentence of rc.2x stays as it was
func TestTheNotesOfAShippedReleaseAreNotRewritten(t *testing.T) {
	if !strings.Contains(read(t, "docs/RELEASE_NOTES.md"), "**an access token issued there is not yet accepted at `/mcp`**") {
		t.Error("the OAuth note of the release that said so was rewritten")
	}
}

// CONTRACTS names the branch as the code builds it (D168: <type>/cirak-<workspace>[-<agent>]); the old name is only said as the one of before
func TestContractsNamesThePublishedBranchAsTheCodeBuildsIt(t *testing.T) {
	src := read(t, "docs/CONTRACTS.md")
	i := strings.Index(src, "### ADR-022 A3 PUB-1: `publish_branch`")
	j := strings.Index(src[i:], "### AGENT-DIFF")
	sec := src[i : i+j]
	if !strings.Contains(sec, "/cirak-<workspace>") || strings.Contains(sec, "refs/heads/cirak/<workspace>/<agent>") || strings.Contains(sec, "pushed as **`cirak/<workspace>/<agent>`**") {
		t.Error("the publish_branch paragraph does not name the branch as the code builds it")
	}
}
