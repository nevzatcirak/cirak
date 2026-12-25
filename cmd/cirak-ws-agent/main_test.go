package main

import (
	"os"
	"strings"
	"testing"

	"github.com/nevzatcirak/cirak/internal/workspace/docker"
)

// AG1: the agent's family directory is where the Docker provider puts the Claude CLI (VP1), so a claude from the volume is a candidate; the agent
// itself is on the same volume.
func TestTheAgentsFamilyIsTheVolumesClaudeDirectory(t *testing.T) {
	if appsBin+"/claude" != docker.ClaudePath || appsBin+"/cirak-ws-agent" != docker.AgentPath {
		t.Fatalf("appsBin %q does not hold %q and %q", appsBin, docker.ClaudePath, docker.AgentPath)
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
