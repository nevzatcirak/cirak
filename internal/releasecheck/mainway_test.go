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
	for _, f := range []string{"docs/deploy/CIRAK_CONTAINER.md", "deploy/cirak-container/first-install.sh", "deploy/cirak-container/compose.filtered.yaml", "deploy/cirak-container/compose.workspaces.yaml", "deploy/cirak-container/compose.yaml", "deploy/cirak-container/Containerfile", "scripts/ops/move-check.sh", "docs/deploy/MOVE_TO_DOCKER.md"} {
		lines := strings.Split(read(t, f), "\n")
		head := strings.Join(lines[:4], "\n")
		if !strings.Contains(strings.Join(strings.Fields(strings.ReplaceAll(head, "# ", "")), " "), mainWay) {
			t.Errorf("%s: the first lines lack %q:\n%s", f, mainWay, head)
		}
		for _, l := range lines { // D257: a heading does not call the main way experimental either
			if strings.HasSuffix(f, ".md") && regexp.MustCompile(`^#{1,6} `).MatchString(l) && regexp.MustCompile(`(?i)experimental`).MatchString(l) {
				t.Errorf("%s: a heading calls the main way experimental: %q", f, l)
			}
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

// FIX-3155 (B's P1 of #3183): the install block is run WHOLE, as pasted in a terminal, with a fake curl: it is valid shell, with a tag it downloads and runs install.sh with that tag, with no tag nothing
// after the guard runs (also when an older install.sh lies in the directory) and the person is told why.
func TestTheInstallBlockIsValidShellAndRunsWholeWithAndWithoutATag(t *testing.T) {
	for _, f := range []string{"README.md", "docs/QUICKSTART.md"} {
		src := read(t, f)
		i := strings.Index(src, "TAG=$(curl ")
		if i < 0 {
			t.Fatalf("%s has no TAG= line", f)
		}
		start := strings.LastIndex(src[:i], "```sh\n") + len("```sh\n")
		block := src[start : i+strings.Index(src[i:], "```")]
		bin := t.TempDir()
		fake := `#!/bin/sh
# a fake curl: the GitHub answer, or an install.sh that only says it ran
out=""; url=""
while [ $# -gt 0 ]; do case "$1" in -o) out="$2"; shift;; -*) ;; *) url="$1";; esac; shift; done
case "$url" in
*api.github.com*) cat "$ANSWER";;
*) printf 'echo "INSTALLED $*" >> "$RAN"\n' > "$out";;
esac
`
		if err := os.WriteFile(filepath.Join(bin, "curl"), []byte(fake), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, "cirak"), []byte("#!/bin/sh\necho \"CIRAK $*\" >> \"$RAN\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("bash", "-n", "-c", block).CombinedOutput(); err != nil {
			t.Fatalf("%s: the block is not valid shell (bash -n): %v %s", f, err, out)
		}
		for name, c := range map[string]struct{ answer, old, ran string }{
			"with a tag":                       {`[{"tag_name":"v0.1.0-rc.32"}]`, "", "INSTALLED --version v0.1.0-rc.32"},
			"without a tag":                    {`{"message":"API rate limit exceeded"}`, "", ""},
			"without a tag, an old install.sh": {`{"message":"API rate limit exceeded"}`, `echo "INSTALLED OLD" >> "$RAN"`, ""},
		} {
			dir := t.TempDir()
			ran := filepath.Join(dir, "ran")
			if err := os.WriteFile(filepath.Join(dir, "answer"), []byte(c.answer), 0o600); err != nil {
				t.Fatal(err)
			}
			if c.old != "" {
				if err := os.WriteFile(filepath.Join(dir, "install.sh"), []byte(c.old), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("bash", "-c", block)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "ANSWER="+filepath.Join(dir, "answer"), "RAN="+ran)
			var stderr strings.Builder
			cmd.Stderr = &stderr
			_ = cmd.Run()
			got, _ := os.ReadFile(ran)
			if c.ran == "" {
				if len(got) != 0 {
					t.Errorf("%s, %s: something ran after the guard: %q", f, name, got)
				}
				if !strings.Contains(stderr.String(), "could not read the newest release") {
					t.Errorf("%s, %s: the person is not told why: %q", f, name, stderr.String())
				}
				continue
			}
			if !strings.Contains(string(got), c.ran) {
				t.Errorf("%s, %s: ran %q, want %q", f, name, got, c.ran)
			}
		}
	}
}
