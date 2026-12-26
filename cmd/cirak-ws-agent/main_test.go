package main

import (
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// AG1 and HOTFIX-HOLDER (#1930): the agent's family is the ONE FILE of the Claude CLI on the volume (D93 item 3), at the path where the Docker provider puts it (VP1). It is never the
// directory bin/, which holds cirak-ws-run, the container's own main process.
func TestTheAgentsFamilyIsTheVolumesClaudeFileAndNotItsDirectory(t *testing.T) {
	got := families()
	if len(got) != 1 || got[0] != docker.ClaudePath {
		t.Fatalf("the agent's families are %q, want only %q", got, docker.ClaudePath)
	}
	if appsMount != docker.AppsMount {
		t.Fatalf("appsMount %q is not the volume's mount %q", appsMount, docker.AppsMount)
	}
}

// D126: the agent's scan also counts a copied Claude that resumes a session; the wiring is the one place that turns it on.
func TestTheAgentsScanNamesSessions(t *testing.T) {
	b, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "NamesSession: true") {
		t.Fatal("the agent's scan does not count a process that resumes a session whatever its binary")
	}
}
