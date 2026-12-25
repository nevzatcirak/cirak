package workspace

import (
	"os"
	"strings"
	"testing"
)

// FIX-CS2 (task #1759, reviews #1745 and #1746 P2-1): a terminal in code-server reads the profile's secret FILES, because they are container-level binds. The ADR and the code comment
// say so, and the false claim (the files are mounted only where the runs that ask for them are) is gone. The page is the record: a change of either makes this fail.
func TestTheCodeServerRecordSaysTheTerminalReadsTheProfilesSecretFiles(t *testing.T) {
	adr, err := os.ReadFile("../../docs/adr/ADR-038-A1-deployment-and-toolchain.md")
	if err != nil {
		t.Fatal(err)
	}
	code, err := os.ReadFile("docker/codestart.go")
	if err != nil {
		t.Fatal(err)
	}
	run, err := os.ReadFile("../../docs/runbooks/ADR-038-W7-live-check.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, text string
		want       []string
	}{
		{"the ADR", string(adr), []string{
			"**its files are not closed**",
			"read-only binds of the **container**, made at create",
			"**can read every `/run/secrets/<name>` of the workspace's profile that the container user can read",
			"exactly the set the runs and the agent in that container can read",
			"the editor adds one more reader, the human at the console",
			"DESIGN-QUESTION CS2-DQ-A",
			"separate container user", "no container-level bind", "refuses** a profile with secrets",
			"Workspaces made before CS2", "a process of the workspace can serve the page",
			"`/home/ws/.config/opencode/opencode.json`", "every `{\"secret\": ...}` reference replaced by the secret's value", "a provider key of the profile's OpenCode body is readable from the editor's terminal", "`/home/ws/.gitconfig`", "no secret)",
		}},
		{"the code comment", string(code), []string{"the editor adds the human at the console as", "read-only binds of the CONTAINER", "can read every one of them that the container user can read", "opencode.json, the profile's OpenCode configuration with every secret reference replaced by its VALUE", "/home/ws/.gitconfig, the profile's git identity"}},
		{"the runbook", string(run), []string{"a terminal in the editor reads every `/run/secrets/<name>`", "opencode.json` (which holds a provider key by VALUE, not by reference)", "`/home/ws/.gitconfig` (identity only)", "CS2-DQ-A"}},
	} {
		for _, w := range c.want {
			if !strings.Contains(c.text, w) {
				t.Errorf("%s lacks %q", c.name, w)
			}
		}
	}
	for _, old := range []string{
		"the secret files are mounted only where the runs that ask for them are",
		"that file is bound only into the runs that ask for it",
		"no profile secret, no Claude token, no GitHub token, no OpenCode password** is in its environment, and the secret",
	} {
		if strings.Contains(string(adr), old) || strings.Contains(string(code), old) {
			t.Errorf("the record still says %q", old)
		}
	}
}
