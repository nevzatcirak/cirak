package main

import (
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
