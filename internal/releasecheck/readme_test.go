package releasecheck

import (
	"regexp"
	"strings"
	"testing"
)

// README-USER (task #2354, D177): the README says only what the code does, in words for the people who use Cirak: no claim wider than the code, no inner reference.
func TestTheReadmeSaysOnlyWhatIsTrue(t *testing.T) {
	readme := read(t, "README.md")
	for _, wrong := range []string{
		"nothing gets in without a login",                      // the console's sign-in is the reverse proxy's in the default proxy mode: Cirak cannot enforce it
		"An agent in a container never sees your GitHub token", // a connected GitHub login is given to the workspace
		"An agent never sees your GitHub token",                // an agent that runs as the Bridge's own user can read the token file
		"do so inside a container",                             // the workspace runtime is the host by default
		"Tokens are entered once and are never",                // `cirak connect --show-token` prints the connector's token on a terminal
		"Keep every project in its own container.**",           // only with the container runtime
		"a workspace also opens in VS Code in the browser",     // D257: a workspace's editor cannot open in a browser by any setting yet
		"`cirak/<workspace>/<agent>`",                          // the branch name since D168 is <type>/cirak-<workspace>[-<agent>]
		"v0.1.0-rc.",                                           // the version is written nowhere: the install asks GitHub for the newest release
	} {
		if strings.Contains(readme, wrong) {
			t.Errorf("the README still says %q", wrong)
		}
	}
	for _, want := range []string{
		"with a token",                      // the connector needs the token
		"your sign-in",                      // the console sits behind a sign-in the user sets up
		"in a container",                    // agents in a container workspace
		"`feat/cirak-shop`",                 // the branch the Bridge names itself (<type>/cirak-<workspace>), never main
		"releases/download/$TAG/install.sh", // a release candidate is installed by its tag: GitHub's latest skips pre-releases
		"--version \"$TAG\"",                // install.sh's default is the latest release, which a pre-release is not
		"releases?per_page=1",               // the tag is asked of GitHub (the newest release, a candidate too), never written in the page
		"A GitHub login that you connect for an agent's own use does", // the connected login is given to the workspace
		"once you choose the container runtime",                       // the container is a choice
		"docs/deploy/CONSOLE.md",                                      // the console guide
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("the README does not say %q", want)
		}
	}
	// no inner reference: no ADR, D- or task number, no file:line, no evidence words
	for _, re := range []string{`ADR-\d`, `\bD\d{2,3}\b`, `#\d{3,}`, `\.go:\d+`, `UNVERIFIED`, `\bP[0-3]-\d`} {
		if m := regexp.MustCompile(re).FindString(readme); m != "" {
			t.Errorf("the README holds an inner reference %q", m)
		}
	}
	// the commands it tells a user to run are commands of the program
	help := read(t, "cmd/cirak/help.go")
	for _, m := range regexp.MustCompile("(?m)^cirak ([a-z]+)").FindAllStringSubmatch(readme, -1) {
		if !strings.Contains(help, `{"`+m[1]+`", `) {
			t.Errorf("the README runs `cirak %s`, which is not a command", m[1])
		}
	}
}

// README-USER item 3 (task #2354): the pages a user meets first hold no ADR, D- or task number, no file:line and no evidence words, and say what to do.
var userPages = []string{"README.md", "SECURITY.md"}

func TestTheUserPagesHoldNoInnerReference(t *testing.T) {
	for _, f := range userPages {
		doc := read(t, f)
		for _, re := range []string{`ADR-\d`, `\bD\d{2,3}\b`, `#\d{3,}`, `\.go:\d+`, `UNVERIFIED`, `\bP[0-3]-\d`, `§`} {
			if m := regexp.MustCompile(re).FindString(doc); m != "" {
				t.Errorf("%s holds an inner reference %q", f, m)
			}
		}
	}
	sec := read(t, "SECURITY.md")
	for _, want := range []string{"**Report a vulnerability**", "no security mail address", "Do not put a token"} {
		if !strings.Contains(sec, want) {
			t.Errorf("SECURITY.md does not say %q", want)
		}
	}
	if strings.Contains(sec, "read-only dashboard") {
		t.Error("SECURITY.md still calls the console a read-only dashboard")
	}
}

// README-USER-2 (task #2358): the drawing explains Cirak, so the README has no part on renaming and compatibility, no ADR name, and no long text under Install: a line
// above the commands and a line between them, no more.
func TestTheReadmeInstallIsShortAndTheDrawingIsThere(t *testing.T) {
	readme := read(t, "README.md")
	if strings.Contains(strings.ToLower(readme), "renaming") || strings.Contains(strings.ToLower(readme), "compatibility") {
		t.Error("the README has a part on renaming and compatibility")
	}
	if regexp.MustCompile(`ADR-?\d`).MatchString(readme) {
		t.Error("the README names an ADR")
	}
	for _, img := range []string{"docs/images/how-it-works.svg", "docs/images/how-it-works-dark.svg"} {
		if !strings.Contains(readme, img) {
			t.Errorf("the README does not show %s", img)
		}
	}
	i := strings.Index(readme, "## Install on the host")
	j := strings.Index(readme[i+1:], "\n## ")
	if i < 0 || j < 0 {
		t.Fatal("no Install part")
	}
	install := readme[i : i+1+j]
	prose := regexp.MustCompile("(?s)```.*?```").ReplaceAllString(install, "")
	prose = strings.TrimPrefix(prose, "## Install")
	if n := len(strings.Fields(prose)); n > 40 {
		t.Errorf("the text under Install has %d words outside the commands, want at most 40", n)
	}
}
